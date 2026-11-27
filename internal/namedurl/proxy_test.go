package namedurl

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// startProxy runs a Proxy on free loopback ports and returns it with the
// address a client dials. Port 80 is never used by the tests.
func startProxy(t *testing.T, options Options) (*Proxy, string) {
	t.Helper()
	if options.Preferred == 0 {
		options.Preferred = freePort(t)
	}
	if options.Fallback == 0 {
		options.Fallback = freePort(t)
	}
	p := New(options)
	if err := p.Start(); err != nil {
		t.Fatalf("start proxy: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	status := p.Status()
	if !status.Running || status.Port == 0 {
		t.Fatalf("proxy not running: %+v", status)
	}
	return p, "127.0.0.1:" + strconv.Itoa(status.Port)
}

// freePort returns a port that is free on 127.0.0.1 and, when the host has
// IPv6, on ::1.
func freePort(t *testing.T) int {
	t.Helper()
	for range 50 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		l6, err6 := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
		_ = l.Close()
		if err6 == nil {
			_ = l6.Close()
			return port
		}
		if !hasIPv6() {
			return port
		}
	}
	t.Fatal("no free port")
	return 0
}

func hasIPv6() bool {
	l, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func backendPort(t *testing.T, server *httptest.Server) int {
	t.Helper()
	return server.Listener.Addr().(*net.TCPAddr).Port
}

func newBackend(t *testing.T, handler http.Handler) (*httptest.Server, int) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server, backendPort(t, server)
}

// do sends a request through the proxy with the given Host header.
func do(t *testing.T, client *http.Client, method, addr, host, target string, body io.Reader) *http.Response {
	t.Helper()
	request, err := http.NewRequest(method, "http://"+addr+target, body)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	if client == nil {
		client = noProxyClient()
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s (Host %s): %v", method, target, host, err)
	}
	t.Cleanup(func() { response.Body.Close() })
	return response
}

func noProxyClient() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{Proxy: nil, DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       30 * time.Second,
	}
}

func readAll(t *testing.T, response *http.Response) string {
	t.Helper()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func mustSet(t *testing.T, p *Proxy, table Table) {
	t.Helper()
	if err := p.SetRoutes(table); err != nil {
		t.Fatalf("SetRoutes(%+v): %v", table, err)
	}
}

// patternReader yields n deterministic bytes without holding them in memory.
type patternReader struct{ left, offset int64 }

func (r *patternReader) Read(b []byte) (int, error) {
	if r.left <= 0 {
		return 0, io.EOF
	}
	n := int64(len(b))
	if n > r.left {
		n = r.left
	}
	for i := int64(0); i < n; i++ {
		b[i] = byte((r.offset + i) % 251)
	}
	r.offset += n
	r.left -= n
	return int(n), nil
}

func patternHash(n int64) string {
	h := sha256.New()
	_, _ = io.Copy(h, &patternReader{left: n})
	return hex.EncodeToString(h.Sum(nil))
}

func TestProxyStreamsLargeRequestAndResponseBodies(t *testing.T) {
	const size = 24 << 20
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			h := sha256.New()
			n, err := io.Copy(h, r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			fmt.Fprintf(w, "%d %s", n, hex.EncodeToString(h.Sum(nil)))
		case http.MethodGet:
			w.Header().Set("Content-Length", strconv.Itoa(size))
			_, _ = io.Copy(w, &patternReader{left: size})
		}
	}))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "test", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})

	post := do(t, nil, http.MethodPost, addr, "site.test.localhost", "/upload", &patternReader{left: size})
	if post.StatusCode != http.StatusOK {
		t.Fatalf("POST status %d", post.StatusCode)
	}
	if got, want := readAll(t, post), fmt.Sprintf("%d %s", size, patternHash(size)); got != want {
		t.Fatalf("POST body reached the backend changed: %q, want %q", got, want)
	}

	get := do(t, nil, http.MethodGet, addr, "site.test.localhost", "/big", nil)
	h := sha256.New()
	n, err := io.Copy(h, get.Body)
	if err != nil {
		t.Fatal(err)
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != patternHash(size) {
		t.Fatalf("GET body changed: %d bytes", n)
	}
}

