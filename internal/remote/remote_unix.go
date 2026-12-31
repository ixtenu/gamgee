//go:build unix

package remote

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// Dir returns the directory that holds the sockets of running editors.
func Dir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "gamgee")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("gamgee-%d", os.Geteuid()))
}

func checkDir(dir string) error {
	// The directory may be in a place others can write to; make sure it is
	// ours alone before trusting what connects.
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || st.Uid != uint32(os.Geteuid()) || fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is not a private directory", dir)
	}
	return nil
}

// listenSocket binds, listens, and sets mode 0600 on a hidden temporary name
// before renaming it into place, so clients scanning for *.sock never see a
// half-initialized socket between bind(2) and listen(2) or before chmod.
func listenSocket(path string) (net.Listener, error) {
	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".t")
	os.Remove(tmp)
	ln, err := net.Listen("unix", tmp)
	if err != nil {
		if len(tmp) >= 100 {
			os.Remove(path)
			ln, err = net.Listen("unix", path)
			if err != nil {
				return nil, err
			}
			if err := os.Chmod(path, 0o600); err != nil {
				ln.Close()
				os.Remove(path)
				return nil, err
			}
			return ln, nil
		}
		return nil, err
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		ln.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		ln.Close()
		os.Remove(tmp)
		return nil, err
	}
	return ln, nil
}

func isDeadSocket(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOTSOCK)
}
