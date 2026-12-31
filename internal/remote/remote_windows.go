//go:build windows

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
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "gamgee", "run")
	}
	if dir, err := os.UserCacheDir(); err == nil && dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "gamgee", "run")
	}
	return filepath.Join(os.TempDir(), "gamgee")
}

func checkDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	return nil
}

func listenSocket(path string) (net.Listener, error) {
	os.Remove(path)
	return net.Listen("unix", path)
}

func isDeadSocket(err error) bool {
	// WSAECONNREFUSED (10061) and WSAENOTSOCK (10038).
	return errors.Is(err, syscall.Errno(10061)) || errors.Is(err, syscall.Errno(10038))
}
