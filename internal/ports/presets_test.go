package ports

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newPresetStoreAt(t *testing.T, path string) *PresetStore {
	t.Helper()
	clock := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	s, err := NewPresetStore(path, func() time.Time { clock = clock.Add(time.Minute); return clock })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func shop() Preset {
	return Preset{Name: "shop", Entries: []PresetEntry{
		{RemotePort: 3002, Label: "web", Path: "/app"},
		{RemotePort: 5432, LocalPort: 15432},
		{RemotePort: 6379},
	}}
}

func TestPresetStoreCRUDPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ports", "m2.presets.json")
	s := newPresetStoreAt(t, path)
	if got := s.List(); len(got) != 0 {
		t.Fatalf("a new store lists %v", got)
	}
	created, err := s.Create(shop(), false)
	if err != nil {
		t.Fatal(err)
	}
	if created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("timestamps = %v / %v", created.CreatedAt, created.UpdatedAt)
	}
	if _, err := s.Create(Preset{Name: "SHOP", Entries: []PresetEntry{{RemotePort: 1}}}, false); !errors.Is(err, ErrPresetExists) {
		t.Fatalf("a duplicate name (any case) must fail, got %v", err)
	}
	if _, err := s.Create(Preset{Name: "api", Entries: []PresetEntry{{RemotePort: 8080}}, Duration: DurationPin}, false); err != nil {
		t.Fatal(err)
	}

	renamed := shop()
	renamed.Name = "store"
	renamed.Entries = renamed.Entries[:2]
	updated, err := s.Update("Shop", renamed)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) || !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Fatalf("update must keep created_at and move updated_at: %+v", updated)
	}
	if _, err := s.Update("store", Preset{Name: "api", Entries: []PresetEntry{{RemotePort: 1}}}); !errors.Is(err, ErrPresetExists) {
		t.Fatalf("renaming onto another preset must fail, got %v", err)
	}
	if _, err := s.Update("nope", shop()); !errors.Is(err, ErrPresetNotFound) {
		t.Fatalf("updating a missing preset = %v", err)
	}

	// Replace keeps the creation time of the preset it replaces.
	replaced, err := s.Create(Preset{Name: "store", Entries: []PresetEntry{{RemotePort: 9000}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !replaced.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("replace changed created_at: %v", replaced.CreatedAt)
	}

	reloaded := newPresetStoreAt(t, path)
	names := []string{}
	for _, p := range reloaded.List() {
		names = append(names, p.Name)
	}
	if !reflect.DeepEqual(names, []string{"api", "store"}) {
		t.Fatalf("reloaded names = %v", names)
	}
	if p, _ := reloaded.Get("STORE"); !reflect.DeepEqual(p.Entries, []PresetEntry{{RemotePort: 9000}}) {
		t.Fatalf("reloaded store = %+v", p)
	}
	if err := reloaded.Delete("api"); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Delete("api"); !errors.Is(err, ErrPresetNotFound) {
		t.Fatalf("deleting twice = %v", err)
	}
	if got := newPresetStoreAt(t, path).List(); len(got) != 1 || got[0].Name != "store" {
		t.Fatalf("after delete = %+v", got)
	}
}

func TestPresetStoreWritesAPrivateFileAtomically(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ports")
	path := filepath.Join(dir, "m2.presets.json")
	s := newPresetStoreAt(t, path)
	if _, err := s.Create(shop(), false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
	var stored []Preset
	payload, _ := os.ReadFile(path)
	if err := json.Unmarshal(payload, &stored); err != nil || len(stored) != 1 {
		t.Fatalf("file = %s (%v)", payload, err)
	}

	// A write that cannot happen leaves the store and the file as they were.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if _, err := s.Create(Preset{Name: "api", Entries: []PresetEntry{{RemotePort: 8080}}}, false); err == nil {
			t.Fatal("a failed write must fail Create")
		}
		if got := s.List(); len(got) != 1 {
			t.Fatalf("a failed write changed the list: %+v", got)
		}
		after, _ := os.ReadFile(path)
		if string(after) != string(payload) {
			t.Fatal("a failed write changed the file")
		}
	}
}

