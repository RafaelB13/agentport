package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/connect"
	"github.com/rafaelb13/agentport/internal/testenv"
)

// TestMain keeps the state file and every user directory in a temporary home.
func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }

// fakes records what the hooks were asked. No hook runs ssh or reads a home.
type fakes struct {
	mu        sync.Mutex
	discovers []connect.Options
	tests     []string
	setups    []SetupJob
	setup     func(job SetupJob) error
	opened    []string
}

func (f *fakes) hooks() Hooks {
	return Hooks{
		Version: "v9.9.9",
		Discover: func(_ context.Context, options connect.Options) connect.Result {
			f.mu.Lock()
			f.discovers = append(f.discovers, options)
			f.mu.Unlock()
			suggestions := []connect.Suggestion{
				{ID: "a1", Name: "devbox", Destination: "devbox", Host: "10.0.0.12", User: "rafael", Port: 2222, Sources: []string{connect.SourceSSHConfig}, SetupDestination: "devbox"},
				{ID: "b2", Name: "vs-jump", Destination: "vs-jump", Sources: []string{connect.SourceVSCode}, ConfigFile: "/fake/vscode_config", SetupBlocked: connect.SetupNeedsJumpHost},
				{ID: "c3", Name: "vs-direct", Destination: "vs-direct", Sources: []string{connect.SourceVSCode}, ConfigFile: "/fake/vscode_config", SetupDestination: "ssh://coder@172.16.0.5:2200", SetupIdentity: "/fake/id_vscode"},
			}
			if options.History {
				suggestions = append(suggestions, connect.Suggestion{ID: "d4", Name: "ops@build.example", Destination: "ops@build.example", Sources: []string{connect.SourceHistory}, SetupDestination: "ops@build.example"})
			}
			return connect.Result{Suggestions: suggestions, HistorySearched: options.History}
		},
		Test: func(_ context.Context, destination, configFile string) connect.TestResult {
			f.mu.Lock()
			f.tests = append(f.tests, destination+"|"+configFile)
			f.mu.Unlock()
			return connect.TestResult{Outcome: connect.OutcomeInstalled, Version: "v0.4.0"}
		},
		Setup: func(job SetupJob) error {
			f.mu.Lock()
			f.setups = append(f.setups, job)
			run := f.setup
			f.mu.Unlock()
			if run != nil {
				return run(job)
			}
			fmt.Fprintln(job.Out, "Installing agentport v0.4.0 on "+job.Destination+"...")
			return nil
		},
		Profiles: func() ([]companion.ProfileEntry, error) {
			return []companion.ProfileEntry{{Name: "m2", Destination: "devbox", Running: true}}, nil
		},
		OpenProfile: func(name string) (string, error) {
			f.mu.Lock()
			f.opened = append(f.opened, name)
			f.mu.Unlock()
			return "http://127.0.0.1:1/view/token-of-" + name + "/", nil
		},
		Executable: func() (string, error) { return "/fake/agentport", nil },
	}
}

func startServer(t *testing.T, hooks Hooks) (*Server, string) {
	t.Helper()
	testenv.IsolateCacheDirs(t)
	server, err := Start(hooks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server, ViewURL(server.State)
}

func request(t *testing.T, method, url, body string, headers ...string) (int, string, http.Header) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for index := 0; index+1 < len(headers); index += 2 {
		req.Header.Set(headers[index], headers[index+1])
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(payload), response.Header
}

func TestPageIsLoopbackOnlyAndKeepsThePanelProtections(t *testing.T) {
	server, base := startServer(t, (&fakes{}).hooks())
	if !strings.HasPrefix(server.State.Address, "127.0.0.1:") {
		t.Fatalf("listens on %s", server.State.Address)
	}
	code, page, headers := request(t, http.MethodGet, base, "")
	if code != http.StatusOK {
		t.Fatalf("page = %d", code)
	}
	csp := headers.Get("Content-Security-Policy")
	for _, directive := range []string{"default-src 'self'", "script-src 'self'", "connect-src 'self'", "frame-ancestors 'none'", "form-action 'none'"} {
		if !strings.Contains(csp, directive) {
			t.Errorf("CSP %q lacks %q", csp, directive)
		}
	}
	if headers.Get("Referrer-Policy") != "no-referrer" || headers.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers = %v", headers)
	}
	if !strings.Contains(page, `content="/connect/`+server.State.ViewToken+`"`) {
		t.Fatal("the page does not carry its base path")
	}
	for _, external := range []string{"https://", "http://"} {
		if strings.Contains(page, external) {
			t.Fatalf("the page references an external URL (%s)", external)
		}
	}
	wrong := "http://" + server.State.Address + "/connect/not-the-token/"
	if code, _, _ := request(t, http.MethodGet, wrong, ""); code != http.StatusNotFound {
		t.Fatalf("a wrong view token = %d", code)
	}
	if code, _, _ := request(t, http.MethodGet, wrong+"api/connect/suggestions", ""); code != http.StatusNotFound {
		t.Fatalf("the API with a wrong token = %d", code)
	}
	if code, _, _ := request(t, http.MethodGet, base+"assets/favicon.svg", ""); code != http.StatusOK {
		t.Fatalf("asset = %d", code)
	}
	if code, body, _ := request(t, http.MethodGet, base+"api/status", ""); code != http.StatusOK || !strings.Contains(body, `"mode":"standalone"`) {
		t.Fatalf("status = %d %s", code, body)
	}
}

