package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/forward"
	"github.com/rafaelb13/agentport/internal/namedurl"
	"github.com/rafaelb13/agentport/internal/ports"
	"github.com/rafaelb13/agentport/internal/testenv"
)

// recordingForwarder is a forward.Forwarder that only remembers the forwards.
type recordingForwarder struct {
	mu     sync.Mutex
	active map[int]int
}

func (f *recordingForwarder) Add(_ context.Context, remote, local int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.active[remote] = local
	return nil
}

func (f *recordingForwarder) Remove(_ context.Context, remote, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.active[remote]; !ok {
		return forward.ErrNotFound
	}
	delete(f.active, remote)
	return nil
}

func (f *recordingForwarder) List() []forward.Forward { return nil }

func (f *recordingForwarder) Reapply(context.Context) error { return nil }

// TestForwardPrintsTheNamedAddressOfTheRealPortAPI runs `agentport forward`
// against the Companion's real port API and Store, with named addresses on:
// the command prints the *.localhost address and puts it in --json.
func TestForwardPrintsTheNamedAddressOfTheRealPortAPI(t *testing.T) {
	testenv.IsolateCacheDirs(t)
	store, err := ports.NewStore(ports.Options{
		Profile:   "m2",
		Forwarder: &recordingForwarder{active: map[int]int{}},
		Busy:      func(int) bool { return false },
		NamedURL: func(name, path string) string {
			return namedurl.URL(name, "m2", namedurl.DefaultFallbackPort, path)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	api := ports.NewHandler(store)
	const token = "control-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	state := companion.RuntimeState{Profile: "m2", Address: strings.TrimPrefix(server.URL, "http://"), ControlToken: token, ViewToken: "view-token", PID: 1}
	if err := companion.SaveRuntime(state); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := runForwardForTest(t, "5173", "--profile", "m2", "--label", "Web App", "--path", "/app")
	if err != nil {
		t.Fatalf("forward: %v (stderr %q)", err, stderr)
	}
	want := "Opened port 5173: http://localhost:5173/app\n  http://web-app.m2.localhost:47080/app\n"
	if stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}

	stdout, stderr, err = runForwardForTest(t, "8080", "--profile", "m2", "--json")
	if err != nil {
		t.Fatalf("forward --json: %v (stderr %q)", err, stderr)
	}
	var out struct {
		Forwards []struct {
			RemotePort int    `json:"remote_port"`
			Name       string `json:"name"`
			NamedURL   string `json:"named_url"`
		} `json:"forwards"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("--json output %q: %v", stdout, err)
	}
	if len(out.Forwards) != 1 || out.Forwards[0].Name != "p8080" || out.Forwards[0].NamedURL != "http://p8080.m2.localhost:47080" {
		t.Fatalf("--json = %s", stdout)
	}
}
