//go:build unix

package remote

import (
	"fmt"
	"os"
	"path/filepath"
)

// Dir returns the directory that holds the sockets of running editors.
func Dir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "gamgee")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("gamgee-%d", os.Getuid()))
}

func checkDir(dir string) error {
	// The directory may be in a place others can write to; make sure it is
	// ours alone before trusting what connects.
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is not a private directory", dir)
	}
	return nil
}
