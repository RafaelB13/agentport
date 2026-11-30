package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/namedurl"
)

func freeLoopbackPort(t *testing.T) int {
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
		if probe, err := net.Listen("tcp6", "[::1]:0"); err != nil {
			return port
		} else {
			_ = probe.Close()
		}
	}
	t.Fatal("no free port")
	return 0
}

// startWithProxy runs a daemon whose proxy sits on free ports (never 80).
func startWithProxy(t *testing.T) (*Daemon, string) {
	t.Helper()
	d, err := StartWith(Options{ControlToken: "secret", Proxy: &ProxyConfig{Preferred: freeLoopbackPort(t), Fallback: freeLoopbackPort(t)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	status := d.Proxy.Status()
	if !status.Running {
		t.Fatalf("proxy not running: %+v", status)
	}
	return d, "127.0.0.1:" + strconv.Itoa(status.Port)
}

func viaProxy(t *testing.T, method, addr, host, path string) (int, string) {
	t.Helper()
	request, err := http.NewRequest(method, "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil}}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s via proxy: %v", method, host, err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

func routesBody(t *testing.T, table namedurl.Table) string {
	t.Helper()
	payload, err := json.Marshal(table)
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

func TestRoutesControlRequiresTheControlToken(t *testing.T) {
	d, _ := startWithProxy(t)
	base := "http://" + d.State.Address
	body := routesBody(t, namedurl.Table{Profile: "vortx", Routes: []namedurl.Route{{Name: "site", Remote: 3000, Local: 3000}}})
	for _, path := range []string{"/v1/control/routes", "/v1/control/routes/remove", "/v1/control/proxy"} {
		if response := send(t, http.MethodPost, base+path, "", body); response.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without token: %d, want 401", path, response.StatusCode)
		}
		if response := send(t, http.MethodPost, base+path, "Bearer t1", body); response.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with a session token: %d, want 401", path, response.StatusCode)
		}
	}
}

func TestPushedRoutesAreServedByTheProxy(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "backend %s %s", r.Method, r.URL.Path)
	}))
	defer backend.Close()
	local := backend.Listener.Addr().(*net.TCPAddr).Port
	d, addr := startWithProxy(t)
	base := "http://" + d.State.Address
	response := send(t, http.MethodPost, base+"/v1/control/routes", "Bearer secret",
		routesBody(t, namedurl.Table{Profile: "vortx", Routes: []namedurl.Route{{Name: "site", Remote: 3025, Local: local}}}))
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("push routes: %d %s", response.StatusCode, body)
	}
	var answer struct {
		Proxy namedurl.Status `json:"proxy"`
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	if !answer.Proxy.Running || answer.Proxy.Port != d.Proxy.Status().Port {
		t.Fatalf("push answer = %+v", answer)
	}
	if status, body := viaProxy(t, http.MethodGet, addr, "site.vortx.localhost", "/app"); status != http.StatusOK || body != "backend GET /app" {
		t.Fatalf("named route: %d %q", status, body)
	}
	if status, _ := viaProxy(t, http.MethodGet, addr, "3025.vortx.localhost", "/"); status != http.StatusOK {
		t.Fatalf("port route: %d", status)
	}
	// The Companion stops: its routes are removed.
	if response := send(t, http.MethodPost, base+"/v1/control/routes/remove", "Bearer secret", `{"profile":"vortx"}`); response.StatusCode != http.StatusOK {
		t.Fatalf("remove: %d", response.StatusCode)
	}
	if status, _ := viaProxy(t, http.MethodGet, addr, "site.vortx.localhost", "/"); status != http.StatusNotFound {
		t.Fatalf("after remove: %d, want 404", status)
	}
}

func TestTheProxyNeverReachesTheControlAPIs(t *testing.T) {
	d, addr := startWithProxy(t)
	base := "http://" + d.State.Address
	daemonPort := strings.TrimPrefix(d.State.Address, "127.0.0.1:")
	// A control path sent to the proxy is answered by the proxy, not the bridge.
	for _, host := range []string{"localhost", "vortx.localhost", "x.vortx.localhost"} {
		status, body := viaProxy(t, http.MethodPost, addr, host, "/v1/control/shutdown")
		if status != http.StatusNotFound || strings.Contains(body, "stopping") {
			t.Fatalf("Host %s /v1/control/shutdown via proxy: %d %q", host, status, body)
		}
	}
	if status, body := viaProxy(t, http.MethodGet, addr, "localhost", "/healthz"); status == http.StatusOK || body == "ok\n" {
		t.Fatalf("bridge health reached through the proxy: %d %q", status, body)
	}
	select {
	case <-d.Done():
		t.Fatal("the bridge stopped after a control path was sent to the proxy")
	default:
	}
	// A route to the bridge itself is refused.
	port, _ := strconv.Atoi(daemonPort)
	response := send(t, http.MethodPost, base+"/v1/control/routes", "Bearer secret",
		routesBody(t, namedurl.Table{Profile: "vortx", Routes: []namedurl.Route{{Name: "bridge", Remote: 3000, Local: port}}}))
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("route to the bridge port: %d, want 400", response.StatusCode)
	}
	// So is a route to a Companion's control API registered with the bridge.
	companion := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "companion control") }))
	defer companion.Close()
	companionAddr := companion.Listener.Addr().String()
	if response := send(t, http.MethodPost, base+"/v1/control/upstream", "Bearer secret",
		fmt.Sprintf(`{"id":"companion:vortx","address":%q,"token":"ct"}`, companionAddr)); response.StatusCode != http.StatusOK {
		t.Fatalf("register upstream: %d", response.StatusCode)
	}
	companionPort := companion.Listener.Addr().(*net.TCPAddr).Port
	response = send(t, http.MethodPost, base+"/v1/control/routes", "Bearer secret",
		routesBody(t, namedurl.Table{Profile: "vortx", Routes: []namedurl.Route{{Name: "panel", Remote: 3001, Local: companionPort}}}))
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("route to a Companion control port: %d, want 400", response.StatusCode)
	}
	if status, body := viaProxy(t, http.MethodGet, addr, "panel.vortx.localhost", "/"); status == http.StatusOK || strings.Contains(body, "companion control") {
		t.Fatalf("Companion control API reached through the proxy: %d %q", status, body)
	}
	// And the proxy's own port, which would loop.
	response = send(t, http.MethodPost, base+"/v1/control/routes", "Bearer secret",
		routesBody(t, namedurl.Table{Profile: "vortx", Routes: []namedurl.Route{{Name: "loop", Remote: 3002, Local: d.Proxy.Status().Port}}}))
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("route to the proxy port: %d, want 400", response.StatusCode)
	}
}

