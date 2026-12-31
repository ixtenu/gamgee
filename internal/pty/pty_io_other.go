//go:build unix && !freebsd

package pty

import "golang.org/x/sys/unix"

func initMasterFD(mfd int) error {
	return unix.SetNonblock(mfd, true)
}

func (p *PTY) writeMasterNonblock(mfd int, b []byte) (int, error) {
	return unix.Write(mfd, b)
}

func (*PTY) unblockMasterRead() {}

func (*PTY) scheduleExitUnblock() {}
