//go:build unix && !solaris

package pty

import "golang.org/x/sys/unix"

func (p *PTY) getTermiosFD(mfd int) (*unix.Termios, error) {
	return getTermios(mfd)
}

func (p *PTY) getPgrpFD(mfd int) (int, error) {
	return getPgrp(mfd)
}
