package ports

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/portsproto"
)

func TestHealthReachesThePanelStateAndBumpsTheVersion(t *testing.T) {
	store := newStoreForHandler(t)
	h := NewHandler(store)
	do(t, h, http.MethodPost, "/v1/ports/forwards/open", "", map[string]any{"remote_port": 3025})
	before := store.Version()
	since := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	down := portsproto.ForwardHealth{State: portsproto.HealthDown, Since: since, LastError: "connection closed by the server"}
	if !store.SetHealth(3025, 3025, down) {
		t.Fatal("SetHealth ignored an open forward")
	}
	if store.Version() == before {
		t.Fatal("a health change did not bump the version the event stream follows")
	}
	// The same verdict again is not a change.
	v := store.Version()
	store.SetHealth(3025, 3025, down)
	if store.Version() != v {
		t.Fatal("an unchanged verdict bumped the version")
	}
	rec := do(t, h, http.MethodGet, "/v1/ports/state", "", nil)
	var state struct {
		Forwards []portsproto.ForwardInfo `json:"forwards"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Forwards) != 1 || state.Forwards[0].Health == nil || *state.Forwards[0].Health != down {
		t.Fatalf("state = %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"health":{"state":"down","since":"2026-11-27T10:00:00Z","last_error":"connection closed by the server"}`) {
		t.Fatalf("health JSON = %s", rec.Body.String())
	}
}

func TestHealthOfAMovedOrClosedForwardIsIgnored(t *testing.T) {
	h := newHarness(t, nil)
	openUser(t, h, 3025)
	if h.store.SetHealth(3025, 4000, portsproto.ForwardHealth{State: portsproto.HealthUp}) {
		t.Fatal("health for another local port was applied")
	}
	if h.store.SetHealth(9999, 9999, portsproto.ForwardHealth{State: portsproto.HealthUp}) {
		t.Fatal("health for an unknown forward was applied")
	}
	h.store.SetHealth(3025, 3025, portsproto.ForwardHealth{State: portsproto.HealthDown})
	local := 3026
	if _, err := h.store.EditForward(context.Background(), 3025, ForwardEdit{LocalPort: local}); err != nil {
		t.Fatal(err)
	}
	if f := h.store.Forwards("")[0]; f.Health != nil {
		t.Fatalf("health survived a new local port: %+v", f.Health)
	}
}

func TestMuteIsSavedAndShown(t *testing.T) {
	var saved []Record
	h := newHarness(t, func(o *Options) { o.Save = func(r []Record) error { saved = r; return nil } })
	handler := NewHandler(h.store)
	openUser(t, h, 3025)
	rec := do(t, handler, http.MethodPost, "/v1/ports/forwards/3025/mute", "", map[string]any{"muted": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"muted":true`) {
		t.Fatalf("mute: %d %s", rec.Code, rec.Body.String())
	}
	if len(saved) != 1 || !saved[0].Muted {
		t.Fatalf("saved = %+v", saved)
	}
	// A restart keeps it.
	restored := newHarness(t, nil)
	restored.store.Restore(saved)
	if f := restored.store.Forwards("")[0]; !f.Muted {
		t.Fatalf("restored = %+v", f)
	}
	rec = do(t, handler, http.MethodPost, "/v1/ports/forwards/3025/mute", "", map[string]any{"muted": false})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"muted"`) {
		t.Fatalf("unmute: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, handler, http.MethodPost, "/v1/ports/forwards/9999/mute", "", map[string]any{"muted": true}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown forward: %d", rec.Code)
	}
}

func TestTheEventStreamAnnouncesAHealthChange(t *testing.T) {
	store := newStoreForHandler(t)
	if _, err := store.OpenByUser(context.Background(), 3025, 0); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(NewHandler(store))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/v1/ports/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	read := func() string {
		buf := make([]byte, 256)
		n, err := resp.Body.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		return string(buf[:n])
	}
	first := read()
	store.SetHealth(3025, 3025, portsproto.ForwardHealth{State: portsproto.HealthDown})
	want := "\"version\":" + jsonNumber(store.Version())
	for next := read(); !strings.Contains(next, want); next = read() {
		if !strings.HasPrefix(next, ":") {
			t.Fatalf("event = %q, want %s (first %q)", next, want, first)
		}
	}
}

func jsonNumber(v uint64) string {
	payload, _ := json.Marshal(v)
	return string(payload)
}
