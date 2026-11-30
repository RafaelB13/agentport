package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/portsproto"
	"github.com/rafaelb13/agentport/internal/testenv"
)

func TestParsePresetArgs(t *testing.T) {
	opts, err := parsePresetArgs([]string{"save", "shop", "3002", "--profile", "m2", "5432:15432", "--duration", "pin", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	want := presetOptions{Action: "save", Name: "shop", Profile: "m2", Duration: "pin", JSON: true,
		Specs: []forwardSpec{{Remote: 3002}, {Remote: 5432, Local: 15432}}}
	if !reflect.DeepEqual(opts, want) {
		t.Fatalf("opts = %+v, want %+v", opts, want)
	}
	opts, err = parsePresetArgs([]string{"save", "--from-group", "shop", "my shop"})
	if err != nil || opts.Name != "my shop" || !opts.HasGroup || opts.FromGroup != "shop" {
		t.Fatalf("from group = %+v, %v", opts, err)
	}
	for _, args := range [][]string{{"list"}, {"open", "shop"}, {"close", "shop", "--json"}, {"delete", "shop", "--profile", "m2"}} {
		if _, err := parsePresetArgs(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestParsePresetArgsRejectsBadValues(t *testing.T) {
	cases := map[string][]string{
		"nothing":              {},
		"unknown action":       {"run", "shop"},
		"list with a name":     {"list", "shop"},
		"open without a name":  {"open"},
		"open two names":       {"open", "a", "b"},
		"save without ports":   {"save", "shop"},
		"save ports and group": {"save", "shop", "3000", "--from-group", "g"},
		"bad port":             {"save", "shop", "70000"},
		"same port twice":      {"save", "shop", "3000", "3000:3001"},
		"bad name":             {"open", "../etc"},
		"bad duration":         {"save", "shop", "3000", "--duration", "week"},
		"duration on open":     {"open", "shop", "--duration", "pin"},
		"group on open":        {"open", "shop", "--from-group", "g"},
		"unknown flag":         {"list", "--nope"},
	}
	for name, args := range cases {
		if _, err := parsePresetArgs(args); err == nil {
			t.Errorf("%s: %v was accepted", name, args)
		}
	}
}

// presetCompanion is a fake Companion that answers the preset endpoints with
// canned bodies and records what the CLI sends.
type presetCompanion struct {
	t       *testing.T
	answers map[string]any // "METHOD path" -> JSON body
	status  map[string]int

	mu       sync.Mutex
	requests []recordedRequest
}

func (f *presetCompanion) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer control-token" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.URL.Path == "/v1/healthz" {
		w.WriteHeader(http.StatusOK)
		return
	}
	key := r.Method + " " + r.URL.EscapedPath()
	var body map[string]any
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			f.t.Errorf("%s: body %q is not JSON", key, raw)
		}
	}
	f.mu.Lock()
	f.requests = append(f.requests, recordedRequest{Path: key, Body: body})
	f.mu.Unlock()
	answer, ok := f.answers[key]
	if !ok {
		http.NotFound(w, r)
		return
	}
	status := http.StatusOK
	if s, ok := f.status[key]; ok {
		status = s
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(answer)
}

func startPresetCompanion(t *testing.T, f *presetCompanion) {
	t.Helper()
	testenv.IsolateCacheDirs(t)
	f.t = t
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	state := companion.RuntimeState{Profile: "m2", Address: strings.TrimPrefix(server.URL, "http://"), ControlToken: "control-token", ViewToken: "view-token", PID: 1}
	if err := companion.SaveRuntime(state); err != nil {
		t.Fatal(err)
	}
}

func runPresetForTest(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err = presetCommand(args, &out, &errOut)
	return out.String(), errOut.String(), err
}

func TestPresetSaveSendsTheEntriesAndReplaces(t *testing.T) {
	fake := &presetCompanion{answers: map[string]any{
		"POST /v1/ports/presets": map[string]any{"name": "shop", "entries": []map[string]any{{"remote_port": 3002}, {"remote_port": 5432, "local_port": 15432}}, "state": "closed"},
	}}
	startPresetCompanion(t, fake)
	stdout, _, err := runPresetForTest(t, "save", "shop", "3002", "5432:15432", "--duration", "pin", "--profile", "m2")
	if err != nil {
		t.Fatal(err)
	}
	want := []recordedRequest{{Path: "POST /v1/ports/presets", Body: map[string]any{
		"name": "shop", "replace": true, "duration": "pin",
		"entries": []any{map[string]any{"remote_port": 3002.0}, map[string]any{"remote_port": 5432.0, "local_port": 15432.0}},
	}}}
	if !reflect.DeepEqual(fake.requests, want) {
		t.Fatalf("requests = %+v", fake.requests)
	}
	if stdout != "Saved preset \"shop\": 3002 5432:15432\n" {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestPresetSaveFromAGroup(t *testing.T) {
	fake := &presetCompanion{answers: map[string]any{
		"POST /v1/ports/presets": map[string]any{"name": "shop", "entries": []map[string]any{{"remote_port": 3002}}},
	}}
	startPresetCompanion(t, fake)
	if _, _, err := runPresetForTest(t, "save", "shop", "--from-group", "checkout", "--profile", "m2"); err != nil {
		t.Fatal(err)
	}
	if got := fake.requests[0].Body; got["from_group"] != "checkout" || got["entries"] != nil {
		t.Fatalf("body = %+v", got)
	}
}

func TestPresetOpenReportsSkippedAndRemappedPorts(t *testing.T) {
	fake := &presetCompanion{answers: map[string]any{
		"POST /v1/ports/presets/my%20shop/open": map[string]any{"preset": "my shop", "results": []map[string]any{
			{"remote_port": 3002, "requested_local_port": 3002, "local_port": 3002, "url": "http://localhost:3002", "named_url": "http://web.m2.localhost:3002", "state": "opened"},
			{"remote_port": 5432, "requested_local_port": 5432, "local_port": 5433, "url": "http://localhost:5433", "state": "opened", "message": "local port 5432 is busy"},
			{"remote_port": 6379, "requested_local_port": 6379, "local_port": 6379, "url": "http://localhost:6379", "state": "already_open"},
			{"remote_port": 22, "requested_local_port": 22, "state": "error", "message": "port is blocked for forwarding"},
		}},
	}}
	startPresetCompanion(t, fake)
	stdout, stderr, err := runPresetForTest(t, "open", "my shop", "--profile", "m2")
	if err == nil || !strings.Contains(err.Error(), "1 of 4 ports") {
		t.Fatalf("a failed port must fail the command, got %v", err)
	}
	wantOut := "Opened port 3002: http://localhost:3002\n  http://web.m2.localhost:3002\n" +
		"Opened port 5432: http://localhost:5433 (local port 5432 is busy; using 5433)\n" +
		"Port 6379 was already forwarded: http://localhost:6379\n"
	if stdout != wantOut {
		t.Fatalf("stdout = %q", stdout)
	}
	if stderr != "Port 22 could not be opened: port is blocked for forwarding\n" {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestPresetOpenJSONKeepsStderrClean(t *testing.T) {
	fake := &presetCompanion{answers: map[string]any{
		"POST /v1/ports/presets/shop/open": map[string]any{"preset": "shop", "results": []map[string]any{
			{"remote_port": 3002, "requested_local_port": 3002, "local_port": 3003, "url": "http://localhost:3003", "state": "opened"},
		}},
	}}
	startPresetCompanion(t, fake)
	stdout, stderr, err := runPresetForTest(t, "open", "shop", "--json", "--profile", "m2")
	if err != nil || stderr != "" {
		t.Fatalf("err = %v, stderr = %q", err, stderr)
	}
	var out struct {
		Preset  string `json:"preset"`
		Results []struct {
			LocalPort          int `json:"local_port"`
			RequestedLocalPort int `json:"requested_local_port"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || out.Preset != "shop" || out.Results[0].LocalPort != 3003 || out.Results[0].RequestedLocalPort != 3002 {
		t.Fatalf("stdout = %s (%v)", stdout, err)
	}
}

func TestPresetCloseListAndDelete(t *testing.T) {
	fake := &presetCompanion{answers: map[string]any{
		"POST /v1/ports/presets/shop/close": map[string]any{"preset": "shop", "closed": []int{3002, 5432}},
		"POST /v1/ports/presets/api/close":  map[string]any{"preset": "api", "closed": []int{}},
		"DELETE /v1/ports/presets/shop":     map[string]any{"deleted": true},
		"GET /v1/ports/presets": map[string]any{"presets": []map[string]any{
			{"name": "shop", "entries": []map[string]any{{"remote_port": 3002}, {"remote_port": 5432, "local_port": 15432}}, "duration": "pin", "open_ports": []int{3002}, "state": "partial"},
		}},
	}}
	startPresetCompanion(t, fake)
	if stdout, _, err := runPresetForTest(t, "close", "shop", "--profile", "m2"); err != nil || stdout != "Closed port 3002.\nClosed port 5432.\n" {
		t.Fatalf("close = %q, %v", stdout, err)
	}
	if stdout, _, err := runPresetForTest(t, "close", "api", "--profile", "m2"); err != nil || stdout != "No port of preset \"api\" was open.\n" {
		t.Fatalf("close nothing = %q, %v", stdout, err)
	}
	stdout, _, err := runPresetForTest(t, "list", "--profile", "m2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "NAME") || !strings.Contains(stdout, "shop  partial  1/2   pin       3002 5432:15432") {
		t.Fatalf("list = %q", stdout)
	}
	if stdout, _, err := runPresetForTest(t, "delete", "shop", "--profile", "m2"); err != nil || stdout != "Deleted preset \"shop\".\n" {
		t.Fatalf("delete = %q, %v", stdout, err)
	}
	if last := fake.requests[len(fake.requests)-1]; last.Path != "DELETE /v1/ports/presets/shop" {
		t.Fatalf("delete request = %+v", last)
	}
}

func TestPresetShowsTheCompanionError(t *testing.T) {
	fake := &presetCompanion{
		answers: map[string]any{"POST /v1/ports/presets/nope/open": portsproto.ErrorBody{Code: portsproto.CodeNotFound, Message: "preset not found"}},
		status:  map[string]int{"POST /v1/ports/presets/nope/open": http.StatusNotFound},
	}
	startPresetCompanion(t, fake)
	if _, _, err := runPresetForTest(t, "open", "nope", "--profile", "m2"); err == nil || err.Error() != "preset not found" {
		t.Fatalf("err = %v", err)
	}
}

func TestCLIPresetIsACommand(t *testing.T) {
	help := runCLI(t, "help", "preset")
	if help.exitCode != 0 || !strings.Contains(help.stdout, "agentport preset save <name>") {
		t.Fatalf("help preset = %+v", help)
	}
	bad := runCLI(t, "preset", "save", "shop", "70000", "--profile", "m2")
	if bad.exitCode == 0 || !strings.Contains(bad.stderr, "70000") {
		t.Fatalf("preset save 70000 = %+v", bad)
	}
}
