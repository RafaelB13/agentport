package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/portsproto"
	"github.com/rafaelb13/agentport/internal/testenv"
)

func TestParseForwardArgsReadsPortsAndFlags(t *testing.T) {
	opts, err := parseForwardArgs([]string{"5173", "8080:9000", "--profile", "m2", "--label", "web app", "--path", "/app", "--duration", "pin", "--open", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	want := forwardOptions{
		Profile: "m2", Label: "web app", Path: "/app", Duration: "pin", Open: true, JSON: true,
		Specs: []forwardSpec{{Remote: 5173}, {Remote: 8080, Local: 9000}},
	}
	if !reflect.DeepEqual(opts, want) {
		t.Fatalf("opts = %+v, want %+v", opts, want)
	}
}

func TestParseForwardArgsAcceptsFlagsBeforeAndAfterPorts(t *testing.T) {
	opts, err := parseForwardArgs([]string{"--profile", "m2", "3000", "--json", "5173:5174"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Profile != "m2" || !opts.JSON || !reflect.DeepEqual(opts.Specs, []forwardSpec{{Remote: 3000}, {Remote: 5173, Local: 5174}}) {
		t.Fatalf("opts = %+v", opts)
	}
}

func TestParseForwardArgsRejectsBadValues(t *testing.T) {
	cases := map[string][]string{
		"no port":              {"--profile", "m2"},
		"zero":                 {"0"},
		"too large":            {"65536"},
		"negative":             {"-1"},
		"not a number":         {"web"},
		"bad local":            {"5173:0"},
		"local too large":      {"5173:70000"},
		"empty local":          {"5173:"},
		"empty remote":         {":5173"},
		"three parts":          {"1:2:3"},
		"same port twice":      {"5173", "5173:3000"},
		"bad duration":         {"5173", "--duration", "forever"},
		"path without slash":   {"5173", "--path", "app"},
		"label too long":       {"5173", "--label", strings.Repeat("x", portsproto.MaxLabelLength+1)},
		"unknown flag":         {"5173", "--nope"},
		"flag missing a value": {"5173", "--profile"},
	}
	for name, args := range cases {
		if _, err := parseForwardArgs(args); err == nil {
			t.Errorf("%s: %v was accepted", name, args)
		}
	}
	if _, err := parseForwardArgs([]string{"70000"}); err == nil || !strings.Contains(err.Error(), "65535") {
		t.Fatalf("an out-of-range port must say the valid range, got %v", err)
	}
}

// fakeCompanion is a Companion's local port API, recording what the CLI sends.
type fakeCompanion struct {
	t     *testing.T
	token string
	// forwards answers /v1/ports/state; open maps a remote port to the forward
	// the open endpoint returns.
	forwards []portsproto.ForwardInfo
	open     map[int]map[string]any
	fail     map[int]string

	mu       sync.Mutex
	requests []recordedRequest
}

type recordedRequest struct {
	Path string
	Body map[string]any
}

func (f *fakeCompanion) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	write := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.URL.Path == "/v1/healthz":
		write(http.StatusOK, map[string]bool{"ok": true})
		return
	case r.URL.Path == "/v1/ports/state" && r.Method == http.MethodGet:
		write(http.StatusOK, map[string]any{"pending": []any{}, "forwards": f.forwards})
		return
	}
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(raw, &body); err != nil {
		f.t.Errorf("%s: body %q is not JSON", r.URL.Path, raw)
	}
	f.mu.Lock()
	f.requests = append(f.requests, recordedRequest{Path: r.Method + " " + r.URL.Path, Body: body})
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/v1/ports/forwards/open" && r.Method == http.MethodPost:
		remote := int(body["remote_port"].(float64))
		if msg, ok := f.fail[remote]; ok {
			write(http.StatusConflict, portsproto.ErrorBody{Code: portsproto.CodeConflict, Message: msg})
			return
		}
		write(http.StatusOK, f.open[remote])
	case strings.HasPrefix(r.URL.Path, "/v1/ports/forwards/") && strings.HasSuffix(r.URL.Path, "/edit") && r.Method == http.MethodPost:
		remote := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/ports/forwards/"), "/edit")
		for port, info := range f.open {
			if remote == strconv.Itoa(port) {
				edited := map[string]any{}
				for k, v := range info {
					edited[k] = v
				}
				for k, v := range body {
					edited[k] = v
				}
				write(http.StatusOK, edited)
				return
			}
		}
		write(http.StatusNotFound, portsproto.ErrorBody{Code: portsproto.CodeNotFound, Message: "not found"})
	default:
		http.NotFound(w, r)
	}
}

// startFakeCompanion serves f and records it as the running Companion of profile m2.
func startFakeCompanion(t *testing.T, f *fakeCompanion) {
	t.Helper()
	testenv.IsolateCacheDirs(t)
	f.t, f.token = t, "control-token"
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	state := companion.RuntimeState{Profile: "m2", Address: strings.TrimPrefix(server.URL, "http://"), ControlToken: f.token, ViewToken: "view-token", PID: 1}
	if err := companion.SaveRuntime(state); err != nil {
		t.Fatal(err)
	}
}

func forwardInfo(remote, local int, extra map[string]any) map[string]any {
	info := map[string]any{
		"remote_port": remote, "local_port": local, "url": portsproto.URL(local, ""),
		"origin": "manual", "state": "active", "owners": []string{"you"}, "mine": true,
	}
	for k, v := range extra {
		info[k] = v
	}
	return info
}

func runForwardForTest(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err = forwardCommand(args, &out, &errOut)
	return out.String(), errOut.String(), err
}

func TestForwardOpensManualForwardsThroughTheCompanion(t *testing.T) {
	fake := &fakeCompanion{open: map[int]map[string]any{
		5173: forwardInfo(5173, 5173, map[string]any{"named_url": "http://web.m2.localhost:5173"}),
		8080: forwardInfo(8080, 9000, nil),
	}}
	startFakeCompanion(t, fake)
	var opened []string
	openBrowser = func(url string) error { opened = append(opened, url); return nil }
	t.Cleanup(func() { openBrowser = companion.OpenURL })

	stdout, stderr, err := runForwardForTest(t, "5173", "8080:9000", "--profile", "m2", "--open")
	if err != nil {
		t.Fatalf("forward: %v (stderr %q)", err, stderr)
	}
	want := []recordedRequest{
		{Path: "POST /v1/ports/forwards/open", Body: map[string]any{"remote_port": 5173.0}},
		{Path: "POST /v1/ports/forwards/open", Body: map[string]any{"remote_port": 8080.0, "local_port": 9000.0}},
	}
	if !reflect.DeepEqual(fake.requests, want) {
		t.Fatalf("requests = %+v, want %+v", fake.requests, want)
	}
	wantOut := "Opened port 5173: http://localhost:5173\n  http://web.m2.localhost:5173\nOpened port 8080: http://localhost:9000\n"
	if stdout != wantOut {
		t.Fatalf("stdout = %q, want %q", stdout, wantOut)
	}
	if !reflect.DeepEqual(opened, []string{"http://localhost:5173", "http://localhost:9000"}) {
		t.Fatalf("opened in the browser: %v", opened)
	}
}

func TestForwardSetsLabelPathAndDurationWithTheEditEndpoint(t *testing.T) {
	fake := &fakeCompanion{open: map[int]map[string]any{5173: forwardInfo(5173, 5173, nil)}}
	startFakeCompanion(t, fake)
	if _, stderr, err := runForwardForTest(t, "5173", "--profile", "m2", "--label", "web", "--path", "/app", "--duration", "1h"); err != nil {
		t.Fatalf("forward: %v (stderr %q)", err, stderr)
	}
	want := []recordedRequest{
		{Path: "POST /v1/ports/forwards/open", Body: map[string]any{"remote_port": 5173.0}},
		{Path: "POST /v1/ports/forwards/5173/edit", Body: map[string]any{"label": "web", "path": "/app", "duration": "1h"}},
	}
	if !reflect.DeepEqual(fake.requests, want) {
		t.Fatalf("requests = %+v, want %+v", fake.requests, want)
	}
}

func TestForwardSaysWhichLocalPortItUsesWhenTheAskedOneIsBusy(t *testing.T) {
	fake := &fakeCompanion{open: map[int]map[string]any{5173: forwardInfo(5173, 5174, nil)}}
	startFakeCompanion(t, fake)
	stdout, _, err := runForwardForTest(t, "--profile", "m2", "5173")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Opened port 5173: http://localhost:5174 (local port 5173 is busy; using 5174)\n"; stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
}

func TestForwardTellsAPortThatWasAlreadyForwarded(t *testing.T) {
	fake := &fakeCompanion{
		forwards: []portsproto.ForwardInfo{{RemotePort: 5173, LocalPort: 5180, URL: "http://localhost:5180"}},
		open:     map[int]map[string]any{5173: forwardInfo(5173, 5180, nil)},
	}
	startFakeCompanion(t, fake)
	stdout, _, err := runForwardForTest(t, "5173", "--profile", "m2")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Port 5173 was already forwarded: http://localhost:5180\n"; stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
}

func TestForwardPrintsJSON(t *testing.T) {
	fake := &fakeCompanion{
		open: map[int]map[string]any{5173: forwardInfo(5173, 5174, map[string]any{"named_url": "http://web.m2.localhost:5174"})},
		fail: map[int]string{22: "port 22 is blocked"},
	}
	startFakeCompanion(t, fake)
	stdout, stderr, err := runForwardForTest(t, "5173", "22", "--json", "--profile", "m2")
	if err == nil || !strings.Contains(err.Error(), "1 of 2 ports") {
		t.Fatalf("a failed port must fail the command, got %v", err)
	}
	if stderr != "" {
		t.Fatalf("--json must keep stderr clean, got %q", stderr)
	}
	var out struct {
		Forwards []struct {
			RemotePort         int    `json:"remote_port"`
			LocalPort          int    `json:"local_port"`
			URL                string `json:"url"`
			NamedURL           string `json:"named_url"`
			Origin             string `json:"origin"`
			RequestedLocalPort int    `json:"requested_local_port"`
		} `json:"forwards"`
		Errors []forwardFailure `json:"errors"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if len(out.Forwards) != 1 {
		t.Fatalf("forwards = %+v", out.Forwards)
	}
	got := out.Forwards[0]
	if got.RemotePort != 5173 || got.LocalPort != 5174 || got.URL != "http://localhost:5174" || got.NamedURL != "http://web.m2.localhost:5174" || got.Origin != "manual" || got.RequestedLocalPort != 5173 {
		t.Fatalf("forward = %+v", got)
	}
	if !reflect.DeepEqual(out.Errors, []forwardFailure{{RemotePort: 22, Error: "port 22 is blocked"}}) {
		t.Fatalf("errors = %+v", out.Errors)
	}
}

func TestForwardReportsAFailedPortAndKeepsGoing(t *testing.T) {
	fake := &fakeCompanion{
		open: map[int]map[string]any{5173: forwardInfo(5173, 5173, nil)},
		fail: map[int]string{22: "port 22 is blocked"},
	}
	startFakeCompanion(t, fake)
	stdout, stderr, err := runForwardForTest(t, "22", "5173", "--profile", "m2")
	if err == nil {
		t.Fatal("a failed port must fail the command")
	}
	if !strings.Contains(stderr, "Port 22 could not be opened: port 22 is blocked") {
		t.Fatalf("stderr = %q", stderr)
	}
	if stdout != "Opened port 5173: http://localhost:5173\n" {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestForwardWithoutARunningCompanionSaysHowToStartIt(t *testing.T) {
	testenv.IsolateCacheDirs(t)
	_, _, err := runForwardForTest(t, "5173", "--profile", "m2")
	if err == nil || !strings.Contains(err.Error(), "agentport companion start m2") {
		t.Fatalf("err = %v, want the hint to start the Companion", err)
	}
}

// The binary dispatches the command and lists it in the help.
func TestCLIForwardIsACommand(t *testing.T) {
	help := runCLI(t, "help", "forward")
	if help.exitCode != 0 || !strings.Contains(help.stdout, "agentport forward <remote-port>[:<local-port>]") {
		t.Fatalf("help forward = %+v", help)
	}
	bad := runCLI(t, "forward", "70000", "--profile", "m2")
	if bad.exitCode == 0 || !strings.Contains(bad.stderr, "70000") {
		t.Fatalf("forward 70000 = %+v, want an error about the port", bad)
	}
}
