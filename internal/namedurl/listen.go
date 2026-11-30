package namedurl

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"
)

// PreferredPort is tried first: with it the addresses need no :port. Binding it
// on a loopback address needs privileges on Linux (CAP_NET_BIND_SERVICE) and on
// macOS, which lifts the low-port rule only for wildcard binds; the proxy never
// binds a wildcard, so it usually ends up on the fallback port.
const PreferredPort = 80

// DefaultFallbackPort is used when the preferred port cannot be bound.
const DefaultFallbackPort = 47080

// probeTimeout bounds the connect that asks whether a loopback port is served.
const probeTimeout = 200 * time.Millisecond

// Listen binds the proxy on 127.0.0.1 and ::1, never on a wildcard address. It
// tries preferred, then fallback (a zero port is skipped), and returns the
// listeners, the bound port, why the preferred port was skipped (when it was),
// and an error when no port could be bound.
//
// A port is skipped when anything already accepts connections on it over
// loopback, even through a wildcard bind that would let our bind succeed on
// macOS: the proxy must not shadow another program's localhost port. A port that
// binds on 127.0.0.1 but is taken on ::1 is skipped too, or browsers that try ::1
// first would reach the other program. A host without IPv6 gets 127.0.0.1 only.
func Listen(preferred, fallback int) ([]net.Listener, int, error, error) {
	candidates := []int{}
	for _, port := range []int{preferred, fallback} {
		if port > 0 && port <= 65535 && (len(candidates) == 0 || candidates[0] != port) {
			candidates = append(candidates, port)
		}
	}
	if len(candidates) == 0 {
		return nil, 0, nil, errors.New("no proxy port is configured")
	}
	var preferredErr, lastErr error
	for i, port := range candidates {
		listeners, err := listenLoopback(port)
		if err == nil {
			return listeners, port, preferredErr, nil
		}
		if i == 0 && port == preferred && len(candidates) > 1 {
			preferredErr = err
		}
		lastErr = err
	}
	return nil, 0, preferredErr, lastErr
}

// listenLoopback binds port on 127.0.0.1 and, when the host has IPv6, on ::1.
func listenLoopback(port int) ([]net.Listener, error) {
	if served(port) {
		return nil, fmt.Errorf("port %d is already in use on this machine", port)
	}
	v4, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	v6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	if err != nil {
		if !ipv6Loopback() {
			return []net.Listener{v4}, nil
		}
		_ = v4.Close()
		return nil, err
	}
	return []net.Listener{v4, v6}, nil
}

// served reports whether something accepts TCP connections on 127.0.0.1 or ::1
// at port.
func served(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), probeTimeout)
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

// ipv6Loopback reports whether this host can bind ::1 at all.
func ipv6Loopback() bool {
	l, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}
