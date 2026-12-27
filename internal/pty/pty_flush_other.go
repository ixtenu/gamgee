//go:build unix && !linux

package pty

func (*PTY) flushSlaveInput() bool { return false }