func TestProxyDoesNotBufferAResponseBeforeSendingIt(t *testing.T) {
	release := make(chan struct{})
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(2<<20))
		_, _ = io.Copy(w, &patternReader{left: 1 << 20})
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.Copy(w, &patternReader{left: 1 << 20, offset: 1 << 20})
	}))
	defer close(release)
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "test", Routes: []Route{{Name: "big", Remote: 3000, Local: port}}})
	response := do(t, nil, http.MethodGet, addr, "big.test.localhost", "/", nil)
	got := make([]byte, 1<<20)
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(response.Body, got)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("read first half: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first half did not arrive while the backend was still writing: the proxy buffers responses")
	}
}

func TestProxyPreservesMethodPathQueryAndHeaders(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s|%s|%s|%s", r.Method, r.RequestURI, r.Header.Get("X-Custom"),
			strings.Join(r.Header.Values("X-Multi"), ","), r.Header.Get("Cookie"))
	}))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "test", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, "PROPFIND"} {
		request, err := http.NewRequest(method, "http://"+addr+"/a%2Fb/c%20d?x=1&y=%20&y=2&empty=", strings.NewReader("body"))
		if err != nil {
			t.Fatal(err)
		}
		request.Host = "site.test.localhost"
		request.Header.Set("X-Custom", "value")
		request.Header.Add("X-Multi", "one")
		request.Header.Add("X-Multi", "two")
		request.Header.Set("Cookie", "a=1; b=2")
		response, err := noProxyClient().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		got := readAll(t, response)
		response.Body.Close()
		want := method + " /a%2Fb/c%20d?x=1&y=%20&y=2&empty=|value|one,two|a=1; b=2"
		if got != want {
			t.Errorf("%s: backend saw %q, want %q", method, got, want)
		}
	}
}

func TestProxyStreamsServerSentEvents(t *testing.T) {
	second := make(chan struct{})
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "event: hmr\ndata: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-second:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "event: hmr\ndata: second\n\n")
		w.(http.Flusher).Flush()
	}))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "test", Routes: []Route{{Name: "vite", Remote: 5173, Local: port}}})
	response := do(t, nil, http.MethodGet, addr, "vite.test.localhost", "/events", nil)
	if ct := response.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	reader := bufio.NewReader(response.Body)
	readEvent := func() string {
		lines := make(chan string, 1)
		go func() {
			var event strings.Builder
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					lines <- "error: " + err.Error()
					return
				}
				if line == "\n" {
					lines <- event.String()
					return
				}
				event.WriteString(line)
			}
		}()
		select {
		case event := <-lines:
			return event
		case <-time.After(5 * time.Second):
			t.Fatal("event did not arrive before the stream ended: the proxy holds back SSE")
			return ""
		}
	}
	if event := readEvent(); event != "event: hmr\ndata: first\n" {
		t.Fatalf("first event %q", event)
	}
	close(second)
	if event := readEvent(); event != "event: hmr\ndata: second\n" {
		t.Fatalf("second event %q", event)
	}
}

func TestProxyUpgradesWebSocket(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*.localhost", "*.localhost:*"}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			kind, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if err := conn.Write(r.Context(), kind, append([]byte("echo:"), data...)); err != nil {
				return
			}
		}
	}))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "test", Routes: []Route{{Name: "hmr", Remote: 5173, Local: port}}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, response, err := websocket.Dial(ctx, "ws://"+addr+"/_hmr", &websocket.DialOptions{
		Host:       "hmr.test.localhost",
		HTTPClient: noProxyClient(),
		HTTPHeader: http.Header{"Origin": {"http://hmr.test.localhost"}},
	})
	if err != nil {
		t.Fatalf("dial through proxy: %v", err)
	}
	defer conn.CloseNow()
	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", response.StatusCode)
	}
	for i := range 3 {
		message := fmt.Sprintf("update %d", i)
		if err := conn.Write(ctx, websocket.MessageText, []byte(message)); err != nil {
			t.Fatal(err)
		}
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "echo:"+message {
			t.Fatalf("echo %q", data)
		}
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

func TestProxyRelaysARawUpgradeHandshake(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "echo-proto" {
			http.Error(w, "no upgrade", http.StatusBadRequest)
			return
		}
		conn, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = buffered.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo-proto\r\n\r\n")
		_ = buffered.Flush()
		line, err := buffered.ReadString('\n')
		if err != nil {
			return
		}
		_, _ = buffered.WriteString("upgraded:" + line)
		_ = buffered.Flush()
	}))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "test", Routes: []Route{{Name: "raw", Remote: 4000, Local: port}}})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprint(conn, "GET /socket HTTP/1.1\r\nHost: raw.test.localhost\r\nConnection: Upgrade\r\nUpgrade: echo-proto\r\n\r\n")
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusSwitchingProtocols || response.Header.Get("Upgrade") != "echo-proto" {
		t.Fatalf("handshake: %d %v", response.StatusCode, response.Header)
	}
	fmt.Fprint(conn, "ping\n")
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if line != "upgraded:ping\n" {
		t.Fatalf("after upgrade got %q", line)
	}
}

