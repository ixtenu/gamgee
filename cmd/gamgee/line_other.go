//go:build !unix

package main

import (
	"io"
	"os"

	"github.com/ixtenu/gamgee/internal/core"
)

func setupInteractiveLine(cfg *core.Config, stdin io.Reader, stdout, stderr io.Writer) (io.Reader, func(), func() os.Signal) {
	return stdin, func() {}, nil
}
