package portscan

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "containers", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseContainersEngineAPI(t *testing.T) {
	got, err := parseContainers(readFixture(t, "engine_api.json"), "docker")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d containers, want 3: %+v", len(got), got)
	}
	db := got[0]
	if db.Name != "shop-db-1" || db.Image != "postgres:16" || db.Engine != "docker" ||
		db.ID != "8dfafdbc3a40b2c9c0a8e3e9f6d7c1b2a3f4e5d6c7b8a9f0e1d2c3b4a5f6e7d8" {
		t.Errorf("db = %+v", db)
	}
	if db.Labels[labelComposeProject] != "shop" || db.Labels[labelComposeService] != "db" || db.Labels[labelComposeDir] != "/home/dev/shop" {
		t.Errorf("db labels = %v", db.Labels)
	}
	wantPorts := []publishedPort{{HostIP: "0.0.0.0", HostPort: 15432, ContainerPort: 5432, Proto: "tcp"}, {HostIP: "::", HostPort: 15432, ContainerPort: 5432, Proto: "tcp"}}
	if !reflect.DeepEqual(db.Ports, wantPorts) {
		t.Errorf("db ports = %+v, want %+v", db.Ports, wantPorts)
	}
	// An exposed but unpublished port (no PublicPort) is not a published one.
	if want := []publishedPort{{HostIP: "127.0.0.1", HostPort: 6379, ContainerPort: 6379, Proto: "tcp"}}; !reflect.DeepEqual(got[1].Ports, want) {
		t.Errorf("cache ports = %+v, want %+v", got[1].Ports, want)
	}
	if got[2].Name != "hostnet-api" || len(got[2].Ports) != 0 {
		t.Errorf("host network container = %+v", got[2])
	}
}

func TestParseContainersDockerPSLines(t *testing.T) {
	got, err := parseContainers(readFixture(t, "docker_ps.jsonl"), "docker")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d containers, want 2", len(got))
	}
	db := got[0]
	if db.Name != "shop-db-1" || db.Image != "postgres:16" {
		t.Errorf("db = %+v", db)
	}
	wantLabels := map[string]string{
		"com.docker.compose.config-hash":          "abc",
		labelComposeProject:                       "shop",
		"com.docker.compose.project.config_files": "/home/dev/shop/compose.yaml,/home/dev/shop/compose.override.yaml",
		labelComposeDir:                           "/home/dev/shop",
		labelComposeService:                       "db",
	}
	if !reflect.DeepEqual(db.Labels, wantLabels) {
		t.Errorf("labels = %v\nwant %v", db.Labels, wantLabels)
	}
	if want := []publishedPort{{"0.0.0.0", 15432, 5432, "tcp"}, {"::", 15432, 5432, "tcp"}}; !reflect.DeepEqual(db.Ports, want) {
		t.Errorf("db ports = %+v", db.Ports)
	}
	web := got[1]
	if web.Name != "web" {
		t.Errorf("a linked alias was taken as the name: %q", web.Name)
	}
	wantWeb := []publishedPort{
		{"0.0.0.0", 8000, 80, "tcp"}, {"0.0.0.0", 8001, 81, "tcp"},
		{"::", 8000, 80, "tcp"}, {"::", 8001, 81, "tcp"},
		{"0.0.0.0", 5353, 53, "udp"},
	}
	if !reflect.DeepEqual(web.Ports, wantWeb) {
		t.Errorf("web ports = %+v\nwant %+v", web.Ports, wantWeb)
	}
}

func TestParseContainersPodman(t *testing.T) {
	got, err := parseContainers(readFixture(t, "podman_ps.json"), "podman")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d containers", len(got))
	}
	c := got[0]
	if c.Name != "lab_cache_1" || c.Image != "docker.io/library/redis:7" || c.Engine != "podman" ||
		c.Labels[labelComposeService] != "cache" || c.Labels[labelComposeProject] != "lab" {
		t.Errorf("podman container = %+v", c)
	}
	want := []publishedPort{{"", 16379, 6379, "tcp"}, {"127.0.0.1", 19000, 9000, "tcp"}, {"127.0.0.1", 19001, 9001, "tcp"}, {"127.0.0.1", 19002, 9002, "tcp"}}
	if !reflect.DeepEqual(c.Ports, want) {
		t.Errorf("ports = %+v\nwant %+v", c.Ports, want)
	}
}

func TestParseContainersRejectsGarbage(t *testing.T) {
	if _, err := parseContainers([]byte("Cannot connect to the Docker daemon"), "docker"); err == nil {
		t.Error("expected an error for text that is not JSON")
	}
	if got, err := parseContainers([]byte("  \n"), "docker"); err != nil || got != nil {
		t.Errorf("empty output = %v, %v; want nothing and no error", got, err)
	}
}