func hostEcho(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "host=%s xfh=%s xfp=%s xff=%s", r.Host, r.Header.Get("X-Forwarded-Host"),
		r.Header.Get("X-Forwarded-Proto"), r.Header.Get("X-Forwarded-For"))
}

func TestProxyKeepsTheOriginalHostByDefault(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(hostEcho))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	body := readAll(t, do(t, nil, http.MethodGet, addr, "site.vortx.localhost:47080", "/", nil))
	if !strings.HasPrefix(body, "host=site.vortx.localhost:47080 ") {
		t.Fatalf("backend saw %q, want the original Host", body)
	}
}

func TestProxyRewritesHostWhenAsked(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(hostEcho))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", RewriteHost: true, Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	body := readAll(t, do(t, nil, http.MethodGet, addr, "site.vortx.localhost:47080", "/", nil))
	want := fmt.Sprintf("host=localhost:%d xfh=site.vortx.localhost:47080 ", port)
	if !strings.HasPrefix(body, want) {
		t.Fatalf("backend saw %q, want prefix %q", body, want)
	}
}

func TestProxySetsForwardedHeadersAndDropsSpoofedOnes(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(hostEcho))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	request, err := http.NewRequest(http.MethodGet, "http://"+addr+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "site.vortx.localhost"
	request.Header.Set("X-Forwarded-For", "203.0.113.9")
	request.Header.Set("X-Forwarded-Host", "evil.example")
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("Forwarded", "for=203.0.113.9")
	response, err := noProxyClient().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body := readAll(t, response)
	want := "host=site.vortx.localhost xfh=site.vortx.localhost xfp=http xff=127.0.0.1"
	if body != want {
		t.Fatalf("backend saw %q, want %q", body, want)
	}
}

func TestProxyPortRouteAlwaysWorks(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "by port") }))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3025, Local: port}}})
	response := do(t, nil, http.MethodGet, addr, "3025.vortx.localhost", "/", nil)
	if response.StatusCode != http.StatusOK || readAll(t, response) != "by port" {
		t.Fatalf("port route: %d", response.StatusCode)
	}
}

func TestProxyUnknownNameListsTheProfileNames(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(hostEcho))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{
		{Name: "site", Remote: 3000, Local: port},
		{Name: "api", Remote: 4000, Local: port},
	}})
	response := do(t, nil, http.MethodGet, addr, "nope.vortx.localhost:47080", "/<script>alert(1)</script>?q=<img>", nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d, want 404", response.StatusCode)
	}
	if ct := response.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type %q", ct)
	}
	if response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("404 page without nosniff")
	}
	body := readAll(t, response)
	for _, want := range []string{"nope", "site.vortx.localhost", "api.vortx.localhost", ":3000", ":4000"} {
		if !strings.Contains(body, want) {
			t.Errorf("404 page lacks %q:\n%s", want, body)
		}
	}
	for _, bad := range []string{"<script>", "<img>", "alert(1)"} {
		if strings.Contains(body, bad) {
			t.Errorf("404 page reflects %q unescaped", bad)
		}
	}
}

func TestProxyRootPagesListProfilesAndNames(t *testing.T) {
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: 1}}})
	mustSet(t, p, Table{Profile: "Work_Server", Routes: []Route{{Name: "docs", Remote: 8000, Local: 2}}})
	root := do(t, nil, http.MethodGet, addr, "localhost", "/", nil)
	body := readAll(t, root)
	if root.StatusCode != http.StatusNotFound || !strings.Contains(body, "vortx.localhost") || !strings.Contains(body, "work-server.localhost") {
		t.Fatalf("root page %d:\n%s", root.StatusCode, body)
	}
	profile := do(t, nil, http.MethodGet, addr, "vortx.localhost", "/", nil)
	body = readAll(t, profile)
	if profile.StatusCode != http.StatusNotFound || !strings.Contains(body, "site.vortx.localhost") || strings.Contains(body, "docs.") {
		t.Fatalf("profile page %d:\n%s", profile.StatusCode, body)
	}
	unknown := do(t, nil, http.MethodGet, addr, "site.ghost.localhost", "/", nil)
	if unknown.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown profile: %d", unknown.StatusCode)
	}
	deep := do(t, nil, http.MethodGet, addr, "a.site.vortx.localhost", "/", nil)
	if deep.StatusCode != http.StatusNotFound {
		t.Fatalf("deep name: %d", deep.StatusCode)
	}
}

