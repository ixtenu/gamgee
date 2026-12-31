//go:build freebsd

package pty

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

type fiodgnameArg struct {
	Len int32
	Buf *byte
}

func openPTY() (master, slave *os.File, err error) {
	mfd, _, errno := unix.Syscall(unix.SYS_POSIX_OPENPT, uintptr(unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC), 0, 0)
	if errno != 0 {
		return nil, nil, errno
	}
	master = os.NewFile(mfd, "ptmx")
	var buf [128]byte
	arg := fiodgnameArg{Len: int32(len(buf)), Buf: &buf[0]}
	// FIODGNAME = _IOW('f', 120, struct fiodgname_arg)
	fiodgname := uintptr(0x80000000) | (unsafe.Sizeof(arg) << 16) | (uintptr('f') << 8) | 120
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, mfd, fiodgname, uintptr(unsafe.Pointer(&arg))); errno != 0 {
		master.Close()
		return nil, nil, errno
	}
	n := bytes.IndexByte(buf[:], 0)
	if n <= 0 {
		master.Close()
		return nil, nil, errors.New("empty pty slave name")
	}
	sname := "/dev/" + string(buf[:n])
	sfd, err := unix.Open(sname, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	slave = os.NewFile(uintptr(sfd), sname)
	return master, slave, nil
}

func getTermios(fd int) (*unix.Termios, error) {
	return unix.IoctlGetTermios(fd, unix.TIOCGETA)
}

func setTermios(fd int, t *unix.Termios) error {
	return unix.IoctlSetTermios(fd, unix.TIOCSETA, t)
}

func getPgrp(fd int) (int, error) {
	v, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return ioctlPgrp32(v), err
}

// checkExecTarget validates cfg.Path before launching the /bin/sh sync wrapper
// so missing or non-executable targets fail synchronously in Start instead of
// asynchronously inside the wrapper shell.
func checkExecTarget(cfg StartConfig) error {
	target := cfg.Path
	if target == "" {
		return &os.PathError{Op: "exec", Path: target, Err: syscall.ENOENT}
	}
	if !filepath.IsAbs(target) && cfg.Dir != "" {
		target = cfg.Dir + "/" + target
	}
	fi, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return &os.PathError{Op: "exec", Path: cfg.Path, Err: syscall.EACCES}
	}
	if err := unix.Access(target, unix.X_OK); err != nil {
		return &os.PathError{Op: "exec", Path: cfg.Path, Err: err}
	}
	return nil
}

// startChild runs the command behind a minimal /bin/sh sync wrapper that waits
// for EOF on fd 3 before exec'ing cfg.Path.
//
// Go's os/exec.Cmd.Start (via syscall.ForkExec) keeps the parent's slave fd
// open until after execve completes in the child.  On FreeBSD, if a
// fast-exiting session leader finishes writing and exits before the parent
// calls slave.Close, exit1 sees another open reference to the slave, skips
// ttydev_close/tty_drain, and calls VOP_REVOKE -> tty_flush(FWRITE),
// discarding unread bytes from ttyoutq.  Holding the child on the sync pipe
// until after slave.Close guarantees the child's exit is the last close of the
// slave so tty_drain blocks exit1 until the master drains all output.
func startChild(cfg StartConfig, slave *os.File) (*exec.Cmd, error) {
	if err := checkExecTarget(cfg); err != nil {
		_ = slave.Close()
		return nil, err
	}
	syncR, syncW, err := os.Pipe()
	if err != nil {
		_ = slave.Close()
		return nil, err
	}
	execPath := cfg.Path
	if !strings.Contains(execPath, "/") {
		execPath = "./" + execPath
	}
	args := make([]string, 0, 5+len(cfg.Args))
	args = append(args, "sh", "-c", `IFS= read -r _ <&3; exec 3<&-; exec -- "$@"`, "_", execPath)
	if len(cfg.Args) > 1 {
		args = append(args, cfg.Args[1:]...)
	}
	cmd := &exec.Cmd{
		Path:       "/bin/sh",
		Args:       args,
		Dir:        cfg.Dir,
		Env:        cfg.Env,
		Stdin:      slave,
		Stdout:     slave,
		Stderr:     slave,
		ExtraFiles: []*os.File{syncR},
		SysProcAttr: &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
			Ctty:    0,
		},
	}
	if err := cmd.Start(); err != nil {
		_ = syncR.Close()
		_ = syncW.Close()
		_ = slave.Close()
		return nil, err
	}
	_ = syncR.Close()
	_ = slave.Close()
	_ = syncW.Close()
	return cmd, nil
}