func TestPresetValidation(t *testing.T) {
	many := make([]PresetEntry, MaxPresetEntries+1)
	for i := range many {
		many[i] = PresetEntry{RemotePort: 1000 + i}
	}
	cases := map[string]Preset{
		"empty name":       {Name: "", Entries: []PresetEntry{{RemotePort: 1}}},
		"long name":        {Name: strings.Repeat("a", MaxPresetNameLength+1), Entries: []PresetEntry{{RemotePort: 1}}},
		"slash":            {Name: "a/b", Entries: []PresetEntry{{RemotePort: 1}}},
		"leading dash":     {Name: "-shop", Entries: []PresetEntry{{RemotePort: 1}}},
		"control":          {Name: "sh\nop", Entries: []PresetEntry{{RemotePort: 1}}},
		"no ports":         {Name: "shop"},
		"too many":         {Name: "shop", Entries: many},
		"port zero":        {Name: "shop", Entries: []PresetEntry{{RemotePort: 0}}},
		"port too big":     {Name: "shop", Entries: []PresetEntry{{RemotePort: 65536}}},
		"bad local":        {Name: "shop", Entries: []PresetEntry{{RemotePort: 1, LocalPort: 70000}}},
		"duplicate":        {Name: "shop", Entries: []PresetEntry{{RemotePort: 1}, {RemotePort: 1, LocalPort: 2}}},
		"long label":       {Name: "shop", Entries: []PresetEntry{{RemotePort: 1, Label: strings.Repeat("x", 65)}}},
		"relative path":    {Name: "shop", Entries: []PresetEntry{{RemotePort: 1, Path: "app"}}},
		"unknown duration": {Name: "shop", Entries: []PresetEntry{{RemotePort: 1}}, Duration: "forever"},
	}
	s := newPresetStoreAt(t, filepath.Join(t.TempDir(), "p.json"))
	for name, p := range cases {
		if _, err := s.Create(p, false); err == nil {
			t.Errorf("%s: accepted", name)
		} else if !errors.As(err, new(*InvalidError)) {
			t.Errorf("%s: error %v is not an InvalidError", name, err)
		}
	}
	for _, name := range []string{"shop", "Shop 2", "dev.api", "a", "loja-ção_1", strings.Repeat("z", MaxPresetNameLength)} {
		if !ValidPresetName(name) {
			t.Errorf("%q must be a valid name", name)
		}
	}
	// Surrounding spaces are trimmed before validation.
	if p, err := s.Create(Preset{Name: "  shop  ", Entries: []PresetEntry{{RemotePort: 1}}}, false); err != nil || p.Name != "shop" {
		t.Fatalf("trimmed create = %+v, %v", p, err)
	}
}

func TestPresetStoresArePerProfile(t *testing.T) {
	dir := t.TempDir()
	a := newPresetStoreAt(t, filepath.Join(dir, "m2.presets.json"))
	b := newPresetStoreAt(t, filepath.Join(dir, "lab.presets.json"))
	if _, err := a.Create(shop(), false); err != nil {
		t.Fatal(err)
	}
	if got := b.List(); len(got) != 0 {
		t.Fatalf("another profile sees %+v", got)
	}
	if _, err := b.Create(shop(), false); err != nil {
		t.Fatalf("the same name in another profile must be allowed: %v", err)
	}
	if err := b.Delete("shop"); err != nil {
		t.Fatal(err)
	}
	if got := newPresetStoreAt(t, filepath.Join(dir, "m2.presets.json")).List(); len(got) != 1 {
		t.Fatalf("deleting in one profile touched the other: %+v", got)
	}
}

func TestPresetStoreSurvivesACorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m2.presets.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewPresetStore(path, nil)
	if err == nil || !strings.Contains(err.Error(), ".corrupt") {
		t.Fatalf("a corrupt file must be reported, got %v", err)
	}
	if s == nil || len(s.List()) != 0 {
		t.Fatal("a corrupt file must give a usable, empty store")
	}
	if kept, err := os.ReadFile(path + ".corrupt"); err != nil || string(kept) != "{not json" {
		t.Fatalf("the corrupt file must be kept aside: %q, %v", kept, err)
	}
	if _, err := s.Create(shop(), false); err != nil {
		t.Fatalf("the store must keep working: %v", err)
	}

	// Invalid entries in a valid file are dropped, the rest is kept.
	mixed := `[{"name":"ok","entries":[{"remote_port":80}]},{"name":"bad/name","entries":[{"remote_port":81}]},{"name":"none","entries":[]}]`
	if err := os.WriteFile(path, []byte(mixed), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err = NewPresetStore(path, nil)
	if err == nil || len(s.List()) != 1 || s.List()[0].Name != "ok" {
		t.Fatalf("mixed file = %+v, %v", s.List(), err)
	}
}

// --- open and close against the fake forwarder -------------------------------

func TestOpenPresetSkipsOpenPortsRemapsBusyOnesAndSetsTheGroup(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	if _, err := h.store.OpenByUser(ctx, 6379, 0); err != nil {
		t.Fatal(err)
	}
	h.busy[15432] = true
	p := shop()
	p.Duration = DurationPin

	out := h.store.OpenPreset(ctx, p)
	if out.Preset != "shop" || len(out.Results) != 3 {
		t.Fatalf("result = %+v", out)
	}
	web, db, cache := out.Results[0], out.Results[1], out.Results[2]
	if web.State != PresetOpened || web.LocalPort != 3002 || web.URL != "http://localhost:3002/app" || web.Group != "shop" || web.Message != "" {
		t.Fatalf("web = %+v", web)
	}
	if db.State != PresetOpened || db.RequestedLocalPort != 15432 || db.LocalPort == 15432 || !strings.Contains(db.Message, "local port 15432 is busy") {
		t.Fatalf("a busy local port must get another one and say so: %+v", db)
	}
	if cache.State != PresetAlreadyOpen || cache.Group != "" {
		t.Fatalf("an open port must be skipped and left alone: %+v", cache)
	}

	byPort := map[int]bool{}
	for _, f := range h.store.Forwards("") {
		byPort[f.RemotePort] = true
		switch f.RemotePort {
		case 3002, 5432:
			if f.Group != "shop" || f.Origin != OriginManual || !f.Pinned || !reflect.DeepEqual(f.Owners, []string{"user"}) {
				t.Errorf("forward %d = %+v", f.RemotePort, f)
			}
		case 6379:
			if f.Group != "" {
				t.Errorf("the skipped port got the group: %+v", f)
			}
		}
	}
	if len(byPort) != 3 || !h.fwd.isOpen(3002) || !h.fwd.isOpen(5432) {
		t.Fatalf("forwards = %v", byPort)
	}

	st := h.store.PresetStatuses([]Preset{p})[0]
	if st.State != PresetStatePartial || !reflect.DeepEqual(st.OpenPorts, []int{3002, 5432}) {
		t.Fatalf("status = %+v", st)
	}

	// Opening again changes nothing.
	again := h.store.OpenPreset(ctx, p)
	for _, r := range again.Results {
		if r.State != PresetAlreadyOpen {
			t.Fatalf("second open = %+v", again)
		}
	}
}

func TestOpenPresetReportsBlockedPortsAndTheLimit(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.MaxForwards = 1 })
	out := h.store.OpenPreset(context.Background(), Preset{Name: "x", Entries: []PresetEntry{{RemotePort: 22}, {RemotePort: 80}, {RemotePort: 81}}})
	states := []string{}
	for _, r := range out.Results {
		states = append(states, r.State)
	}
	if !reflect.DeepEqual(states, []string{PresetError, PresetOpened, PresetError}) {
		t.Fatalf("states = %v (%+v)", states, out.Results)
	}
	if out.Results[2].Message != ErrLimitReached.Error() {
		t.Fatalf("limit message = %q", out.Results[2].Message)
	}
}