func TestRoutesAreRefusedWhenTheProxyIsOff(t *testing.T) {
	d, err := Start("secret")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	response := send(t, http.MethodPost, "http://"+d.State.Address+"/v1/control/routes", "Bearer secret",
		routesBody(t, namedurl.Table{Profile: "vortx"}))
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("routes with no proxy: %d, want 503", response.StatusCode)
	}
}

func TestRoutesLabelClashIsAConflict(t *testing.T) {
	d, _ := startWithProxy(t)
	base := "http://" + d.State.Address
	if response := send(t, http.MethodPost, base+"/v1/control/routes", "Bearer secret", routesBody(t, namedurl.Table{Profile: "Work_Server"})); response.StatusCode != http.StatusOK {
		t.Fatalf("first: %d", response.StatusCode)
	}
	if response := send(t, http.MethodPost, base+"/v1/control/routes", "Bearer secret", routesBody(t, namedurl.Table{Profile: "work-server"})); response.StatusCode != http.StatusConflict {
		t.Fatalf("clash: %d, want 409", response.StatusCode)
	}
}

func TestProxyStatusListsHostnamesAndRebinds(t *testing.T) {
	d, _ := startWithProxy(t)
	base := "http://" + d.State.Address
	send(t, http.MethodPost, base+"/v1/control/routes", "Bearer secret",
		routesBody(t, namedurl.Table{Profile: "vortx", Routes: []namedurl.Route{{Name: "site", Remote: 3000, Local: 3000}}}))
	response := send(t, http.MethodGet, base+"/v1/control/proxy", "Bearer secret", "")
	var info ProxyInfo
	if err := json.NewDecoder(response.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if !info.Status.Running || len(info.Hostnames) != 1 || info.Hostnames[0] != "site.vortx.localhost" {
		t.Fatalf("proxy info = %+v", info)
	}
	// Move to a new fallback port while the preferred one is busy.
	preferred := info.Status.Port
	_ = d.Proxy.Close()
	busy, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(preferred))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	next := freeLoopbackPort(t)
	response = send(t, http.MethodPost, base+"/v1/control/proxy", "Bearer secret", fmt.Sprintf(`{"preferred_port":%d,"fallback_port":%d}`, preferred, next))
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("rebind: %d %s", response.StatusCode, body)
	}
	if got := d.Proxy.Status().Port; got != next {
		t.Fatalf("port after rebind = %d, want %d", got, next)
	}
	for _, bad := range []string{`{"fallback_port":0}`, `{"fallback_port":70000}`, `{"preferred_port":-1,"fallback_port":47080}`, `not json`} {
		if response := send(t, http.MethodPost, base+"/v1/control/proxy", "Bearer secret", bad); response.StatusCode != http.StatusBadRequest {
			t.Errorf("rebind %s: %d, want 400", bad, response.StatusCode)
		}
	}
}

func TestDaemonCloseStopsTheProxy(t *testing.T) {
	d, err := StartWith(Options{ControlToken: "secret", Proxy: &ProxyConfig{Preferred: freeLoopbackPort(t), Fallback: freeLoopbackPort(t)}})
	if err != nil {
		t.Fatal(err)
	}
	port := d.Proxy.Status().Port
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second); err == nil {
		conn.Close()
		t.Fatal("proxy still listening after the bridge closed")
	}
}

func TestBridgeStartsWhenTheProxyCannotBind(t *testing.T) {
	port := freeLoopbackPort(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	d, err := StartWith(Options{ControlToken: "secret", Proxy: &ProxyConfig{Preferred: port, Fallback: port}})
	if err != nil {
		t.Fatalf("a busy proxy port stopped the bridge: %v", err)
	}
	defer d.Close()
	if status := d.Proxy.Status(); status.Running || status.Error == "" {
		t.Fatalf("proxy status = %+v, want not running with an error", status)
	}
	response := send(t, http.MethodPost, "http://"+d.State.Address+"/v1/control/routes", "Bearer secret", routesBody(t, namedurl.Table{Profile: "vortx"}))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("routes while the proxy is down: %d (the Companion must still learn the status)", response.StatusCode)
	}
}
