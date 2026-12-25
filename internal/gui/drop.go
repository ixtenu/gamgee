//go:build !nogui

package gui

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/ixtenu/gamgee/internal/core"
)

// A dropItem is one entry from an external file drop: either a local filesystem
// path or an already-classified error string (such as a non-local URI).
type dropItem struct {
	path string
	err  string
}

// queueDrop appends items from a drop event and wakes the window loop.  It may
// be called from any goroutine or OS callback thread.
func (u *ui) queueDrop(items []dropItem) {
	if len(items) == 0 {
		return
	}
	u.dropMu.Lock()
	u.drops = append(u.drops, items)
	u.dropMu.Unlock()
	u.wake()
}

func (u *ui) takeDrops() [][]dropItem {
	u.dropMu.Lock()
	batches := u.drops
	u.drops = nil
	u.dropMu.Unlock()
	return batches
}

// applyDrops turns queued drop batches into B commands for valid files and
// ?drop: messages for items that cannot be opened.
func (u *ui) applyDrops(batches [][]dropItem) {
	for _, batch := range batches {
		for _, item := range batch {
			cmd, msg := openDropItem(item, runtime.GOOS)
			if msg != "" {
				u.term.Message(msg)
				continue
			}
			if cmd != "" {
				u.term.Command(cmd)
			}
		}
	}
}

// openDropItem validates one dropped item and returns either a sam B command to
// open it or a ?drop: diagnostic line for the command window.
func openDropItem(item dropItem, goos string) (cmd, msg string) {
	if item.err != "" {
		return "", "?drop: " + item.err
	}
	path := item.path
	if !utf8.ValidString(path) {
		return "", fmt.Sprintf("?drop: %q: cannot open a file whose name is not valid UTF-8", path)
	}
	if strings.ContainsRune(path, '\n') {
		// A command ends at a newline, and no quoting gets past one.
		return "", fmt.Sprintf("?drop: %q: cannot open a file whose name contains a newline", path)
	}
	if strings.ContainsRune(path, '\x00') {
		return "", fmt.Sprintf("?drop: %q: cannot open a file whose name contains a NUL byte", path)
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if !utf8.ValidString(path) {
		return "", fmt.Sprintf("?drop: %q: cannot open a file whose name is not valid UTF-8", path)
	}
	if strings.ContainsRune(path, '\n') {
		return "", fmt.Sprintf("?drop: %q: cannot open a file whose name contains a newline", path)
	}
	fi, err := os.Stat(path)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			return "", fmt.Sprintf("?drop: %s: %v", path, pe.Err)
		}
		return "", fmt.Sprintf("?drop: %s: %v", path, err)
	}
	if fi.IsDir() {
		return "", fmt.Sprintf("?drop: %s: is a directory", path)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Sprintf("?drop: %s: not a regular file", path)
	}
	cmdPath := path
	if goos == "windows" {
		cmdPath = filepath.ToSlash(path)
	}
	return "B " + core.QuoteName(cmdPath), ""
}

// parseURIList parses an RFC 2483 text/uri-list payload into drop items.
// Comment lines (#...) and blank lines are ignored.  Local file:// URIs (empty
// host, "localhost", or matching hostname) become paths; other schemes and
// remote hosts become error items so the user sees why they were skipped.
func parseURIList(data []byte, hostname string) []dropItem {
	text := strings.TrimRight(string(data), "\x00")
	var items []dropItem
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || u.Scheme == "" {
			items = append(items, dropItem{err: fmt.Sprintf("%s: invalid URI", line)})
			continue
		}
		if !strings.EqualFold(u.Scheme, "file") {
			items = append(items, dropItem{err: fmt.Sprintf("%s: not a local file", line)})
			continue
		}
		if !isLocalFileHost(u.Host, hostname) {
			items = append(items, dropItem{err: fmt.Sprintf("%s: not a local file", line)})
			continue
		}
		if u.Path == "" {
			items = append(items, dropItem{err: fmt.Sprintf("%s: invalid URI", line)})
			continue
		}
		items = append(items, dropItem{path: u.Path})
	}
	return items
}

func isLocalFileHost(host, hostname string) bool {
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	return hostname != "" && strings.EqualFold(host, hostname)
}