func TestProxyClosedBackendGives502(t *testing.T) {
	closed := freePort(t)
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3025, Local: closed}}})
	response := do(t, nil, http.MethodGet, addr, "site.vortx.localhost", "/", nil)
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", response.StatusCode)
	}
	body := readAll(t, response)
	if !strings.Contains(body, "closed") || !strings.Contains(body, ":3025") || !strings.Contains(body, strconv.Itoa(closed)) {
		t.Fatalf("502 page does not say the port is closed:\n%s", body)
	}
}

func TestProxyRejectsHostsOutsideLocalhost(t *testing.T) {
	hits := 0
	var mu sync.Mutex
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
	}))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	for _, host := range []string{"evil.example", "site.vortx.localhost.evil.example", "127.0.0.1", addr, "[::1]:80", "site.vortx"} {
		response := do(t, nil, http.MethodGet, addr, host, "/", nil)
		if response.StatusCode != http.StatusBadRequest {
			t.Errorf("Host %q: status %d, want 400", host, response.StatusCode)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 0 {
		t.Fatalf("backend reached %d times through a foreign Host", hits)
	}
}

// rawRequest writes one request on a fresh connection and returns the response.
func rawRequest(t *testing.T, addr, request string) *http.Response {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	t.Cleanup(func() { response.Body.Close() })
	return response
}

func TestProxyIsNotAnOpenProxy(t *testing.T) {
	hits := 0
	var mu sync.Mutex
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
	}))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	cases := []struct {
		name, request string
		want          []int
	}{
		{"absolute URI to another site", "GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n", []int{http.StatusBadRequest}},
		{"absolute URI with a localhost name", "GET http://site.vortx.localhost/ HTTP/1.1\r\nHost: site.vortx.localhost\r\n\r\n", []int{http.StatusBadRequest}},
		{"absolute URI with a mismatched Host", "GET http://example.com/ HTTP/1.1\r\nHost: site.vortx.localhost\r\n\r\n", []int{http.StatusBadRequest}},
		{"CONNECT", "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n", []int{http.StatusBadRequest, http.StatusMethodNotAllowed}},
		{"CONNECT to a localhost name", "CONNECT site.vortx.localhost:80 HTTP/1.1\r\nHost: site.vortx.localhost:80\r\n\r\n", []int{http.StatusBadRequest, http.StatusMethodNotAllowed}},
		{"asterisk form", "OPTIONS * HTTP/1.1\r\nHost: site.vortx.localhost\r\n\r\n", []int{http.StatusBadRequest}},
	}
	for _, c := range cases {
		response := rawRequest(t, addr, c.request)
		ok := false
		for _, status := range c.want {
			ok = ok || response.StatusCode == status
		}
		if !ok {
			t.Errorf("%s: status %d, want one of %v", c.name, response.StatusCode, c.want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 0 {
		t.Fatalf("backend reached %d times by a proxy-style request", hits)
	}
}

func TestProxyCapsHeaderSize(t *testing.T) {
	_, port := newBackend(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	p, addr := startProxy(t, Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	huge := strings.Repeat("a", MaxHeaderBytes+8192)
	response := rawRequest(t, addr, "GET / HTTP/1.1\r\nHost: site.vortx.localhost\r\nX-Big: "+huge+"\r\n\r\n")
	if response.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("status %d, want 431", response.StatusCode)
	}
}

func TestProxyRefusesRoutesToBlockedPorts(t *testing.T) {
	_, controlPort := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "control API") }))
	blocked := map[int]bool{controlPort: true}
	var mu sync.Mutex
	p, addr := startProxy(t, Options{Blocked: func(port int) bool {
		mu.Lock()
		defer mu.Unlock()
		return blocked[port]
	}})
	if err := p.SetRoutes(Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: controlPort}}}); err == nil {
		t.Fatal("route to a blocked port accepted")
	}
	// The proxy's own port is always refused: a route to it would loop.
	if err := p.SetRoutes(Table{Profile: "vortx", Routes: []Route{{Name: "loop", Remote: 3001, Local: p.Status().Port}}}); err == nil {
		t.Fatal("route to the proxy's own port accepted")
	}
	// A port that becomes blocked after its route was set is refused when served.
	mu.Lock()
	delete(blocked, controlPort)
	mu.Unlock()
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: controlPort}}})
	mu.Lock()
	blocked[controlPort] = true
	mu.Unlock()
	response := do(t, nil, http.MethodGet, addr, "site.vortx.localhost", "/", nil)
	if response.StatusCode == http.StatusOK || strings.Contains(readAll(t, response), "control API") {
		t.Fatalf("blocked port served through the proxy: %d", response.StatusCode)
	}
}