func TestParsePortsText(t *testing.T) {
	tests := []struct {
		in   string
		want []publishedPort
	}{
		{"0.0.0.0:3000->3000/tcp", []publishedPort{{"0.0.0.0", 3000, 3000, "tcp"}}},
		{":::3000->3000/tcp", []publishedPort{{"::", 3000, 3000, "tcp"}}},
		{"[::1]:9229->9229/tcp", []publishedPort{{"::1", 9229, 9229, "tcp"}}},
		{"127.0.0.1:49153->80/tcp", []publishedPort{{"127.0.0.1", 49153, 80, "tcp"}}},
		{"5432/tcp", nil},
		{"0.0.0.0:abc->80/tcp", nil},
		{"0.0.0.0:9-8->80/tcp", nil},
		{"", nil},
	}
	for _, tt := range tests {
		if got := parsePortsText(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("parsePortsText(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestIsContainerProxy(t *testing.T) {
	yes := [][2]string{
		{"docker-proxy", ""},
		{"", "/usr/bin/docker-proxy -proto tcp -host-ip 0.0.0.0 -host-port 8080"},
		{"rootlesskit", ""},
		{"rootlessport", ""},
		{"slirp4netns", ""},
		{"pasta", ""},
		{"pasta.avx2", ""},
		{"containerd-shim-runc-v2", ""},
		{"conmon", ""},
		{"com.docker.backend", ""},
		{"com.docke", ""}, // lsof's 9-character cut
		{"vpnkit-bridge", ""},
		{"gvproxy", ""},
	}
	for _, c := range yes {
		if !isContainerProxy(c[0], c[1]) {
			t.Errorf("isContainerProxy(%q, %q) = false", c[0], c[1])
		}
	}
	no := [][2]string{{"node", "node server.js"}, {"postgres", ""}, {"", ""}, {"python3", "python3 -m docker"}}
	for _, c := range no {
		if isContainerProxy(c[0], c[1]) {
			t.Errorf("isContainerProxy(%q, %q) = true", c[0], c[1])
		}
	}
}

func TestNeedsContainers(t *testing.T) {
	if key := needsContainers([]Listener{{Port: 3000, PID: 10, Process: "node"}}); key != "" {
		t.Errorf("plain processes need no engine, key = %q", key)
	}
	ls := []Listener{
		{Port: 8080, PID: 7, Process: "docker-proxy"},
		{Port: 5432}, // owner not visible to this user
		{Port: 9000, PID: 8, Process: "api", ContainerID: "fedcba987654"},
		{Port: 3000, PID: 9, Process: "node"},
	}
	if got, want := needsContainers(ls), "id:fedcba987654,port:5432,port:8080"; got != want {
		t.Errorf("key = %q, want %q", got, want)
	}
}

func TestApplyContainers(t *testing.T) {
	containers, err := parseContainers(readFixture(t, "engine_api.json"), "docker")
	if err != nil {
		t.Fatal(err)
	}
	ls := []Listener{
		{Port: 15432, Bind: "0.0.0.0", PID: 900, Process: "docker-proxy", Cmdline: "/usr/bin/docker-proxy -proto tcp"},
		{Port: 6379, Bind: "127.0.0.1", User: "root"}, // root's docker-proxy, unreadable
		{Port: 7000, Bind: "127.0.0.1", PID: 33, Process: "api", ContainerID: "fedcba987654", Engine: "docker"},
		{Port: 15432, Bind: "::1", PID: 41, Process: "node"}, // a real process is never renamed
		{Port: 7001, Bind: "127.0.0.1", PID: 34, Process: "worker", ContainerID: "999999999999"},
	}
	applyContainers(ls, containers)

	db := ls[0]
	if db.Container != "shop-db-1" || db.ContainerID != "8dfafdbc3a40" || db.Image != "postgres:16" || db.Engine != "docker" ||
		db.ComposeProject != "shop" || db.ComposeService != "db" || db.ComposeDir != "/home/dev/shop" || db.ContainerPort != "5432/tcp" {
		t.Errorf("docker-proxy listener = %+v", db)
	}
	if ls[1].Container != "cache" || ls[1].Image != "redis:7-alpine" || ls[1].ContainerPort != "6379/tcp" || ls[1].ComposeService != "" {
		t.Errorf("hidden owner = %+v", ls[1])
	}
	if hn := ls[2]; hn.Container != "hostnet-api" || hn.ContainerID != "fedcba987654" || hn.ComposeService != "api" || hn.ContainerPort != "" {
		t.Errorf("host network container = %+v", hn)
	}
	if ls[3].Container != "" || ls[3].Image != "" {
		t.Errorf("a plain process got container fields: %+v", ls[3])
	}
	if ls[4].Container != "" || ls[4].ContainerID != "999999999999" {
		t.Errorf("an unknown container id must be kept as is: %+v", ls[4])
	}
}

func TestPublisherPrefersTheListenerAddress(t *testing.T) {
	containers := []containerInfo{
		{Name: "a", Ports: []publishedPort{{HostIP: "0.0.0.0", HostPort: 80, ContainerPort: 80, Proto: "tcp"}}},
		{Name: "b", Ports: []publishedPort{{HostIP: "127.0.0.2", HostPort: 80, ContainerPort: 8080, Proto: "tcp"}}},
		{Name: "u", Ports: []publishedPort{{HostIP: "127.0.0.3", HostPort: 80, ContainerPort: 53, Proto: "udp"}}},
	}
	if c, _, _ := publisher(containers, 80, "127.0.0.2"); c.Name != "b" {
		t.Errorf("publisher = %q, want b", c.Name)
	}
	if c, _, _ := publisher(containers, 80, "127.0.0.3"); c.Name != "a" {
		t.Errorf("a UDP port must not match a TCP listener, got %q", c.Name)
	}
	if _, _, ok := publisher(containers, 81, "0.0.0.0"); ok {
		t.Error("an unpublished port matched")
	}
}

// fakeEngine builds a containerLookup whose socket, CLI and clock are fakes.
type fakeEngine struct {
	sockets []string
	get     func(ctx context.Context, socket string) ([]byte, error)
	run     func(ctx context.Context, name string, args ...string) ([]byte, error)
	path    map[string]bool
	gets    atomic.Int32
	runs    atomic.Int32
	now     time.Time
}

func (f *fakeEngine) lookup() *containerLookup {
	return &containerLookup{
		sockets: func() []string { return f.sockets },
		get: func(ctx context.Context, socket string) ([]byte, error) {
			f.gets.Add(1)
			if f.get == nil {
				return nil, errors.New("no socket")
			}
			return f.get(ctx, socket)
		},
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			f.runs.Add(1)
			if f.run == nil {
				return nil, errors.New("no cli")
			}
			return f.run(ctx, name, args...)
		},
		lookPath: func(name string) (string, error) {
			if f.path[name] {
				return "/usr/bin/" + name, nil
			}
			return "", fs.ErrNotExist
		},
		timeout: time.Second,
		ttl:     5 * time.Second,
		now:     func() time.Time { return f.now },
	}
}

func TestContainerLookupUsesTheSocketFirst(t *testing.T) {
	api := readFixture(t, "engine_api.json")
	f := &fakeEngine{
		sockets: []string{"/run/user/1000/podman/podman.sock"},
		get:     func(context.Context, string) ([]byte, error) { return api, nil },
		path:    map[string]bool{"docker": true},
	}
	got := f.lookup().list(context.Background(), "port:15432")
	if len(got) != 3 || got[0].Engine != "podman" {
		t.Fatalf("got %+v", got)
	}
	if f.runs.Load() != 0 {
		t.Error("the CLI ran although the socket answered")
	}
}

func TestContainerLookupFallsBackToTheCLIOnPermissionDenied(t *testing.T) {
	ps := readFixture(t, "docker_ps.jsonl")
	var ran []string
	f := &fakeEngine{
		sockets: []string{"/var/run/docker.sock"},
		get: func(context.Context, string) ([]byte, error) {
			return nil, &net.OpError{Op: "dial", Net: "unix", Err: os.ErrPermission}
		},
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return ps, nil
		},
		path: map[string]bool{"docker": true, "podman": true},
	}
	got := f.lookup().list(context.Background(), "port:15432")
	if len(got) != 2 || got[0].Name != "shop-db-1" || got[0].Engine != "docker" {
		t.Fatalf("got %+v", got)
	}
	if want := []string{"docker ps --no-trunc --format {{json .}}"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
}

func TestContainerLookupTriesPodmanWithoutDocker(t *testing.T) {
	podman := readFixture(t, "podman_ps.json")
	f := &fakeEngine{
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "podman" {
				t.Errorf("ran %s, which is not installed", name)
			}
			return podman, nil
		},
		path: map[string]bool{"podman": true},
	}
	got := f.lookup().list(context.Background(), "port:16379")
	if len(got) != 1 || got[0].Engine != "podman" || got[0].Name != "lab_cache_1" {
		t.Fatalf("got %+v", got)
	}
}

func TestContainerLookupWithoutAnyEngine(t *testing.T) {
	f := &fakeEngine{}
	if got := f.lookup().list(context.Background(), "port:1"); got != nil {
		t.Errorf("got %+v, want nothing", got)
	}
	if f.runs.Load() != 0 || f.gets.Load() != 0 {
		t.Errorf("asked an engine that is not there: %d gets, %d runs", f.gets.Load(), f.runs.Load())
	}
}

func TestContainerLookupDeniedEverywhere(t *testing.T) {
	f := &fakeEngine{
		sockets: []string{"/var/run/docker.sock"},
		get:     func(context.Context, string) ([]byte, error) { return nil, os.ErrPermission },
		run: func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("permission denied while trying to connect to the Docker daemon socket")
		},
		path: map[string]bool{"docker": true},
	}
	if got := f.lookup().list(context.Background(), "port:1"); len(got) != 0 {
		t.Errorf("got %+v, want nothing", got)
	}
}

