//go:build !nogui && !windows

package gui

import "github.com/go-text/typesetting/fontscan"

func extraSystemFontFamilies() []string        { return nil }
func addExtraSystemFonts(fm *fontscan.FontMap) {}