func TestProxyHandlesConcurrentRequests(t *testing.T) {
	const backends, workers, perWorker = 3, 24, 25
	p, addr := startProxy(t, Options{})
	var routes []Route
	for i := range backends {
		_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "backend-%d %s", i, r.URL.Query().Get("n"))
		}))
		routes = append(routes, Route{Name: fmt.Sprintf("app%d", i), Remote: 3000 + i, Local: port})
	}
	mustSet(t, p, Table{Profile: "vortx", Routes: routes})
	client := noProxyClient()
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range perWorker {
				which := (w + i) % backends
				request, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s/?n=%d-%d", addr, w, i), nil)
				request.Host = fmt.Sprintf("app%d.vortx.localhost", which)
				response, err := client.Do(request)
				if err != nil {
					errs <- err
					continue
				}
				body, _ := io.ReadAll(response.Body)
				response.Body.Close()
				if want := fmt.Sprintf("backend-%d %d-%d", which, w, i); string(body) != want {
					errs <- fmt.Errorf("got %q, want %q", body, want)
				}
			}
		}()
	}
	// Route updates race with the requests; the routes stay the same, so every
	// answer must still come from the right backend.
	for range 20 {
		mustSet(t, p, Table{Profile: "vortx", Routes: routes})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestProxyFollowsRouteUpdatesWhileRunning(t *testing.T) {
	_, one := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "one") }))
	_, two := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "two") }))
	p, addr := startProxy(t, Options{})
	get := func(host string) (int, string) {
		response := do(t, nil, http.MethodGet, addr, host, "/", nil)
		return response.StatusCode, readAll(t, response)
	}
	if status, _ := get("site.vortx.localhost"); status != http.StatusNotFound {
		t.Fatalf("before any route: %d", status)
	}
	// Added.
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: one}}})
	if status, body := get("site.vortx.localhost"); status != http.StatusOK || body != "one" {
		t.Fatalf("after add: %d %q", status, body)
	}
	// Another forward added next to it.
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: one}, {Name: "api", Remote: 4000, Local: two}}})
	if status, body := get("api.vortx.localhost"); status != http.StatusOK || body != "two" {
		t.Fatalf("second forward: %d %q", status, body)
	}
	// Renamed: the new name works and the old one says it moved away.
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "shop", Remote: 3000, Local: one}, {Name: "api", Remote: 4000, Local: two}}})
	if status, body := get("shop.vortx.localhost"); status != http.StatusOK || body != "one" {
		t.Fatalf("after rename: %d %q", status, body)
	}
	if status, _ := get("site.vortx.localhost"); status == http.StatusOK {
		t.Fatal("old name still routes after a rename")
	}
	// Local port moved (Edit dialog): the same name follows it.
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "shop", Remote: 3000, Local: two}, {Name: "api", Remote: 4000, Local: two}}})
	if _, body := get("shop.vortx.localhost"); body != "two" {
		t.Fatalf("after a local port change: %q", body)
	}
	// Closed: the name answers 502 and says the port was closed.
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "api", Remote: 4000, Local: two}}})
	status, body := get("shop.vortx.localhost")
	if status != http.StatusBadGateway || !strings.Contains(body, "closed") {
		t.Fatalf("after close: %d\n%s", status, body)
	}
	if status, _ := get("3000.vortx.localhost"); status != http.StatusBadGateway {
		t.Fatalf("port route after close: %d", status)
	}
	// The Companion stops: the profile is gone.
	p.RemoveRoutes("vortx")
	if status, _ := get("api.vortx.localhost"); status != http.StatusNotFound {
		t.Fatalf("after RemoveRoutes: %d", status)
	}
}

