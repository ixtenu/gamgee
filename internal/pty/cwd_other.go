//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !solaris

package pty

// ProcessCWD returns the current working directory of pid, or "" on platforms
// where process CWD inspection is unavailable (falling back to OSC 7 / awd).
func ProcessCWD(int) string { return "" }
