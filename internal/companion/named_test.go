package companion

import (
	"context"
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

	"github.com/rafaelb13/agentport/internal/control"
	"github.com/rafaelb13/agentport/internal/daemon"
	"github.com/rafaelb13/agentport/internal/forward"
	"github.com/rafaelb13/agentport/internal/namedurl"
	"github.com/rafaelb13/agentport/internal/ports"
)

// memoryForwarder is a forward.Forwarder that only remembers what it was told:
// the "local end" of each forward is whatever local port the test picks.
type memoryForwarder struct {
	mu     sync.Mutex
	active map[int]int
}

func (f *memoryForwarder) Add(_ context.Context, remote, local int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active == nil {
		f.active = map[int]int{}
	}
	f.active[remote] = local
	return nil
}

func (f *memoryForwarder) Remove(_ context.Context, remote, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.active[remote]; !ok {
		return forward.ErrNotFound
	}
	delete(f.active, remote)
	return nil
}

func (f *memoryForwarder) List() []forward.Forward { return nil }

func (f *memoryForwarder) Reapply(context.Context) error { return nil }

// fakeRoutes records the tables a NamedAddresses pushes.
type fakeRoutes struct {
	mu      sync.Mutex
	tables  []namedurl.Table
	removed int
	status  namedurl.Status
	err     error
}

func (f *fakeRoutes) SetRoutes(table namedurl.Table) (namedurl.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tables = append(f.tables, table)
	return f.status, f.err
}

func (f *fakeRoutes) RemoveRoutes(string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed++
	return f.err
}

func (f *fakeRoutes) last() (namedurl.Table, int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.tables) == 0 {
		return namedurl.Table{}, 0, f.removed
	}
	return f.tables[len(f.tables)-1], len(f.tables), f.removed
}

// namedRig is a Store wired to a NamedAddresses, as the Companion wires them.
type namedRig struct {
	store    *ports.Store
	named    *NamedAddresses
	routes   *fakeRoutes
	settings *PanelSettings
	mu       sync.Mutex
}

