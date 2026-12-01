package monitor

import (
	"errors"
	"net"
	"os"
	"testing"
)

// The helper must see a refused connect as the platform reports it, wrapped
// the way net.Dialer wraps it, and must not mistake other errors for it.
func TestIsConnRefused(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", refusedErrno)}
	if !isConnRefused(refused) {
		t.Errorf("refused connect not recognized: %v", refused)
	}
	if isConnRefused(errors.New("x")) {
		t.Error("plain error recognized as refused")
	}
	timeout := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errors.ErrUnsupported)}
	if isConnRefused(timeout) {
		t.Error("unrelated wrapped error recognized as refused")
	}
}
