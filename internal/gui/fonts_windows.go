//go:build !nogui && windows

package gui

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	gotextfont "github.com/go-text/typesetting/font"
	gotextot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/fontscan"
	"golang.org/x/sys/windows"
)

// On Windows 10 and 11, MSIX packages (such as Windows Terminal's Cascadia
// Code and Cascadia Mono via windows.sharedFonts) and Microsoft Store fonts
// live outside C:\Windows\Fonts and %LOCALAPPDATA%\Microsoft\Windows\Fonts, so
// go-text/typesetting's fontscan does not find them.  Query DirectWrite's
// system font collection for local font files outside fontscan's default
// directories and register them with FontMap.

var (
	dwriteDLL               = windows.NewLazySystemDLL("dwrite.dll")
	procDWriteCreateFactory = dwriteDLL.NewProc("DWriteCreateFactory")

	iidIDWriteFactory = windows.GUID{
		Data1: 0xb859ee5a,
		Data2: 0xd838,
		Data3: 0x4b5b,
		Data4: [8]byte{0xa2, 0xe8, 0x1a, 0xdc, 0x7d, 0x93, 0xdb, 0x48},
	}
	iidIDWriteLocalFontFileLoader = windows.GUID{
		Data1: 0xb2d9f3ec,
		Data2: 0xc9fe,
		Data3: 0x4a11,
		Data4: [8]byte{0xa2, 0xec, 0xd8, 0x62, 0x08, 0xf7, 0xc0, 0xa2},
	}
)

const dwriteFactoryTypeShared = 0

// comObject is a pointer-shaped handle to a Win32 COM interface whose first
// word points to its vtable.  Using a typed struct avoids uintptr-to-pointer
// conversions flagged by go vet.
type comObject struct {
	vtbl *[16]uintptr
}

// call invokes COM vtable slot with o as the implicit receiver.  The pragma
// tells the compiler that uintptr(unsafe.Pointer(&local)) arguments escape to
// the heap and stay live across syscall.SyscallN even if the goroutine stack
// grows or shrinks inside call.
//
//go:uintptrescapes
func (o *comObject) call(slot int, args ...uintptr) uintptr {
	all := make([]uintptr, 1+len(args))
	all[0] = uintptr(unsafe.Pointer(o))
	copy(all[1:], args)
	r, _, _ := syscall.SyscallN(o.vtbl[slot], all...)
	return r
}

func (o *comObject) release() {
	if o != nil {
		syscall.SyscallN(o.vtbl[2], uintptr(unsafe.Pointer(o)))
	}
}

func hresultOK(hr uintptr) bool { return int32(hr) >= 0 }

type extraFontEntry struct {
	font       *gotextfont.Font
	loc        fontscan.Location
	desc       gotextfont.Description
	normFamily string
}

type cachedExtraFile struct {
	size    int64
	modTime time.Time
	entries []extraFontEntry
}

var (
	extraFontsMu    sync.Mutex
	extraFontsCache = make(map[string]cachedExtraFile)
)

func extraSystemFontFamilies() []string {
	entries := loadExtraSystemFonts()
	if len(entries) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(entries))
	var families []string
	for _, e := range entries {
		if e.normFamily != "" && !seen[e.normFamily] {
			seen[e.normFamily] = true
			families = append(families, e.normFamily)
		}
	}
	return families
}

func addExtraSystemFonts(fm *fontscan.FontMap) {
	for _, e := range loadExtraSystemFonts() {
		fm.AddFace(gotextfont.NewFace(e.font), e.loc, e.desc)
	}
}

func loadExtraSystemFonts() []extraFontEntry {
	paths := dwriteExtraFontPaths()
	if len(paths) == 0 {
		return nil
	}
	extraFontsMu.Lock()
	defer extraFontsMu.Unlock()

	var out []extraFontEntry
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		key := strings.ToLower(p)
		if c, ok := extraFontsCache[key]; ok && c.size == info.Size() && c.modTime.Equal(info.ModTime()) {
			out = append(out, c.entries...)
			continue
		}
		entries := parseExtraFontFile(p)
		extraFontsCache[key] = cachedExtraFile{
			size:    info.Size(),
			modTime: info.ModTime(),
			entries: entries,
		}
		out = append(out, entries...)
	}
	return out
}

func parseExtraFontFile(path string) []extraFontEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	loaders, err := gotextot.NewLoaders(f)
	if err != nil {
		return nil
	}
	var raw []byte
	var entries []extraFontEntry
	for i, ld := range loaders {
		ft, err := gotextfont.NewFont(ld)
		if err != nil {
			continue
		}
		var desc gotextfont.Description
		desc, raw = gotextfont.Describe(ld, raw)
		norm := gotextfont.NormalizeFamily(desc.Family)
		if norm == "" {
			continue
		}
		entries = append(entries, extraFontEntry{
			font:       ft,
			loc:        fontscan.Location{File: path, Index: uint16(i)},
			desc:       desc,
			normFamily: norm,
		})
	}
	return entries
}

