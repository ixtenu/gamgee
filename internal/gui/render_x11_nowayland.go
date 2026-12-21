//go:build !nogui && (openbsd || (((linux && !android) || freebsd) && nowayland)) && !nox11 && !noopengl

package gui

func waylandAvailable() bool { return false }
