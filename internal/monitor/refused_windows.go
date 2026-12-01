//go:build windows

package monitor

import (
	"errors"
	"syscall"
)

// refusedErrno is WSAECONNREFUSED. syscall.ECONNREFUSED is not it on Windows:
// the Go runtime invents that value, while connectex returns this one.
const refusedErrno = syscall.Errno(10061)

// isConnRefused reports whether err is a refused connection.
func isConnRefused(err error) bool {
	return errors.Is(err, refusedErrno)
}
