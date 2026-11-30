package ports

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/portsproto"
)

// openLabeled opens remote for the user and gives it label.
func openLabeled(t *testing.T, h *harness, remote int, label string) {
	t.Helper()
	openUser(t, h, remote)
	if label == "" {
		return
	}
	if _, err := h.store.EditForward(context.Background(), remote, ForwardEdit{Label: &label}); err != nil {
		t.Fatal(err)
	}
}

func namesOf(store *Store) map[int]string {
	out := map[int]string{}
	for _, f := range store.Forwards("") {
		out[f.RemotePort] = f.Name
	}
	return out
}

func TestForwardsGetNamesFromTheirLabels(t *testing.T) {
	h := newHarness(t, nil)
	openLabeled(t, h, 3000, "Vortx Site")
	h.advance(time.Second)
	openLabeled(t, h, 3001, "vortx site")
	h.advance(time.Second)
	openLabeled(t, h, 5432, "")
	names := namesOf(h.store)
	if names[3000] != "vortx-site" || names[3001] != "vortx-site-2" || names[5432] != "p5432" {
		t.Fatalf("names = %v", names)
	}
}

func TestApprovedForwardsReportTheirNameAndNamedURL(t *testing.T) {
	h := newHarness(t, func(o *Options) {
		o.NamedURL = func(name, path string) string { return "http://" + name + ".m2.localhost:47080" + path }
	})
	sess := h.register("claude-code", "/w")
	req := portsproto.ForwardRequest{V: 1, Reason: "site", Ports: []portsproto.PortRequest{{RemotePort: 3025, Label: "site", Path: "/app"}}}
	out := h.requestAsync(sess, req)
	pending := h.firstPending()
	if _, err := h.store.Approve(context.Background(), pending.ID, Approval{Duration: DurationSession, Ports: []PortDecision{{RemotePort: 3025}}}); err != nil {
		t.Fatal(err)
	}
	result := (<-out).Results[0]
	if result.Name != "site" || result.NamedURL != "http://site.m2.localhost:47080/app" {
		t.Fatalf("result = %+v", result)
	}
	if result.URL != "http://localhost:3025/app" {
		t.Fatalf("raw url changed: %q", result.URL)
	}
	// A second session asking for the same port shares it and gets the same name.
	other := h.register("codex", "/w2")
	shared, err := h.store.Request(context.Background(), other, req)
	if err != nil {
		t.Fatal(err)
	}
	if shared.Results[0].NamedURL != result.NamedURL {
		t.Fatalf("shared result = %+v", shared.Results[0])
	}
	info := h.store.Forwards("")[0]
	if info.Name != "site" || info.NamedURL != "http://site.m2.localhost:47080/app" {
		t.Fatalf("forward info = %+v", info)
	}
}

func TestNamedURLIsEmptyWithoutTheHook(t *testing.T) {
	h := newHarness(t, nil)
	openLabeled(t, h, 3000, "site")
	info := h.store.Forwards("")[0]
	if info.Name != "site" || info.NamedURL != "" {
		t.Fatalf("info = %+v, want a name and no named URL", info)
	}
	h2 := newHarness(t, func(o *Options) { o.NamedURL = func(string, string) string { return "" } })
	openLabeled(t, h2, 3000, "site")
	if got := h2.store.Forwards("")[0].NamedURL; got != "" {
		t.Fatalf("disabled hook still gave %q", got)
	}
}

func TestNameHintGivesDisplayThenProcessNames(t *testing.T) {
	hints := map[int]NameHint{
		5173: {Process: "node"},
		8080: {Display: "billing-api", Process: "java"},
	}
	h := newHarness(t, func(o *Options) { o.NameHint = func(remote int) NameHint { return hints[remote] } })
	openLabeled(t, h, 5173, "")
	openLabeled(t, h, 8080, "")
	openLabeled(t, h, 9000, "")
	openLabeled(t, h, 9100, "Docs") // a label beats the hint
	hints[9100] = NameHint{Process: "python"}
	names := namesOf(h.store)
	if names[5173] != "node" || names[8080] != "billing-api" || names[9000] != "p9000" || names[9100] != "docs" {
		t.Fatalf("names = %v", names)
	}
}

func TestNamesStayWhenAnotherForwardCloses(t *testing.T) {
	h := newHarness(t, nil)
	for i, remote := range []int{3000, 3001, 3002} {
		h.advance(time.Duration(i) * time.Second)
		openLabeled(t, h, remote, "web")
	}
	if err := h.store.CloseByUser(3000); err != nil {
		t.Fatal(err)
	}
	names := namesOf(h.store)
	if names[3001] != "web-2" || names[3002] != "web-3" {
		t.Fatalf("names shifted after a close: %v", names)
	}
}

