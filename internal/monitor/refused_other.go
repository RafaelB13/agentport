//go:build !windows

package monitor

import (
	"errors"
	"syscall"
)

// refusedErrno is the errno a connect returns when nothing listens on the
// port (ECONNREFUSED on Linux and macOS).
const refusedErrno = syscall.ECONNREFUSED

// isConnRefused reports whether err is a refused connection.
func isConnRefused(err error) bool {
	return errors.Is(err, refusedErrno)
}
