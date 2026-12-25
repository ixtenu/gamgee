package frontend

import (
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/ixtenu/gamgee/internal/term"
)

func TestFindFiles(t *testing.T) {
	prefix := ""
	if runtime.GOOS == "windows" {
		prefix = "C:"
	}
	absSlash := func(p string) string { return prefix + p }
	absOS := func(p string) string { return filepath.FromSlash(prefix + p) }

	t.Setenv("HOME", absSlash("/home/v"))
	files := []term.File{
		{Tag: 1, Name: ""},
		{Tag: 2, Name: "a.txt"},
		{Tag: 3, Name: "sub/b.txt"},
		{Tag: 4, Name: absSlash("/elsewhere/c.txt")},
		{Tag: 5, Name: "~/d.txt"},   // in the home directory
		{Tag: 6, Name: "./~/e.txt"}, // in a directory called ~
	}
	cases := []struct {
		names   []string
		tags    []int
		wantErr bool
	}{
		{names: []string{absOS("/home/u/a.txt")}, tags: []int{2}},
		{names: []string{absOS("/elsewhere/c.txt"), absOS("/home/u/sub/b.txt")}, tags: []int{4, 3}},
		{names: []string{absOS("/home/u")}, wantErr: true}, // not the nameless file
		{names: []string{absOS("/home/u/a.txt"), absOS("/home/u/c.txt")}, wantErr: true},
		{names: []string{absOS("/home/v/d.txt"), absOS("/home/u/~/e.txt")}, tags: []int{5, 6}},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, struct {
			names   []string
			tags    []int
			wantErr bool
		}{names: []string{`c:\ELSEWHERE\C.TXT`, `c:\home\V\D.txt`}, tags: []int{4, 5}})
	}
	for _, c := range cases {
		tags, err := findFiles(files, absSlash("/home/u"), c.names)
		if (err != nil) != c.wantErr || !slices.Equal(tags, c.tags) {
			t.Errorf("findFiles(%q) = %v, %v; want %v, error %v", c.names, tags, err, c.tags, c.wantErr)
		}
	}
}