func TestClosePresetOnlyTouchesItsGroup(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	h.store.OpenPreset(ctx, Preset{Name: "shop", Entries: []PresetEntry{{RemotePort: 3002}, {RemotePort: 5432}}})
	h.store.OpenPreset(ctx, Preset{Name: "other", Entries: []PresetEntry{{RemotePort: 8080}}})
	if _, err := h.store.OpenByUser(ctx, 9000, 0); err != nil {
		t.Fatal(err)
	}

	out, err := h.store.ClosePreset("SHOP")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Closed, []int{3002, 5432}) {
		t.Fatalf("closed = %v", out.Closed)
	}
	left := []int{}
	for _, f := range h.store.Forwards("") {
		left = append(left, f.RemotePort)
	}
	if !reflect.DeepEqual(left, []int{8080, 9000}) {
		t.Fatalf("left open = %v", left)
	}
	if h.fwd.isOpen(3002) || !h.fwd.isOpen(8080) {
		t.Fatal("the forwarder does not match")
	}
	if out, _ := h.store.ClosePreset("shop"); len(out.Closed) != 0 {
		t.Fatalf("closing again = %+v", out)
	}
}

func TestGroupEntriesSavesAnOpenGroup(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	h.busy[5432] = true
	h.store.OpenPreset(ctx, Preset{Name: "shop", Entries: []PresetEntry{{RemotePort: 6379}, {RemotePort: 3002, Label: "web", Path: "/app"}, {RemotePort: 5432}}})
	got := h.store.GroupEntries("shop")
	if len(got) != 3 || got[0] != (PresetEntry{RemotePort: 3002, Label: "web", Path: "/app"}) || got[1].RemotePort != 5432 || got[1].LocalPort == 0 || got[2] != (PresetEntry{RemotePort: 6379}) {
		t.Fatalf("entries = %+v", got)
	}
	if got := h.store.GroupEntries("none"); len(got) != 0 {
		t.Fatalf("unknown group = %+v", got)
	}
}

// --- HTTP ---------------------------------------------------------------------

func newPresetHandler(t *testing.T) (http.Handler, *harness) {
	t.Helper()
	h := newHarness(t, nil)
	presets := newPresetStoreAt(t, filepath.Join(t.TempDir(), "m2.presets.json"))
	return NewHandlerWithOptions(HandlerOptions{Store: h.store, Presets: presets}), h
}