func TestContainerLookupTimesOut(t *testing.T) {
	block := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	f := &fakeEngine{
		sockets: []string{"/var/run/docker.sock"},
		get:     func(ctx context.Context, _ string) ([]byte, error) { return nil, block(ctx) },
		run:     func(ctx context.Context, _ string, _ ...string) ([]byte, error) { return nil, block(ctx) },
		path:    map[string]bool{"docker": true, "podman": true},
	}
	lookup := f.lookup()
	lookup.timeout = 50 * time.Millisecond
	started := time.Now()
	got := lookup.list(context.Background(), "port:1")
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Errorf("the lookup took %v; the timeout is 50ms", elapsed)
	}
	if len(got) != 0 {
		t.Errorf("got %+v, want nothing", got)
	}
	if f.runs.Load() != 0 {
		t.Error("the CLI ran after the deadline passed")
	}
}

func TestContainerLookupCachesPerListenerSet(t *testing.T) {
	api := readFixture(t, "engine_api.json")
	f := &fakeEngine{
		sockets: []string{"/var/run/docker.sock"},
		get:     func(context.Context, string) ([]byte, error) { return api, nil },
		now:     time.Unix(1000, 0),
	}
	lookup := f.lookup()
	ctx := context.Background()
	lookup.list(ctx, "port:15432")
	lookup.list(ctx, "port:15432")
	if n := f.gets.Load(); n != 1 {
		t.Fatalf("the same set within the TTL asked the engine %d times", n)
	}
	lookup.list(ctx, "port:15432,port:6379")
	if n := f.gets.Load(); n != 2 {
		t.Fatalf("a new set must ask again, %d asks", n)
	}
	f.now = f.now.Add(6 * time.Second)
	lookup.list(ctx, "port:15432,port:6379")
	if n := f.gets.Load(); n != 3 {
		t.Fatalf("an expired answer must be refreshed, %d asks", n)
	}

	// A failed lookup is cached too, so a missing engine is not asked on every scan.
	f.get = func(context.Context, string) ([]byte, error) { return nil, os.ErrPermission }
	lookup.list(ctx, "port:1")
	lookup.list(ctx, "port:1")
	if n := f.gets.Load(); n != 4 {
		t.Fatalf("a failed lookup was not cached, %d asks", n)
	}
}