func TestStateFileHealthAndStop(t *testing.T) {
	server, _ := startServer(t, (&fakes{}).hooks())
	state, err := LoadState()
	if err != nil || state.ViewToken != server.State.ViewToken || state.PID != os.Getpid() {
		t.Fatalf("state = %+v, %v", state, err)
	}
	if !Healthy(state) {
		t.Fatal("not healthy")
	}
	if code, _, _ := request(t, http.MethodGet, "http://"+state.Address+"/v1/healthz", ""); code != http.StatusUnauthorized {
		t.Fatalf("health without the control token = %d", code)
	}
	if err := Stop(state); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("did not stop")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := LoadState(); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the state file was left behind")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSuggestionsReadTheHistoryOnlyWithTheOptIn(t *testing.T) {
	fake := &fakes{}
	_, base := startServer(t, fake.hooks())
	code, body, _ := request(t, http.MethodGet, base+"api/connect/suggestions", "")
	if code != http.StatusOK {
		t.Fatalf("suggestions = %d %s", code, body)
	}
	var list struct {
		Suggestions []map[string]any `json:"suggestions"`
		History     bool             `json:"history_searched"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	if list.History || len(list.Suggestions) != 3 || fake.discovers[0].History {
		t.Fatalf("without the opt-in: %s", body)
	}
	devbox := list.Suggestions[0]
	if devbox["profile"] != "m2" || devbox["suggested_profile"] != "devbox" {
		t.Fatalf("devbox = %v", devbox)
	}
	// The page never learns the config file or the key path setup will use.
	if strings.Contains(body, "/fake/vscode_config") || strings.Contains(body, "/fake/id_vscode") {
		t.Fatalf("internal paths leaked: %s", body)
	}
	_, body, _ = request(t, http.MethodGet, base+"api/connect/suggestions?history=1", "")
	if !strings.Contains(body, `"history_searched":true`) || !strings.Contains(body, "ops@build.example") || !fake.discovers[1].History {
		t.Fatalf("with the opt-in: %s", body)
	}
}

func TestTestUsesTheListedSuggestionOrAValidTypedDestination(t *testing.T) {
	fake := &fakes{}
	_, base := startServer(t, fake.hooks())
	request(t, http.MethodGet, base+"api/connect/suggestions", "")
	code, body, _ := request(t, http.MethodPost, base+"api/connect/test", `{"id":"c3"}`)
	if code != http.StatusOK || !strings.Contains(body, `"outcome":"installed"`) {
		t.Fatalf("test = %d %s", code, body)
	}
	code, _, _ = request(t, http.MethodPost, base+"api/connect/test", `{"destination":"me@10.0.0.9:2201"}`)
	if code != http.StatusOK {
		t.Fatalf("typed test = %d", code)
	}
	for _, bad := range []string{`{"destination":"-oProxyCommand=id"}`, `{"destination":"me@host;id"}`, `{"id":"unknown"}`, `{}`} {
		if code, body, _ := request(t, http.MethodPost, base+"api/connect/test", bad); code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", bad, code, body)
		}
	}
	want := []string{"vs-direct|/fake/vscode_config", "ssh://me@10.0.0.9:2201|"}
	if fmt.Sprint(fake.tests) != fmt.Sprint(want) {
		t.Fatalf("tests = %q, want %q", fake.tests, want)
	}
}

func TestChangingRequestsMustBeSameSiteJSON(t *testing.T) {
	fake := &fakes{}
	_, base := startServer(t, fake.hooks())
	for _, headers := range [][]string{
		{"Content-Type", "text/plain"},
		{"Content-Type", "application/x-www-form-urlencoded"},
		{"Sec-Fetch-Site", "cross-site"},
	} {
		code, _, _ := request(t, http.MethodPost, base+"api/connect/setup", `{"destination":"me@host"}`, headers...)
		if code != http.StatusForbidden {
			t.Errorf("headers %q = %d, want 403", headers, code)
		}
	}
	if len(fake.setups) != 0 {
		t.Fatal("a refused request started a setup")
	}
}

// poll reads a job until it reaches a state.
func poll(t *testing.T, base, id string, until func(jobView) bool) jobView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	after, version := 0, -1
	var lines []string
	for time.Now().Before(deadline) {
		_, body, _ := request(t, http.MethodGet, fmt.Sprintf("%sapi/connect/jobs/%s?after=%d&version=%d", base, id, after, version), "")
		var view jobView
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			t.Fatalf("job = %s", body)
		}
		lines = append(lines, view.Lines...)
		after, version = view.Next, view.Version
		if until(view) {
			view.Lines = lines
			return view
		}
	}
	t.Fatal("the job did not reach the expected state")
	return jobView{}
}

func TestSetupStreamsProgressAndSwitchesToTheNewPanel(t *testing.T) {
	fake := &fakes{}
	_, base := startServer(t, fake.hooks())
	request(t, http.MethodGet, base+"api/connect/suggestions", "")
	code, body, _ := request(t, http.MethodPost, base+"api/connect/setup", `{"id":"c3","profile":"vs"}`)
	if code != http.StatusOK {
		t.Fatalf("setup = %d %s", code, body)
	}
	var started jobView
	_ = json.Unmarshal([]byte(body), &started)
	done := poll(t, base, started.ID, func(view jobView) bool { return view.State == jobDone })
	if done.URL != "http://127.0.0.1:1/view/token-of-vs/" || len(done.Lines) != 1 || !strings.Contains(done.Lines[0], "ssh://coder@172.16.0.5:2200") {
		t.Fatalf("done = %+v", done)
	}
	job := fake.setups[0]
	if job.Profile != "vs" || job.Destination != "ssh://coder@172.16.0.5:2200" || job.IdentityFile != "/fake/id_vscode" {
		t.Fatalf("setup job = %+v", job)
	}
	if code, _, _ := request(t, http.MethodPost, base+"api/connect/setup", `{"id":"b2"}`); code != http.StatusBadRequest {
		t.Fatalf("a host that needs its jump host = %d", code)
	}
	if code, _, _ := request(t, http.MethodPost, base+"api/connect/setup", `{"destination":"me@host","profile":"../x"}`); code != http.StatusBadRequest {
		t.Fatalf("an invalid profile name = %d", code)
	}
}

func TestSetupReportsFailures(t *testing.T) {
	fake := &fakes{setup: func(job SetupJob) error {
		fmt.Fprint(job.Out, "partial line\x1b[31m without end")
		return errors.New("install agentport on me@host: exit status 1")
	}}
	_, base := startServer(t, fake.hooks())
	_, body, _ := request(t, http.MethodPost, base+"api/connect/setup", `{"destination":"me@host"}`)
	var started jobView
	_ = json.Unmarshal([]byte(body), &started)
	if started.Profile != "host" {
		t.Fatalf("default profile = %q", started.Profile)
	}
	failed := poll(t, base, started.ID, func(view jobView) bool { return view.State == jobFailed })
	if failed.Error != "install agentport on me@host: exit status 1" || len(failed.Lines) != 1 || strings.Contains(failed.Lines[0], "\x1b") {
		t.Fatalf("failed = %+v", failed)
	}
	if len(fake.opened) != 0 {
		t.Fatal("a failed setup opened a panel")
	}
}

func TestSetupAsksThePasswordThroughThePanel(t *testing.T) {
	release := make(chan struct{})
	var got bytes.Buffer
	var askOK bool
	fake := &fakes{}
	fake.setup = func(job SetupJob) error {
		environment := map[string]string{}
		for _, entry := range job.AskpassEnv {
			key, value, _ := strings.Cut(entry, "=")
			environment[key] = value
		}
		if environment["SSH_ASKPASS"] != "/fake/agentport" || environment["SSH_ASKPASS_REQUIRE"] != "force" {
			return fmt.Errorf("askpass environment = %v", job.AskpassEnv)
		}
		// What ssh does: run the askpass program with the prompt.
		askOK = RunAskpass("me@host's password: ", &got, func(key string) string { return environment[key] })
		<-release
		return nil
	}
	server, base := startServer(t, fake.hooks())
	_, body, _ := request(t, http.MethodPost, base+"api/connect/setup", `{"destination":"me@host"}`)
	var started jobView
	_ = json.Unmarshal([]byte(body), &started)
	waiting := poll(t, base, started.ID, func(view jobView) bool { return view.State == jobWaiting })
	if waiting.Prompt != "me@host's password:" || !waiting.Secret {
		t.Fatalf("waiting = %+v", waiting)
	}
	// Another setup cannot start meanwhile.
	if code, _, _ := request(t, http.MethodPost, base+"api/connect/setup", `{"destination":"me@other"}`); code != http.StatusConflict {
		t.Fatalf("a second setup = %d", code)
	}
	// The askpass endpoint refuses a wrong token.
	if code, _, _ := request(t, http.MethodPost, "http://"+server.State.Address+askpassPath, `{"prompt":"x"}`, "Authorization", "Bearer nope"); code != http.StatusUnauthorized {
		t.Fatalf("askpass with a wrong token = %d", code)
	}
	if code, _, _ := request(t, http.MethodPost, base+"api/connect/jobs/"+started.ID+"/answer", `{"answer":"a\nb"}`); code != http.StatusBadRequest {
		t.Fatalf("a multi-line answer = %d", code)
	}
	if code, body, _ := request(t, http.MethodPost, base+"api/connect/jobs/"+started.ID+"/answer", `{"answer":"s3cret"}`); code != http.StatusOK {
		t.Fatalf("answer = %d %s", code, body)
	}
	poll(t, base, started.ID, func(view jobView) bool { return view.State == jobRunning && view.Prompt == "" })
	close(release)
	done := poll(t, base, started.ID, func(view jobView) bool { return view.State == jobDone })
	if !askOK || got.String() != "s3cret\n" {
		t.Fatalf("askpass printed %q (ok %v)", got.String(), askOK)
	}
	for _, line := range done.Lines {
		if strings.Contains(line, "s3cret") {
			t.Fatal("the password reached the progress lines")
		}
	}
	if code, _, _ := request(t, http.MethodPost, base+"api/connect/jobs/"+started.ID+"/answer", `{"answer":"late"}`); code != http.StatusConflict {
		t.Fatalf("an answer with no prompt = %d", code)
	}
}

func TestCancelledPromptFailsTheAskpass(t *testing.T) {
	result := make(chan bool, 1)
	fake := &fakes{}
	fake.setup = func(job SetupJob) error {
		environment := map[string]string{}
		for _, entry := range job.AskpassEnv {
			key, value, _ := strings.Cut(entry, "=")
			environment[key] = value
		}
		ok := RunAskpass("Password:", io.Discard, func(key string) string { return environment[key] })
		result <- ok
		if !ok {
			return errors.New("install agentport SSH key on me@host: exit status 255")
		}
		return nil
	}
	_, base := startServer(t, fake.hooks())
	_, body, _ := request(t, http.MethodPost, base+"api/connect/setup", `{"destination":"me@host"}`)
	var started jobView
	_ = json.Unmarshal([]byte(body), &started)
	poll(t, base, started.ID, func(view jobView) bool { return view.State == jobWaiting })
	request(t, http.MethodPost, base+"api/connect/jobs/"+started.ID+"/answer", `{"cancel":true}`)
	if <-result {
		t.Fatal("a cancelled prompt answered")
	}
	poll(t, base, started.ID, func(view jobView) bool { return view.State == jobFailed })
}

func TestRunAskpassTalksOnlyToLoopback(t *testing.T) {
	for _, address := range []string{"http://example.com/v1/askpass", "https://127.0.0.1:1/v1/askpass", "http://127.0.0.1:1/elsewhere", ""} {
		environment := map[string]string{AskpassURLEnv: address, AskpassTokenEnv: "t"}
		if RunAskpass("Password:", io.Discard, func(key string) string { return environment[key] }) {
			t.Errorf("%q was used", address)
		}
	}
}

func TestProfilesAndOpen(t *testing.T) {
	fake := &fakes{}
	_, base := startServer(t, fake.hooks())
	code, body, _ := request(t, http.MethodGet, base+"api/connect/profiles", "")
	if code != http.StatusOK || !strings.Contains(body, `"name":"m2"`) {
		t.Fatalf("profiles = %d %s", code, body)
	}
	code, body, _ = request(t, http.MethodPost, base+"api/connect/profiles/open", `{"profile":"m2"}`)
	if code != http.StatusOK || !strings.Contains(body, "token-of-m2") {
		t.Fatalf("open = %d %s", code, body)
	}
	if code, _, _ := request(t, http.MethodPost, base+"api/connect/profiles/open", `{"profile":"../m2"}`); code != http.StatusBadRequest {
		t.Fatalf("an invalid profile = %d", code)
	}
}

func TestIdleServerStops(t *testing.T) {
	hooks := (&fakes{}).hooks()
	hooks.IdleTimeout = 80 * time.Millisecond
	server, _ := startServer(t, hooks)
	select {
	case <-server.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("an idle connect screen kept running")
	}
}