func TestProxyRoutesExpireWithoutRefresh(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
	_, port := newBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") }))
	p, addr := startProxy(t, Options{TTL: time.Minute, Now: clock})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	advance(50 * time.Second)
	if response := do(t, nil, http.MethodGet, addr, "site.vortx.localhost", "/", nil); response.StatusCode != http.StatusOK {
		t.Fatalf("within TTL: %d", response.StatusCode)
	}
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: port}}})
	advance(50 * time.Second)
	if response := do(t, nil, http.MethodGet, addr, "site.vortx.localhost", "/", nil); response.StatusCode != http.StatusOK {
		t.Fatalf("after a refresh: %d", response.StatusCode)
	}
	advance(2 * time.Minute)
	if response := do(t, nil, http.MethodGet, addr, "site.vortx.localhost", "/", nil); response.StatusCode != http.StatusNotFound {
		t.Fatalf("stale profile still routes: %d", response.StatusCode)
	}
	if names := p.Hostnames(); len(names) != 0 {
		t.Fatalf("stale hostnames listed: %v", names)
	}
}

func TestSetRoutesValidates(t *testing.T) {
	p := New(Options{})
	bad := map[string]Table{
		"empty profile":      {Profile: "", Routes: []Route{{Name: "a", Remote: 1, Local: 1}}},
		"profile with a dot": {Profile: "a.b", Routes: []Route{{Name: "a", Remote: 1, Local: 1}}},
		"name with markup":   {Profile: "p", Routes: []Route{{Name: "<b>x</b>", Remote: 1, Local: 1}}},
		"upper-case name":    {Profile: "p", Routes: []Route{{Name: "Site", Remote: 1, Local: 1}}},
		"digits-only name":   {Profile: "p", Routes: []Route{{Name: "3000", Remote: 1, Local: 1}}},
		"duplicate name":     {Profile: "p", Routes: []Route{{Name: "a", Remote: 1, Local: 1}, {Name: "a", Remote: 2, Local: 2}}},
		"duplicate remote":   {Profile: "p", Routes: []Route{{Name: "a", Remote: 1, Local: 1}, {Name: "b", Remote: 1, Local: 2}}},
		"remote port zero":   {Profile: "p", Routes: []Route{{Name: "a", Remote: 0, Local: 1}}},
		"local port too big": {Profile: "p", Routes: []Route{{Name: "a", Remote: 1, Local: 70000}}},
	}
	for name, table := range bad {
		if err := p.SetRoutes(table); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	tooMany := Table{Profile: "p"}
	for i := range MaxRoutes + 1 {
		tooMany.Routes = append(tooMany.Routes, Route{Name: fmt.Sprintf("n%d", i), Remote: i + 1, Local: i + 1})
	}
	if err := p.SetRoutes(tooMany); err == nil {
		t.Error("too many routes accepted")
	}
}

func TestSetRoutesRefusesALabelHeldByAnotherProfile(t *testing.T) {
	p := New(Options{})
	if err := p.SetRoutes(Table{Profile: "Work_Server", Routes: []Route{{Name: "a", Remote: 1, Local: 1}}}); err != nil {
		t.Fatal(err)
	}
	err := p.SetRoutes(Table{Profile: "work-server", Routes: []Route{{Name: "b", Remote: 2, Local: 2}}})
	if !errors.Is(err, ErrLabelInUse) {
		t.Fatalf("label clash: %v, want ErrLabelInUse", err)
	}
	// The owner may update its own routes, and the label frees up when it leaves.
	if err := p.SetRoutes(Table{Profile: "Work_Server", Routes: nil}); err != nil {
		t.Fatal(err)
	}
	p.RemoveRoutes("Work_Server")
	if err := p.SetRoutes(Table{Profile: "work-server", Routes: []Route{{Name: "b", Remote: 2, Local: 2}}}); err != nil {
		t.Fatalf("label not freed: %v", err)
	}
}

func TestHostnames(t *testing.T) {
	p := New(Options{})
	mustSet(t, p, Table{Profile: "vortx", Routes: []Route{{Name: "site", Remote: 3000, Local: 3000}, {Name: "api", Remote: 4000, Local: 4001}}})
	mustSet(t, p, Table{Profile: "lab", Routes: []Route{{Name: "docs", Remote: 8000, Local: 8000}}})
	got := strings.Join(p.Hostnames(), " ")
	want := "docs.lab.localhost api.vortx.localhost site.vortx.localhost"
	if got != want {
		t.Fatalf("Hostnames = %q, want %q", got, want)
	}
}