func TestPresetAPIFlow(t *testing.T) {
	api, h := newPresetHandler(t)
	before := h.store.Version()
	rec := do(t, api, http.MethodPost, "/v1/ports/presets", "", map[string]any{
		"name": "shop", "entries": []map[string]any{{"remote_port": 3002}, {"remote_port": 5432, "local_port": 15432}}, "duration": "pin",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if h.store.Version() == before {
		t.Fatal("a preset change must refresh the panels")
	}
	if rec := do(t, api, http.MethodPost, "/v1/ports/presets", "", map[string]any{"name": "Shop", "entries": []map[string]any{{"remote_port": 1}}}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate = %d %s", rec.Code, rec.Body.String())
	}

	rec = do(t, api, http.MethodPost, "/v1/ports/presets/shop/open", "", map[string]any{})
	var opened PresetOpenResult
	if err := json.Unmarshal(rec.Body.Bytes(), &opened); err != nil || rec.Code != http.StatusOK || len(opened.Results) != 2 || opened.Results[1].LocalPort != 15432 {
		t.Fatalf("open = %d %s", rec.Code, rec.Body.String())
	}

	rec = do(t, api, http.MethodGet, "/v1/ports/presets", "", nil)
	var list struct {
		Presets []PresetStatus `json:"presets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Presets) != 1 || list.Presets[0].State != PresetStateOpen || list.Presets[0].Duration != DurationPin {
		t.Fatalf("list = %s", rec.Body.String())
	}

	// Saving the open group as a new preset.
	rec = do(t, api, http.MethodPost, "/v1/ports/presets", "", map[string]any{"name": "copy", "from_group": "shop"})
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"local_port":15432`) {
		t.Fatalf("from_group = %d %s", rec.Code, rec.Body.String())
	}

	rec = do(t, api, http.MethodPut, "/v1/ports/presets/copy", "", map[string]any{"name": "copy two", "entries": []map[string]any{{"remote_port": 8080}}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"copy two"`) {
		t.Fatalf("update = %d %s", rec.Code, rec.Body.String())
	}

	rec = do(t, api, http.MethodPost, "/v1/ports/presets/shop/close", "", map[string]any{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"closed":[3002,5432]`) {
		t.Fatalf("close = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, api, http.MethodDelete, "/v1/ports/presets/copy%20two", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, api, http.MethodPost, "/v1/ports/presets/copy%20two/open", "", map[string]any{}); rec.Code != http.StatusNotFound {
		t.Fatalf("open a deleted preset = %d", rec.Code)
	}
}

func TestPresetAPIRejectsBadInput(t *testing.T) {
	api, _ := newPresetHandler(t)
	bad := map[string]any{
		"no ports":      map[string]any{"name": "a", "entries": []any{}},
		"port zero":     map[string]any{"name": "a", "entries": []map[string]any{{"remote_port": 0}}},
		"port too big":  map[string]any{"name": "a", "entries": []map[string]any{{"remote_port": 65536}}},
		"bad name":      map[string]any{"name": "../etc", "entries": []map[string]any{{"remote_port": 80}}},
		"long name":     map[string]any{"name": strings.Repeat("a", 41), "entries": []map[string]any{{"remote_port": 80}}},
		"unknown field": map[string]any{"name": "a", "entries": []map[string]any{{"remote_port": 80}}, "owner": "x"},
		"both sources":  map[string]any{"name": "a", "entries": []map[string]any{{"remote_port": 80}}, "from_group": "g"},
		"empty group":   map[string]any{"name": "a", "from_group": "nothing open"},
		"bad duration":  map[string]any{"name": "a", "entries": []map[string]any{{"remote_port": 80}}, "duration": "week"},
		"string port":   map[string]any{"name": "a", "entries": []map[string]any{{"remote_port": "80"}}},
	}
	for name, body := range bad {
		rec := do(t, api, http.MethodPost, "/v1/ports/presets", "", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_REQUEST") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	many := []map[string]any{}
	for i := 0; i <= MaxPresetEntries; i++ {
		many = append(many, map[string]any{"remote_port": 1000 + i})
	}
	if rec := do(t, api, http.MethodPost, "/v1/ports/presets", "", map[string]any{"name": "big", "entries": many}); rec.Code != http.StatusBadRequest {
		t.Errorf("51 ports = %d", rec.Code)
	}
	if rec := do(t, api, http.MethodPost, "/v1/ports/presets/bad%2Fname/open", "", map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Errorf("bad name in the path = %d", rec.Code)
	}
	if rec := do(t, api, http.MethodPut, "/v1/ports/presets/missing", "", map[string]any{"entries": []map[string]any{{"remote_port": 80}}}); rec.Code != http.StatusNotFound {
		t.Errorf("update missing = %d", rec.Code)
	}
	if rec := do(t, api, http.MethodDelete, "/v1/ports/presets/missing", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("delete missing = %d", rec.Code)
	}
	plain := NewHandler(newStoreForHandler(t))
	if rec := do(t, plain, http.MethodGet, "/v1/ports/presets", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("without a preset store = %d", rec.Code)
	}
}
