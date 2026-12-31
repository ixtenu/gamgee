//go:build unix && !freebsd

package pty

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

func startChild(cfg StartConfig, slave *os.File) (*exec.Cmd, error) {
	cmd := &exec.Cmd{
		Path:   cfg.Path,
		Args:   cfg.Args,
		Dir:    cfg.Dir,
		Env:    cfg.Env,
		Stdin:  slave,
		Stdout: slave,
		Stderr: slave,
		SysProcAttr: &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
			Ctty:    0,
		},
	}
	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		return nil, err
	}
	if runtime.GOOS == "netbsd" {
		// On NetBSD, if a fast child writes more than readBufLimit and
		// exits before Read drains it, a synchronous last close of
		// slave can block in the kernel's 5-second ttywait drain wait.
		go slave.Close()
	} else {
		_ = slave.Close()
	}
	return cmd, nil
}
