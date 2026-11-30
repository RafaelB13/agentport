package namedurl

import (
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// assertLoopbackOnly fails when a listener is not on 127.0.0.1 or ::1.
func assertLoopbackOnly(t *testing.T, addrs []net.Addr, port int) {
	t.Helper()
	if len(addrs) == 0 {
		t.Fatal("no listeners")
	}
	sawV4 := false
	for _, addr := range addrs {
		tcp, ok := addr.(*net.TCPAddr)
		if !ok {
			t.Fatalf("listener %v is not TCP", addr)
		}
		if !tcp.IP.IsLoopback() || tcp.IP.IsUnspecified() {
			t.Fatalf("listener on %v: not loopback", addr)
		}
		if tcp.Port != port {
			t.Fatalf("listener %v not on port %d", addr, port)
		}
		if tcp.IP.Equal(net.IPv4(127, 0, 0, 1)) {
			sawV4 = true
		}
	}
	if !sawV4 {
		t.Fatalf("no 127.0.0.1 listener among %v", addrs)
	}
	if hasIPv6() && len(addrs) != 2 {
		t.Fatalf("host has IPv6 but listeners are %v, want 127.0.0.1 and ::1", addrs)
	}
}

func closeAll(ls []net.Listener) {
	for _, l := range ls {
		_ = l.Close()
	}
}

func addrsOf(ls []net.Listener) []net.Addr {
	out := make([]net.Addr, 0, len(ls))
	for _, l := range ls {
		out = append(out, l.Addr())
	}
	return out
}

func TestListenUsesThePreferredPortOnLoopbackOnly(t *testing.T) {
	preferred, fallback := freePort(t), freePort(t)
	listeners, port, preferredErr, err := Listen(preferred, fallback)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(listeners)
	if port != preferred || preferredErr != nil {
		t.Fatalf("port %d (preferred error %v), want the preferred %d", port, preferredErr, preferred)
	}
	assertLoopbackOnly(t, addrsOf(listeners), preferred)
}

func TestListenFallsBackWhenThePreferredPortIsBusyOnIPv4(t *testing.T) {
	preferred, fallback := freePort(t), freePort(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(preferred))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	listeners, port, preferredErr, err := Listen(preferred, fallback)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(listeners)
	if port != fallback {
		t.Fatalf("port %d, want the fallback %d", port, fallback)
	}
	if preferredErr == nil {
		t.Fatal("no reason given for skipping the preferred port")
	}
	assertLoopbackOnly(t, addrsOf(listeners), fallback)
}

func TestListenFallsBackWhenThePreferredPortIsBusyOnIPv6(t *testing.T) {
	if !hasIPv6() {
		t.Skip("no IPv6 loopback")
	}
	preferred, fallback := freePort(t), freePort(t)
	busy, err := net.Listen("tcp6", "[::1]:"+strconv.Itoa(preferred))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	listeners, port, _, err := Listen(preferred, fallback)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(listeners)
	// Serving only 127.0.0.1 would send browsers that try ::1 first to the
	// other program, so a port busy on either address is skipped.
	if port != fallback {
		t.Fatalf("port %d, want the fallback %d", port, fallback)
	}
	assertLoopbackOnly(t, addrsOf(listeners), fallback)
}

func TestListenFailsWhenEveryPortIsBusy(t *testing.T) {
	preferred, fallback := freePort(t), freePort(t)
	for _, port := range []int{preferred, fallback} {
		busy, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			t.Fatal(err)
		}
		defer busy.Close()
	}
	listeners, _, _, err := Listen(preferred, fallback)
	if err == nil {
		closeAll(listeners)
		t.Fatal("Listen succeeded with every port busy")
	}
}

func TestStartReportsTheBoundPortAndAddresses(t *testing.T) {
	preferred, fallback := freePort(t), freePort(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(preferred))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	p := New(Options{Preferred: preferred, Fallback: fallback})
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	status := p.Status()
	if !status.Running || status.Port != fallback || status.Preferred != preferred || status.Fallback != fallback {
		t.Fatalf("status %+v", status)
	}
	if status.PreferredError == "" {
		t.Fatalf("status does not say why the preferred port was skipped: %+v", status)
	}
	for _, address := range status.Addresses {
		host, _, err := net.SplitHostPort(address)
		if err != nil || (host != "127.0.0.1" && host != "::1") {
			t.Fatalf("status address %q is not loopback", address)
		}
	}
}

func TestStartFailureIsReportedInStatus(t *testing.T) {
	port := freePort(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	p := New(Options{Preferred: port, Fallback: port})
	if err := p.Start(); err == nil {
		t.Fatal("Start succeeded on a busy port")
	}
	status := p.Status()
	if status.Running || status.Error == "" {
		t.Fatalf("status %+v, want not running with an error", status)
	}
}

func TestRebindMovesTheProxyToANewFallbackPort(t *testing.T) {
	preferred, first, next := freePort(t), freePort(t), freePort(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(preferred))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	p := New(Options{Preferred: preferred, Fallback: first})
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if got := p.Status().Port; got != first {
		t.Fatalf("started on %d, want %d", got, first)
	}
	if err := p.Rebind(preferred, next); err != nil {
		t.Fatal(err)
	}
	status := p.Status()
	if status.Port != next || status.Fallback != next || !status.Running {
		t.Fatalf("status after rebind %+v, want port %d", status, next)
	}
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	request, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(next)+"/", nil)
	request.Host = "localhost"
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("new port not served: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("new port answered %d, want the 404 index", response.StatusCode)
	}
	if conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(first), time.Second); err == nil {
		conn.Close()
		t.Fatal("old port still served after rebind")
	}
}
