//go:build !unix

package pty

import "errors"

// ErrUnsupported is returned on platforms without PTY support.
var ErrUnsupported = errors.New("pty not supported on this platform")

// ErrWriteCanceled is returned by Write when an in-flight write is canceled by
// Interrupt.
var ErrWriteCanceled = errors.New("pty write canceled")

type StartConfig struct {
	Path string
	Args []string
	Dir  string
	Env  []string
	Cols int
	Rows int
}

type PTY struct{}

func Start(StartConfig) (*PTY, error)                 { return nil, ErrUnsupported }
func (*PTY) Pid() int                                 { return 0 }
func (*PTY) WriteGen() uint64                         { return 0 }
func (*PTY) Read([]byte) (int, error)                 { return 0, ErrUnsupported }
func (*PTY) Write([]byte) (int, error)                { return 0, ErrUnsupported }
func (*PTY) WriteChecked(uint64, []byte) (int, error) { return 0, ErrUnsupported }
func (*PTY) SetSize(int, int) error                   { return ErrUnsupported }
func (*PTY) EchoEnabled() bool                        { return true }
func (*PTY) PasswordMode(bool) bool                   { return false }
func (*PTY) EraseByte() byte                          { return 0x7f }
func (*PTY) ForegroundPgid() int                      { return 0 }
func (*PTY) CWD() string                              { return "" }
func (*PTY) Interrupt() error                         { return ErrUnsupported }
func (*PTY) SendEOF(bool) error                       { return ErrUnsupported }
func (*PTY) SendEOFChecked(uint64, bool) error        { return ErrUnsupported }
func (*PTY) Hangup() error                            { return nil }
func (*PTY) Close() error                             { return nil }
func (*PTY) Wait() (int, error)                       { return 1, ErrUnsupported }
