//go:build unix

package remote

import (
	"errors"
	"fmt"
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

func secureSocket(path string) error {
	return os.Chmod(path, 0o600)
}

func isDeadSocket(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOTSOCK)
}
