//go:build unix && !solaris

package pty

import "golang.org/x/sys/unix"

func (p *PTY) getTermios() (*unix.Termios, error) {
	return getTermios(int(p.master.Fd()))
}

func (p *PTY) getPgrp() (int, error) {
	return getPgrp(int(p.master.Fd()))
}