func TestContainerLookupDoesNotCacheACanceledScan(t *testing.T) {
	api := readFixture(t, "engine_api.json")
	f := &fakeEngine{
		sockets: []string{"/var/run/docker.sock"},
		get: func(ctx context.Context, _ string) ([]byte, error) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return api, nil
		},
	}
	lookup := f.lookup()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	lookup.list(canceled, "port:15432")
	if got := lookup.list(context.Background(), "port:15432"); len(got) != 3 {
		t.Fatalf("the canceled scan's empty answer was reused: %+v", got)
	}
}

// TestGetContainersJSONOverAUnixSocket serves the Engine API fixture on a
// real unix socket, as dockerd does, with no docker involved.
func TestGetContainersJSONOverAUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the engine socket is a named pipe on Windows")
	}
	dir, err := os.MkdirTemp("", "apsock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "docker.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("unix socket: %v", err)
	}
	api := readFixture(t, "engine_api.json")
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(api)
	})}
	go func() { _ = server.Serve(ln) }()
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := getContainersJSON(ctx, socket)
	if err != nil {
		t.Fatalf("getContainersJSON: %v", err)
	}
	got, err := parseContainers(data, engineOfSocket(socket))
	if err != nil || len(got) != 3 || got[0].Name != "shop-db-1" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := getContainersJSON(ctx, filepath.Join(dir, "missing.sock")); err == nil {
		t.Error("a missing socket did not fail")
	}
}