func newNamedRig(t *testing.T, client RoutesClient) *namedRig {
	t.Helper()
	rig := &namedRig{settings: &PanelSettings{NamedAddresses: true}}
	if fake, ok := client.(*fakeRoutes); ok {
		rig.routes = fake
	}
	rig.named = &NamedAddresses{
		Profile: "vortx",
		Client:  client,
		Settings: func() PanelSettings {
			rig.mu.Lock()
			defer rig.mu.Unlock()
			return *rig.settings
		},
	}
	store, err := ports.NewStore(ports.Options{
		Profile:   "vortx",
		Forwarder: &memoryForwarder{},
		Busy:      func(int) bool { return false },
		NamedURL:  rig.named.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	rig.store = store
	rig.named.Store = store
	return rig
}

func (rig *namedRig) set(change func(*PanelSettings)) {
	rig.mu.Lock()
	change(rig.settings)
	rig.mu.Unlock()
}

func (rig *namedRig) open(t *testing.T, remote, local int, label string) {
	t.Helper()
	if _, err := rig.store.OpenByUser(context.Background(), remote, local); err != nil {
		t.Fatal(err)
	}
	if label != "" {
		if _, err := rig.store.EditForward(context.Background(), remote, ports.ForwardEdit{Label: &label}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNamedAddressesPushesTheRouteTableAndBuildsURLs(t *testing.T) {
	routes := &fakeRoutes{status: namedurl.Status{Running: true, Port: 47080}}
	rig := newNamedRig(t, routes)
	rig.open(t, 3025, 13025, "Site")
	rig.open(t, 5432, 5432, "")
	rig.named.Sync()
	table, pushes, _ := routes.last()
	if pushes != 1 || table.Profile != "vortx" || table.RewriteHost {
		t.Fatalf("table = %+v after %d pushes", table, pushes)
	}
	want := map[string]namedurl.Route{
		"site":  {Name: "site", Remote: 3025, Local: 13025},
		"p5432": {Name: "p5432", Remote: 5432, Local: 5432},
	}
	if len(table.Routes) != len(want) {
		t.Fatalf("routes = %+v", table.Routes)
	}
	for _, route := range table.Routes {
		if want[route.Name] != route {
			t.Errorf("route %+v, want %+v", route, want[route.Name])
		}
	}
	if got := rig.named.URL("site", "/app"); got != "http://site.vortx.localhost:47080/app" {
		t.Fatalf("URL = %q", got)
	}
	for _, f := range rig.store.Forwards("") {
		if f.RemotePort == 3025 && f.NamedURL != "http://site.vortx.localhost:47080" {
			t.Fatalf("forward info = %+v", f)
		}
	}
	status := rig.named.Status()
	if !status.Enabled || !status.Running || status.Port != 47080 || status.Domain != "vortx.localhost" {
		t.Fatalf("status = %+v", status)
	}
}

func TestNamedAddressesOnPort80HasNoPortInTheURL(t *testing.T) {
	routes := &fakeRoutes{status: namedurl.Status{Running: true, Port: 80}}
	rig := newNamedRig(t, routes)
	rig.named.Sync()
	if got := rig.named.URL("site", ""); got != "http://site.vortx.localhost" {
		t.Fatalf("URL = %q", got)
	}
}

func TestNamedAddressesSendsTheRewriteHostSetting(t *testing.T) {
	routes := &fakeRoutes{status: namedurl.Status{Running: true, Port: 47080}}
	rig := newNamedRig(t, routes)
	rig.set(func(s *PanelSettings) { s.RewriteHost = true })
	rig.named.Sync()
	if table, _, _ := routes.last(); !table.RewriteHost {
		t.Fatalf("table = %+v, want rewrite_host", table)
	}
}

func TestNamedAddressesTurnedOffRemovesRoutesAndURLs(t *testing.T) {
	routes := &fakeRoutes{status: namedurl.Status{Running: true, Port: 47080}}
	rig := newNamedRig(t, routes)
	rig.open(t, 3025, 3025, "site")
	rig.named.Sync()
	rig.set(func(s *PanelSettings) { s.NamedAddresses = false })
	rig.named.Sync()
	_, pushes, removed := routes.last()
	if pushes != 1 || removed != 1 {
		t.Fatalf("pushes %d, removes %d; want the routes removed once", pushes, removed)
	}
	if got := rig.named.URL("site", ""); got != "" {
		t.Fatalf("URL while off = %q", got)
	}
	if info := rig.store.Forwards("")[0]; info.NamedURL != "" || info.Name != "site" {
		t.Fatalf("forward info while off = %+v", info)
	}
	if status := rig.named.Status(); status.Enabled {
		t.Fatalf("status while off = %+v", status)
	}
}

func TestNamedAddressesReportsABridgeFailure(t *testing.T) {
	routes := &fakeRoutes{err: errors.New("bridge control returned HTTP 409: another profile already uses this address")}
	rig := newNamedRig(t, routes)
	rig.named.Sync()
	status := rig.named.Status()
	if status.Running || !strings.Contains(status.Error, "another profile") {
		t.Fatalf("status = %+v", status)
	}
	if got := rig.named.URL("site", ""); got != "" {
		t.Fatalf("URL after a failure = %q", got)
	}
	// A proxy that is up but could not bind is reported too.
	routes.mu.Lock()
	routes.err, routes.status = nil, namedurl.Status{Running: false, Error: "port 47080 is already in use on this machine", Fallback: 47080}
	routes.mu.Unlock()
	rig.named.Sync()
	if status := rig.named.Status(); status.Running || !strings.Contains(status.Error, "47080") || status.FallbackPort != 47080 {
		t.Fatalf("status = %+v", status)
	}
}

func TestNamedAddressesTouchesThePanelWhenTheURLsChange(t *testing.T) {
	routes := &fakeRoutes{status: namedurl.Status{Running: true, Port: 47080}}
	rig := newNamedRig(t, routes)
	before := rig.store.Version()
	rig.named.Sync()
	if rig.store.Version() == before {
		t.Fatal("learning the proxy port did not tell the panel to refresh")
	}
	settled := rig.store.Version()
	rig.named.Sync()
	if rig.store.Version() != settled {
		t.Fatal("a sync with nothing new changed the panel state")
	}
}

func TestNamedAddressesRunFollowsChangesRefreshesAndCleansUp(t *testing.T) {
	routes := &fakeRoutes{status: namedurl.Status{Running: true, Port: 47080}}
	rig := newNamedRig(t, routes)
	rig.named.Poll = 5 * time.Millisecond
	rig.named.Refresh = 80 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		rig.named.Run(ctx)
		close(done)
	}()
	waitFor(t, "first push", func() bool { _, n, _ := routes.last(); return n >= 1 })
	rig.open(t, 3025, 3025, "site")
	waitFor(t, "push after a new forward", func() bool {
		table, _, _ := routes.last()
		return len(table.Routes) == 1 && table.Routes[0].Name == "site"
	})
	_, count, _ := routes.last()
	waitFor(t, "periodic refresh", func() bool { _, n, _ := routes.last(); return n > count })
	rig.set(func(s *PanelSettings) { s.NamedAddresses = false })
	rig.named.Kick()
	waitFor(t, "removal after the setting is turned off", func() bool { _, _, removed := routes.last(); return removed >= 1 })
	rig.set(func(s *PanelSettings) { s.NamedAddresses = true })
	rig.named.Kick()
	_, count, _ = routes.last()
	waitFor(t, "push after the setting is turned back on", func() bool { _, n, _ := routes.last(); return n > count })
	_, _, removedBefore := routes.last()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if _, _, removed := routes.last(); removed != removedBefore+1 {
		t.Fatalf("routes not removed when the Companion stops (%d → %d)", removedBefore, removed)
	}
}

func freeLocalPort(t *testing.T) int {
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

// TestARealForwardIsRoutableEndToEnd runs the real bridge daemon with its proxy,
// the Store a Companion uses, and the control client: a forward opened in the
// Store becomes reachable at its named address and its port address, follows a
// rename, and answers 502 once closed.
func TestARealForwardIsRoutableEndToEnd(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("AGENTPORT_CONFIG_DIR", t.TempDir())
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "dev server: %s %s host=%s", r.Method, r.URL.RequestURI(), r.Host)
	}))
	defer backend.Close()
	local := backend.Listener.Addr().(*net.TCPAddr).Port

	d, err := daemon.StartWith(daemon.Options{ControlToken: "control-secret", Proxy: &daemon.ProxyConfig{Preferred: freeLocalPort(t), Fallback: freeLocalPort(t)}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	proxyPort := d.Proxy.Status().Port
	rig := newNamedRig(t, control.Routes{State: d.State})

	rig.open(t, 3025, local, "Vortx Site")
	rig.named.Sync()
	info := rig.store.Forwards("")[0]
	wantURL := "http://vortx-site.vortx.localhost:" + strconv.Itoa(proxyPort) + "/"
	if info.Name != "vortx-site" || info.NamedURL+"/" != wantURL {
		t.Fatalf("forward info = %+v, want named url %s", info, wantURL)
	}

	get := func(host, path string) (int, string) {
		request, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(proxyPort)+path, nil)
		request.Host = host
		client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil}}
		response, err := client.Do(request)
		if err != nil {
			t.Fatalf("GET %s%s: %v", host, path, err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	host := "vortx-site.vortx.localhost:" + strconv.Itoa(proxyPort)
	status, body := get(host, "/page?x=1")
	if status != http.StatusOK || body != "dev server: GET /page?x=1 host="+host {
		t.Fatalf("named address: %d %q", status, body)
	}
	if status, _ := get("3025.vortx.localhost", "/"); status != http.StatusOK {
		t.Fatalf("port address: %d", status)
	}

	// A custom name from the Edit dialog takes over.
	name := "shop"
	if _, err := rig.store.EditForward(context.Background(), 3025, ports.ForwardEdit{Name: &name}); err != nil {
		t.Fatal(err)
	}
	rig.named.Sync()
	if status, _ := get("shop.vortx.localhost", "/"); status != http.StatusOK {
		t.Fatalf("after rename: %d", status)
	}
	if status, _ := get("vortx-site.vortx.localhost", "/"); status == http.StatusOK {
		t.Fatal("old name still routes after a rename")
	}

	// Closed in the panel: the name says the port is closed.
	if err := rig.store.CloseByUser(3025); err != nil {
		t.Fatal(err)
	}
	rig.named.Sync()
	status, body = get("shop.vortx.localhost", "/")
	if status != http.StatusBadGateway || !strings.Contains(body, "closed") {
		t.Fatalf("after close: %d\n%s", status, body)
	}
	if info, err := control.ProxyInfo(d.State); err != nil || len(info.Hostnames) != 0 {
		t.Fatalf("hostnames after close = %+v, %v", info, err)
	}
}

func TestRemoteDetectorHintNeverWaitsForAScan(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	calls := 0
	detector := &RemoteDetector{Destination: "dev", Run: func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		calls++
		if calls > 1 {
			started <- struct{}{}
			<-release
		}
		return []byte(`{"ports":[{"port":5173,"bind":"127.0.0.1","process":"node"}]}`), nil
	}, DisplayName: func(p ports.DetectedPort) string {
		if p.Port == 5173 {
			return "web-app"
		}
		return ""
	}}
	if hint := detector.Hint(5173); hint != (ports.NameHint{}) {
		t.Fatalf("hint before any scan = %+v", hint)
	}
	if _, err := detector.Detect(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = detector.Detect(context.Background(), true) }()
	<-started
	hinted := make(chan ports.NameHint, 1)
	go func() { hinted <- detector.Hint(5173) }()
	select {
	case hint := <-hinted:
		if hint.Process != "node" || hint.Display != "web-app" {
			t.Fatalf("hint = %+v", hint)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Hint waited for a running scan")
	}
	close(release)
	if hint := detector.Hint(9999); hint != (ports.NameHint{}) {
		t.Fatalf("hint for an unknown port = %+v", hint)
	}
}

func TestPanelSettingsTurnNamedAddressesOnByDefault(t *testing.T) {
	t.Setenv("AGENTPORT_CONFIG_DIR", t.TempDir())
	settings, err := LoadPanelSettings("named")
	if err != nil || !settings.NamedAddresses || settings.RewriteHost {
		t.Fatalf("defaults = %+v, %v", settings, err)
	}
	// A file written before the setting existed keeps the default.
	path, _ := panelSettingsPath("named")
	if err := writePrivateJSON(path, "named.panel-", map[string]bool{"auto_open": false, "notify": true}); err != nil {
		t.Fatal(err)
	}
	settings, err = LoadPanelSettings("named")
	if err != nil || !settings.NamedAddresses || settings.AutoOpen {
		t.Fatalf("old file = %+v, %v", settings, err)
	}
}

func TestPanelSettingsPutKeepsFieldsTheBodyLeavesOut(t *testing.T) {
	settings := &PanelSettings{AutoOpen: true, Notify: true, NamedAddresses: true}
	_, base := startPanel(t, &recordingPorts{}, settings)
	request, _ := http.NewRequest(http.MethodPut, base+"api/settings", strings.NewReader(`{"notify":false}`))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("PUT = %d", response.StatusCode)
	}
	if !settings.AutoOpen || settings.Notify || !settings.NamedAddresses {
		t.Fatalf("settings = %+v, want only notify changed", settings)
	}
}

func TestProxySettingsRoundTripAndValidate(t *testing.T) {
	t.Setenv("AGENTPORT_CONFIG_DIR", t.TempDir())
	settings, err := LoadProxySettings()
	if err != nil || settings.FallbackPort != namedurl.DefaultFallbackPort {
		t.Fatalf("defaults = %+v, %v", settings, err)
	}
	if err := SaveProxySettings(ProxySettings{FallbackPort: 48080}); err != nil {
		t.Fatal(err)
	}
	if settings, err := LoadProxySettings(); err != nil || settings.FallbackPort != 48080 {
		t.Fatalf("saved = %+v, %v", settings, err)
	}
	for _, bad := range []int{0, -1, 65536, 80} {
		if err := SaveProxySettings(ProxySettings{FallbackPort: bad}); err == nil {
			t.Errorf("fallback port %d accepted", bad)
		}
	}
}

func TestPanelProxyEndpointShowsStatusAndChangesThePort(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("AGENTPORT_CONFIG_DIR", t.TempDir())
	var mu sync.Mutex
	port := 47080
	control, err := StartControlWith(ControlOptions{
		Profile: "panel",
		Status:  func() any { return map[string]any{"profile": "panel"} },
		Stop:    func() {},
		Named: func() NamedStatus {
			mu.Lock()
			defer mu.Unlock()
			return NamedStatus{Enabled: true, Running: true, Port: port, FallbackPort: port, Domain: "panel.localhost"}
		},
		SetProxyPort: func(next int) error {
			if next < 1024 {
				return errors.New("port too low")
			}
			mu.Lock()
			port = next
			mu.Unlock()
			return nil
		},
		Profiles:     func() ([]ProfileEntry, error) { return nil, nil },
		CloseProfile: func(string) (int, error) { return 0, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	base := ViewURL(control.State)
	response, body := fetchText(t, base+"api/named")
	if response.StatusCode != http.StatusOK || !strings.Contains(body, `"port":47080`) || !strings.Contains(body, `"domain":"panel.localhost"`) {
		t.Fatalf("GET named = %d %s", response.StatusCode, body)
	}
	put := func(contentType, payload string) (int, string) {
		request, _ := http.NewRequest(http.MethodPut, base+"api/named", strings.NewReader(payload))
		request.Header.Set("Content-Type", contentType)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(data)
	}
	if code, _ := put("text/plain", `{"fallback_port":48080}`); code != http.StatusForbidden {
		t.Fatalf("non-JSON PUT = %d", code)
	}
	if code, _ := put("application/json", `{"fallback_port":80}`); code != http.StatusBadRequest {
		t.Fatalf("refused port = %d", code)
	}
	if code, body := put("application/json", `{"fallback_port":48080}`); code != http.StatusOK || !strings.Contains(body, `"port":48080`) {
		t.Fatalf("PUT = %d %s", code, body)
	}
}
