//go:build unix && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !solaris

package pty

import (
	"os"

	"golang.org/x/sys/unix"
)

func openPTY() (*os.File, *os.File, error)  { return nil, nil, ErrUnsupported }
func getTermios(int) (*unix.Termios, error) { return nil, ErrUnsupported }
func setTermios(int, *unix.Termios) error   { return ErrUnsupported }
func getPgrp(int) (int, error)              { return 0, ErrUnsupported }
