//go:build !nogui

package gui

import (
	"slices"
	"testing"

	"github.com/ixtenu/gamgee/internal/term"
)

func TestFindFiles(t *testing.T) {
	t.Setenv("HOME", "/home/v")
	files := []term.File{
		{Tag: 1, Name: ""},
		{Tag: 2, Name: "a.txt"},
		{Tag: 3, Name: "sub/b.txt"},
		{Tag: 4, Name: "/elsewhere/c.txt"},
		{Tag: 5, Name: "~/d.txt"},   // in the home directory
		{Tag: 6, Name: "./~/e.txt"}, // in a directory called ~
	}
	for _, c := range []struct {
		names   []string
		tags    []int
		wantErr bool
	}{
		{names: []string{"/home/u/a.txt"}, tags: []int{2}},
		{names: []string{"/elsewhere/c.txt", "/home/u/sub/b.txt"}, tags: []int{4, 3}},
		{names: []string{"/home/u"}, wantErr: true}, // not the nameless file
		{names: []string{"/home/u/a.txt", "/home/u/c.txt"}, wantErr: true},
		{names: []string{"/home/v/d.txt", "/home/u/~/e.txt"}, tags: []int{5, 6}},
	} {
		tags, err := findFiles(files, "/home/u", c.names)
		if (err != nil) != c.wantErr || !slices.Equal(tags, c.tags) {
			t.Errorf("findFiles(%q) = %v, %v; want %v, error %v", c.names, tags, err, c.tags, c.wantErr)
		}
	}
}