// dwriteExtraFontPaths enumerates local font file paths reported by
// DirectWrite's system font collection that lie outside fontscan's default
// Windows font directories.
func dwriteExtraFontPaths() []string {
	if err := dwriteDLL.Load(); err != nil {
		return nil
	}
	if err := procDWriteCreateFactory.Find(); err != nil {
		return nil
	}

	var factory *comObject
	hr, _, _ := procDWriteCreateFactory.Call(
		dwriteFactoryTypeShared,
		uintptr(unsafe.Pointer(&iidIDWriteFactory)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if !hresultOK(hr) || factory == nil {
		return nil
	}
	defer factory.release()

	// IDWriteFactory::GetSystemFontCollection (slot 3).  Pass checkForUpdates=TRUE
	// so config reloads pick up newly installed MSIX/Store fonts.
	var collection *comObject
	if !hresultOK(factory.call(3, uintptr(unsafe.Pointer(&collection)), 1)) || collection == nil {
		return nil
	}
	defer collection.release()

	defaultDirs, _ := fontscan.DefaultFontDirectories(discardLogger{})
	var skipPrefixes []string
	for _, d := range defaultDirs {
		d = strings.ToLower(filepath.Clean(d))
		if !strings.HasSuffix(d, `\`) {
			d += `\`
		}
		skipPrefixes = append(skipPrefixes, d)
	}

	seen := make(map[string]bool)
	var extra []string

	// IDWriteFontCollection::GetFontFamilyCount (slot 3) and GetFontFamily (slot 4).
	nFamilies := uint32(collection.call(3))
	for i := range nFamilies {
		var family *comObject
		if !hresultOK(collection.call(4, uintptr(i), uintptr(unsafe.Pointer(&family)))) || family == nil {
			continue
		}
		collectFamilyFontPaths(family, skipPrefixes, seen, &extra)
		family.release()
	}
	return extra
}

func collectFamilyFontPaths(family *comObject, skipPrefixes []string, seen map[string]bool, out *[]string) {
	// IDWriteFontList::GetFontCount (slot 4) and GetFont (slot 5).
	nFonts := uint32(family.call(4))
	for j := range nFonts {
		var fnt *comObject
		if !hresultOK(family.call(5, uintptr(j), uintptr(unsafe.Pointer(&fnt)))) || fnt == nil {
			continue
		}
		// Skip algorithmically simulated bold/oblique duplicates:
		// IDWriteFont::GetSimulations (slot 10).
		if uint32(fnt.call(10)) == 0 {
			collectFontFilePaths(fnt, skipPrefixes, seen, out)
		}
		fnt.release()
	}
}

func collectFontFilePaths(fnt *comObject, skipPrefixes []string, seen map[string]bool, out *[]string) {
	// IDWriteFont::CreateFontFace (slot 13).
	var face *comObject
	if !hresultOK(fnt.call(13, uintptr(unsafe.Pointer(&face)))) || face == nil {
		return
	}
	defer face.release()

	// IDWriteFontFace::GetFiles (slot 4): query count, then fetch files.
	var nFiles uint32
	if !hresultOK(face.call(4, uintptr(unsafe.Pointer(&nFiles)), 0)) || nFiles == 0 {
		return
	}
	files := make([]*comObject, nFiles)
	if !hresultOK(face.call(4, uintptr(unsafe.Pointer(&nFiles)), uintptr(unsafe.Pointer(&files[0])))) {
		return
	}
	for _, ff := range files[:nFiles] {
		if ff == nil {
			continue
		}
		if p := localFontFilePath(ff); p != "" {
			p = filepath.Clean(p)
			low := strings.ToLower(p)
			if !seen[low] && !hasAnyPrefix(low, skipPrefixes) {
				seen[low] = true
				*out = append(*out, p)
			}
		}
		ff.release()
	}
}

func localFontFilePath(ff *comObject) string {
	// IDWriteFontFile::GetLoader (slot 4).
	var loader *comObject
	if !hresultOK(ff.call(4, uintptr(unsafe.Pointer(&loader)))) || loader == nil {
		return ""
	}
	defer loader.release()

	// IUnknown::QueryInterface (slot 0) for IDWriteLocalFontFileLoader.
	var local *comObject
	if !hresultOK(loader.call(0, uintptr(unsafe.Pointer(&iidIDWriteLocalFontFileLoader)), uintptr(unsafe.Pointer(&local)))) || local == nil {
		return ""
	}
	defer local.release()

	// IDWriteFontFile::GetReferenceKey (slot 3).
	var refKey uintptr
	var refKeySize uint32
	if !hresultOK(ff.call(3, uintptr(unsafe.Pointer(&refKey)), uintptr(unsafe.Pointer(&refKeySize)))) || refKey == 0 {
		return ""
	}

	// IDWriteLocalFontFileLoader::GetFilePathLengthFromKey (slot 4).
	var pathLen uint32
	if !hresultOK(local.call(4, refKey, uintptr(refKeySize), uintptr(unsafe.Pointer(&pathLen)))) || pathLen == 0 {
		return ""
	}

	// IDWriteLocalFontFileLoader::GetFilePathFromKey (slot 5).
	buf := make([]uint16, pathLen+1)
	if !hresultOK(local.call(5, refKey, uintptr(refKeySize), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))) {
		return ""
	}
	return windows.UTF16ToString(buf)
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