func TestNamesSurviveARestart(t *testing.T) {
	h := newHarness(t, nil)
	for i, remote := range []int{3000, 3001, 3002} {
		h.advance(time.Duration(i) * time.Second)
		openLabeled(t, h, remote, "web")
	}
	if err := h.store.CloseByUser(3000); err != nil {
		t.Fatal(err)
	}
	custom := "my-shop"
	if _, err := h.store.EditForward(context.Background(), 3002, ForwardEdit{Name: &custom}); err != nil {
		t.Fatal(err)
	}
	records := h.store.Snapshot()
	byPort := map[int]Record{}
	for _, r := range records {
		byPort[r.RemotePort] = r
	}
	if byPort[3001].AssignedName != "web-2" || byPort[3002].Name != "my-shop" {
		t.Fatalf("persisted records = %+v", records)
	}

	restarted := newHarness(t, nil)
	restarted.store.Restore(records)
	names := namesOf(restarted.store)
	if names[3001] != "web-2" || names[3002] != "my-shop" {
		t.Fatalf("names after a restart: %v", names)
	}
	// The restored forward that keeps its name is not taken by a new one.
	openLabeled(t, restarted, 3003, "web")
	if got := namesOf(restarted.store)[3003]; got != "web" {
		t.Fatalf("new forward = %q, want the free base name", got)
	}
}

func TestRestoredNameIsKeptWhileTheProcessIsUnknown(t *testing.T) {
	records := []Record{{RemotePort: 5173, LocalPort: 5173, Origin: OriginManual, AssignedName: "vite", CreatedAt: time.Now()}}
	h := newHarness(t, func(o *Options) { o.NameHint = func(int) NameHint { return NameHint{} } })
	h.store.Restore(records)
	if got := namesOf(h.store)[5173]; got != "vite" {
		t.Fatalf("restored name = %q, want vite", got)
	}
}

func TestEditingTheLabelRenamesTheAutomaticName(t *testing.T) {
	h := newHarness(t, nil)
	openLabeled(t, h, 3000, "web")
	label := "Shop Front"
	info, err := h.store.EditForward(context.Background(), 3000, ForwardEdit{Label: &label})
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "shop-front" {
		t.Fatalf("name after a label edit = %q", info.Name)
	}
}

func TestEditForwardSetsAndValidatesACustomName(t *testing.T) {
	h := newHarness(t, nil)
	openLabeled(t, h, 3000, "web")
	openLabeled(t, h, 4000, "api")
	name := "  My-App "
	info, err := h.store.EditForward(context.Background(), 3000, ForwardEdit{Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "my-app" || info.CustomName != "my-app" {
		t.Fatalf("custom name = %+v", info)
	}
	for _, bad := range []string{"my app", "-x", "x-", "café", "3000", strings.Repeat("a", 64), "a.b", "🚀"} {
		value := bad
		if _, err := h.store.EditForward(context.Background(), 4000, ForwardEdit{Name: &value}); err == nil {
			t.Errorf("name %q accepted", bad)
		} else {
			var invalid *InvalidError
			if !errors.As(err, &invalid) {
				t.Errorf("name %q: %v is not an InvalidError", bad, err)
			}
		}
	}
	// A name another forward of this profile uses is refused.
	taken := "my-app"
	if _, err := h.store.EditForward(context.Background(), 4000, ForwardEdit{Name: &taken}); err == nil || !strings.Contains(err.Error(), ":3000") {
		t.Fatalf("taken name: %v", err)
	}
	if got := namesOf(h.store)[4000]; got != "api" {
		t.Fatalf("a refused name changed the forward: %q", got)
	}
	// An empty name goes back to the automatic one.
	empty := ""
	info, err = h.store.EditForward(context.Background(), 3000, ForwardEdit{Name: &empty})
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "web" || info.CustomName != "" {
		t.Fatalf("cleared name = %+v", info)
	}
}

func TestReopenKeepsTheCustomName(t *testing.T) {
	h := newHarness(t, nil)
	openLabeled(t, h, 3000, "web")
	name := "storefront"
	if _, err := h.store.EditForward(context.Background(), 3000, ForwardEdit{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.CloseByUser(3000); err != nil {
		t.Fatal(err)
	}
	closed := h.store.Closed()
	if len(closed) != 1 || closed[0].Name != "storefront" {
		t.Fatalf("closed history = %+v", closed)
	}
	info, err := h.store.ReopenClosed(context.Background(), ReopenRequest{RemotePort: 3000, Label: "web", Name: closed[0].Name, ClosedAt: closed[0].ClosedAt})
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "storefront" {
		t.Fatalf("reopened name = %q", info.Name)
	}
	bad := ReopenRequest{RemotePort: 3001, Name: "Not Valid!"}
	if _, err := h.store.ReopenClosed(context.Background(), bad); err == nil {
		t.Fatal("reopen with an invalid name accepted")
	}
}

func TestEditRouteSetsTheName(t *testing.T) {
	store := newStoreForHandler(t)
	h := NewHandler(store)
	if rec := do(t, h, http.MethodPost, "/v1/ports/forwards/open", "", map[string]any{"remote_port": 5432}); rec.Code != http.StatusOK {
		t.Fatalf("open: %d %s", rec.Code, rec.Body.String())
	}
	rec := do(t, h, http.MethodPost, "/v1/ports/forwards/5432/edit", "", map[string]any{"name": "db"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"db"`) || !strings.Contains(rec.Body.String(), `"custom_name":"db"`) {
		t.Fatalf("edit name: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, http.MethodPost, "/v1/ports/forwards/5432/edit", "", map[string]any{"name": "Bad Name"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid name: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, http.MethodPost, "/v1/ports/closed/reopen", "", map[string]any{"remote_port": 6000, "name": strings.Repeat("n", 70)})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("reopen with a long name: %d", rec.Code)
	}
}
