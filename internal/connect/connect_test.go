package connect

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/testenv"
)

// TestMain points HOME and every user directory at a temporary one, so no test
// can read the developer's real ~/.ssh, history or editor settings.
func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }

// fixtureHome is testdata/home as an absolute path: the fake home every
// discovery test reads.
func fixtureHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.Abs(filepath.Join("testdata", "home"))
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	payload, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func aliases(entries []HostEntry) []string {
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Alias)
	}
	return names
}

func TestSSHConfigReadsIncludesSkipsWildcardsAndMatchBlocks(t *testing.T) {
	home := fixtureHome(t)
	var read []string
	reader := ConfigReader{
		Home: home,
		ReadFile: func(path string) ([]byte, error) {
			read = append(read, path)
			return os.ReadFile(path)
		},
		Glob: filepath.Glob,
	}
	entries := reader.Hosts(filepath.Join(home, ".ssh", "config"))
	// The relative glob config.d/*.conf is read in sorted order, before the
	// absolute ~/.ssh/extra.conf and the main file's own hosts. Wildcards (*,
	// lab?, *.corp, !secret.corp), a quoted alias with a space, an alias that
	// starts with a dash and the Match block's include are skipped.
	want := []string{"work-api", "lab-gpu", "Extra-Box", "devbox", "devbox-alt", "gpu", "valid-after-quoted"}
	if got := aliases(entries); !reflect.DeepEqual(got, want) {
		t.Fatalf("aliases = %q, want %q", got, want)
	}
	for _, path := range read {
		if strings.HasSuffix(path, "match-only.conf") || strings.HasSuffix(path, "README.txt") {
			t.Fatalf("read %s, which only a Match block or no glob includes", path)
		}
	}
	extraReads := 0
	for _, path := range read {
		if strings.HasSuffix(path, "extra.conf") {
			extraReads++
		}
	}
	if extraReads != 1 {
		t.Fatalf("extra.conf read %d times; an Include loop must be read once", extraReads)
	}
	byAlias := map[string]HostEntry{}
	for _, entry := range entries {
		byAlias[entry.Alias] = entry
	}
	devbox := byAlias["devbox"]
	// The trailing comment is dropped, the first block wins over the later one,
	// and the Host * block's User does not leak in.
	if devbox.HostName != "10.0.0.12" || devbox.User != "rafael" || devbox.Port != "2222" ||
		devbox.IdentityFile != "~/.ssh/id_devbox" || devbox.ProxyJump != "bastion" {
		t.Fatalf("devbox = %+v", devbox)
	}
	if alt := byAlias["devbox-alt"]; alt.HostName != "10.0.0.12" || alt.User != "rafael" {
		t.Fatalf("second alias of the same Host line = %+v", alt)
	}
	// Host=gpu and HostName="..." with User = "ml": the = and quoted forms.
	if gpu := byAlias["gpu"]; gpu.HostName != "gpu-01.lab.example" || gpu.User != "ml" {
		t.Fatalf("gpu = %+v (the Match block must not set its User)", gpu)
	}
	if extra := byAlias["Extra-Box"]; extra.HostName != "extra.example" || !strings.HasSuffix(extra.File, "extra.conf") {
		t.Fatalf("lowercase keywords and tabs: %+v", extra)
	}
}

func TestSSHConfigLineForms(t *testing.T) {
	cases := []struct {
		line     string
		keyword  string
		argument []string
	}{
		{"Host a b", "host", []string{"a", "b"}},
		{"  HostName=10.0.0.1", "hostname", []string{"10.0.0.1"}},
		{"User = \"me\"", "user", []string{"me"}},
		{"IdentityFile \"~/My Keys/id\"  # comment", "identityfile", []string{"~/My Keys/id"}},
		{"Host a#b", "host", []string{"a#b"}},
		{"# Host commented", "", nil},
		{"Host \"unterminated", "host", nil},
		{"", "", nil},
	}
	for _, c := range cases {
		keyword, arguments := configLine(c.line)
		if keyword != c.keyword || !reflect.DeepEqual(arguments, c.argument) {
			t.Errorf("configLine(%q) = %q %q, want %q %q", c.line, keyword, arguments, c.keyword, c.argument)
		}
	}
}

func TestSSHConfigMissingFileHasNoHosts(t *testing.T) {
	reader := ConfigReader{Home: t.TempDir(), ReadFile: os.ReadFile, Glob: filepath.Glob}
	if hosts := reader.Hosts(filepath.Join(t.TempDir(), "missing")); len(hosts) != 0 {
		t.Fatalf("hosts = %v", hosts)
	}
}

func TestParseSSHG(t *testing.T) {
	resolved := ParseSSHG(fixture(t, "sshg-devbox.txt"))
	want := Resolved{User: "rafael", HostName: "10.0.0.12", Port: 2222, IdentityFiles: []string{"~/.ssh/id_devbox", "~/.ssh/id_rsa"}, ProxyJump: "bastion"}
	if !reflect.DeepEqual(resolved, want) {
		t.Fatalf("resolved = %+v, want %+v", resolved, want)
	}
	plain := ParseSSHG(fixture(t, "sshg-plain.txt"))
	if plain.ProxyJump != "" || plain.ProxyCommand != "" || plain.Port != 22 || len(plain.IdentityFiles) != 3 {
		t.Fatalf("plain = %+v", plain)
	}
}

func TestParseVSCodeSettingsWithCommentsAndTrailingCommas(t *testing.T) {
	settings, err := ParseVSCodeSettings(fixture(t, "vscode-settings.jsonc"))
	if err != nil {
		t.Fatal(err)
	}
	if settings.ConfigFile != "~/.ssh/vscode_config" {
		t.Fatalf("config file = %q", settings.ConfigFile)
	}
	if want := []string{"devbox", "ops@build.example", "url-like"}; !reflect.DeepEqual(settings.Hosts, want) {
		t.Fatalf("hosts = %q, want %q", settings.Hosts, want)
	}
	if _, err := ParseVSCodeSettings([]byte("{not json")); err == nil {
		t.Fatal("broken settings were accepted")
	}
	// Comment markers inside strings are text.
	got := string(stripJSONC([]byte(`{"a": "x // y /* z */", "b": [1, 2,],}`)))
	if got != `{"a": "x // y /* z */", "b": [1, 2]}` {
		t.Fatalf("stripped = %s", got)
	}
}

func TestParseProcessListOnMacOS(t *testing.T) {
	sessions := ParseProcessList(fixture(t, "ps-darwin.txt"))
	var got []string
	for _, session := range sessions {
		got = append(got, session.Target.Destination())
	}
	// -G, -O, -W helpers, agentport's own tunnel, ssh-agent, sshd and other
	// programs are not sessions.
	want := []string{"devbox", "ssh://ops@build.example:2201", "deploy@203.0.113.7"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sessions = %q, want %q", got, want)
	}
	if sessions[0].PID != 1203 {
		t.Fatalf("pid = %d", sessions[0].PID)
	}
}

func TestParseProcessListOnLinux(t *testing.T) {
	sessions := ParseProcessList(fixture(t, "ps-linux.txt"))
	var got []string
	for _, session := range sessions {
		got = append(got, session.Target.Destination()+"|"+session.ConfigFile)
	}
	want := []string{
		"admin@10.20.0.4|",
		"vs-direct|",
		"vs-direct|/home/x/.ssh/vscode_config",
		"ssh://root@[2001:db8::5]:2022|",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sessions = %q, want %q", got, want)
	}
}

func historyDestinations(hosts []HistoryHost) map[string]int {
	counts := map[string]int{}
	for _, host := range hosts {
		counts[host.Target.Destination()] = host.Count
	}
	return counts
}

func TestParseZshExtendedHistory(t *testing.T) {
	hosts := ParseShellHistory(fixture(t, "zsh_history"))
	want := map[string]int{
		"ssh://rafael@10.0.0.12:2222": 1,
		"ops@build.example":           3,
		"admin@bastion.example":       1,
	}
	if got := historyDestinations(hosts); !reflect.DeepEqual(got, want) {
		t.Fatalf("hosts = %v, want %v", got, want)
	}
	if hosts[0].Target.Destination() != "ops@build.example" {
		t.Fatalf("most used first: %v", hosts)
	}
	if !hosts[0].LastUsed.Equal(time.Unix(1700000900, 0)) {
		t.Fatalf("last used = %v", hosts[0].LastUsed)
	}
}

func TestParseBashHistory(t *testing.T) {
	hosts := ParseShellHistory(fixture(t, "bash_history"))
	want := map[string]int{"deploy@203.0.113.7": 2, "quoted@host.example": 1}
	if got := historyDestinations(hosts); !reflect.DeepEqual(got, want) {
		t.Fatalf("hosts = %v, want %v", got, want)
	}
	if !hosts[0].LastUsed.Equal(time.Unix(1690000100, 0)) {
		t.Fatalf("last used = %v", hosts[0].LastUsed)
	}
}

func TestParsePuTTYRegistryExport(t *testing.T) {
	sessions := ParsePuTTYRegistry(string(fixture(t, "putty.reg")))
	var got []string
	for _, session := range sessions {
		got = append(got, session.Name+"="+session.Target.Destination())
	}
	// Default Settings has no host, a serial session is not SSH and a host that
	// starts with a dash is refused.
	want := []string{"prod web=deploy@web.prod.example", "router=ssh://admin@192.168.1.1:2222"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sessions = %q, want %q", got, want)
	}
}

func TestParsePuTTYRegQueryOutput(t *testing.T) {
	sessions := ParsePuTTYRegistry(string(fixture(t, "putty-query.txt")))
	if len(sessions) != 1 || sessions[0].Name != "lab box" || sessions[0].Target.Destination() != "ssh://lab@10.0.0.40:8738" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestDestinationsAreValidated(t *testing.T) {
	valid := []string{"devbox", "me@10.0.0.1", "me@host.example", "ssh://me@host:2222", "ssh://me@[2001:db8::1]:22", "me@2001:db8::1", "a_b.c-d"}
	for _, destination := range valid {
		if !ValidDestination(destination) {
			t.Errorf("%q was refused", destination)
		}
	}
	invalid := []string{"", "-oProxyCommand=x", "me@-oProxyCommand=x", "-l", "me@host;rm", "me@host name", "me@$(id)", "me@host`id`", "ssh://me@host:99999", "me@", "'quoted'", "ssh://me@host/x", "a\nb", strings.Repeat("a", 300)}
	for _, destination := range invalid {
		if ValidDestination(destination) {
			t.Errorf("%q was accepted", destination)
		}
	}
}

func TestParseTyped(t *testing.T) {
	cases := map[string]string{
		"rafael@10.0.0.12":         "rafael@10.0.0.12",
		"  rafael@10.0.0.12  ":     "rafael@10.0.0.12",
		"ssh rafael@10.0.0.12":     "rafael@10.0.0.12",
		"rafael@10.0.0.12:2222":    "ssh://rafael@10.0.0.12:2222",
		"rafael@10.0.0.12:22":      "rafael@10.0.0.12",
		"rafael@[2001:db8::1]:222": "ssh://rafael@[2001:db8::1]:222",
		"rafael@2001:db8::1":       "rafael@2001:db8::1",
		"devbox":                   "devbox",
		"ssh://me@host:2200":       "ssh://me@host:2200",
	}
	for input, want := range cases {
		got, err := ParseTyped(input)
		if err != nil || got != want {
			t.Errorf("ParseTyped(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "-oProxyCommand=sh", "me@host;id", "me@host:0", "a b"} {
		if got, err := ParseTyped(input); err == nil {
			t.Errorf("ParseTyped(%q) = %q, want an error", input, got)
		}
	}
}

func TestClassifyTest(t *testing.T) {
	cases := []struct {
		name           string
		stdout, stderr string
		code           int
		want           TestResult
	}{
		{"installed", "/home/me/.local/bin/agentport\nv0.4.1\n", "", 0, TestResult{Outcome: OutcomeInstalled, Version: "v0.4.1"}},
		{"installed, no version", "/usr/local/bin/agentport\n", "", 1, TestResult{Outcome: OutcomeInstalled}},
		{"key works, not installed", "", "sh: agentport: command not found\n", 127, TestResult{Outcome: OutcomeKeyWorks}},
		{"key works, banner", "Welcome to Ubuntu\n", "", 127, TestResult{Outcome: OutcomeKeyWorks}},
		{"password", "", "me@host: Permission denied (publickey,password).\r\n", 255, TestResult{Outcome: OutcomePassword}},
		{"keyboard-interactive", "", "Permission denied (publickey,keyboard-interactive).\n", 255, TestResult{Outcome: OutcomePassword}},
		{"key rejected", "", "me@host: Permission denied (publickey).\n", 255, TestResult{Outcome: OutcomeKeyRejected, Message: "me@host: Permission denied (publickey)."}},
		{"host unknown", "", "No ED25519 host key is known for host and you have requested strict checking.\r\nHost key verification failed.\r\n", 255, TestResult{Outcome: OutcomeHostUnknown, Message: "Host key verification failed."}},
		{"host changed", "", "@@@@@@@@@@@\n@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @\n@@@@@@@@@@@\nHost key verification failed.\n", 255, TestResult{Outcome: OutcomeHostChanged, Message: "Host key verification failed."}},
		{"resolve", "", "ssh: Could not resolve hostname nowhere: nodename nor servname provided, or not known\n", 255, TestResult{Outcome: OutcomeUnreachable, Message: "ssh: Could not resolve hostname nowhere: nodename nor servname provided, or not known"}},
		{"refused", "", "ssh: connect to host 10.0.0.1 port 22: Connection refused\n", 255, TestResult{Outcome: OutcomeUnreachable, Message: "ssh: connect to host 10.0.0.1 port 22: Connection refused"}},
		{"timeout", "", "ssh: connect to host 10.0.0.1 port 22: Operation timed out\n", 255, TestResult{Outcome: OutcomeTimeout, Message: "ssh: connect to host 10.0.0.1 port 22: Operation timed out"}},
		{"other", "", "kex_exchange_identification: Connection closed by remote host\x1b[31m\n", 255, TestResult{Outcome: OutcomeError, Message: "kex_exchange_identification: Connection closed by remote host[31m"}},
	}
	for _, c := range cases {
		if got := ClassifyTest(c.stdout, c.stderr, c.code); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestRunTestUsesBatchModeArgvAndReportsTimeouts(t *testing.T) {
	var calls [][]string
	run := func(ctx context.Context, name string, arguments ...string) ([]byte, []byte, int, error) {
		calls = append(calls, append([]string{name}, arguments...))
		return []byte("/home/me/.local/bin/agentport\nv1.2.3\n"), nil, 0, nil
	}
	result := RunTest(context.Background(), run, "me@host.example", "")
	if result.Outcome != OutcomeInstalled || result.Version != "v1.2.3" {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", "me@host.example", testRemoteCommand}
	if !reflect.DeepEqual(calls[0], want) {
		t.Fatalf("argv = %q, want %q", calls[0], want)
	}
	RunTest(context.Background(), run, "vs-direct", "/home/me/.ssh/vscode_config")
	if calls[1][1] != "-F" || calls[1][2] != "/home/me/.ssh/vscode_config" {
		t.Fatalf("argv with a config file = %q", calls[1])
	}
	if result := RunTest(context.Background(), run, "-oProxyCommand=id", ""); result.Outcome != OutcomeError || len(calls) != 2 {
		t.Fatalf("a dash destination ran ssh: %+v", result)
	}
	stalled := func(ctx context.Context, name string, arguments ...string) ([]byte, []byte, int, error) {
		<-ctx.Done()
		return nil, nil, -1, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if result := RunTest(ctx, stalled, "me@host.example", ""); result.Outcome != OutcomeTimeout {
		t.Fatalf("stalled ssh = %+v", result)
	}
}

// fakeRunner answers ssh -G and ps from fixtures and records every command.
type fakeRunner struct {
	mu    sync.Mutex
	calls [][]string
	ps    []byte
}

// recorded returns a copy of the commands run so far.
func (f *fakeRunner) recorded() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.calls...)
}

func (f *fakeRunner) run(_ context.Context, name string, arguments ...string) ([]byte, []byte, int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string{name}, arguments...))
	f.mu.Unlock()
	switch {
	case name == "ps":
		return f.ps, nil, 0, nil
	case name == "ssh" && len(arguments) >= 2 && arguments[len(arguments)-2] == "-G":
		alias := arguments[len(arguments)-1]
		switch alias {
		case "devbox":
			return []byte("user rafael\nhostname 10.0.0.12\nport 2222\nidentityfile ~/.ssh/id_devbox\nproxyjump bastion\n"), nil, 0, nil
		case "vs-direct":
			return []byte("user coder\nhostname 172.16.0.5\nport 2200\nidentityfile " + "/fakehome/.ssh/id_vscode\n"), nil, 0, nil
		case "vs-jump":
			return []byte("user me\nhostname 172.16.0.6\nport 22\nproxyjump bastion\n"), nil, 0, nil
		}
		return nil, []byte("ssh: unknown"), 255, nil
	}
	return nil, nil, 1, errors.New("unexpected command " + name)
}

func discoveryEnv(t *testing.T, runner *fakeRunner) Env {
	t.Helper()
	home := fixtureHome(t)
	settingsDir := t.TempDir()
	settings := filepath.Join(settingsDir, "Code", "User", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, fixture(t, "vscode-settings.jsonc"), 0o600); err != nil {
		t.Fatal(err)
	}
	var history []byte
	history = append(history, fixture(t, "zsh_history")...)
	return Env{
		Home: home, ConfigDir: settingsDir, GOOS: "linux", Glob: filepath.Glob, Run: runner.run,
		ReadFile: func(path string) ([]byte, error) {
			switch filepath.Base(path) {
			case ".zsh_history":
				return history, nil
			case ".bash_history":
				return fixture(t, "bash_history"), nil
			}
			if !strings.HasPrefix(path, home) && !strings.HasPrefix(path, settingsDir) {
				t.Fatalf("discovery read %s, outside the fake home", path)
			}
			return os.ReadFile(path)
		},
	}
}

func byName(result Result) map[string]Suggestion {
	found := map[string]Suggestion{}
	for _, suggestion := range result.Suggestions {
		found[suggestion.Name] = suggestion
	}
	return found
}

func TestDiscoverMergesSourcesWithoutHistory(t *testing.T) {
	runner := &fakeRunner{ps: fixture(t, "ps-linux.txt")}
	env := discoveryEnv(t, runner)
	var historyRead bool
	read := env.ReadFile
	env.ReadFile = func(path string) ([]byte, error) {
		if strings.HasSuffix(path, "_history") {
			historyRead = true
		}
		return read(path)
	}
	result := Discover(context.Background(), env, Options{})
	if historyRead || result.HistorySearched {
		t.Fatal("the shell history was read without the opt-in")
	}
	found := byName(result)
	devbox := found["devbox"]
	if devbox.Host != "10.0.0.12" || devbox.User != "rafael" || devbox.Port != 2222 || devbox.ProxyJump != "bastion" ||
		devbox.IdentityFile != "~"+string(filepath.Separator)+filepath.Join(".ssh", "id_devbox") || devbox.SetupDestination != "devbox" {
		t.Fatalf("devbox = %+v", devbox)
	}
	if !reflect.DeepEqual(devbox.Sources, []string{SourceSSHConfig, SourceVSCode}) {
		t.Fatalf("devbox sources = %q (VS Code's remotePlatform lists it)", devbox.Sources)
	}
	// ssh -G failed for gpu: the file's own directives are used.
	if gpu := found["gpu"]; gpu.Host != "gpu-01.lab.example" || gpu.User != "ml" || gpu.IdentityFile != "" {
		t.Fatalf("gpu = %+v", gpu)
	}
	// A VS Code host of its own config file: tested with -F, set up by address and key.
	direct := found["vs-direct"]
	if direct.ConfigFile != filepath.Join(fixtureHome(t), ".ssh", "vscode_config") || direct.SetupDestination != "ssh://coder@172.16.0.5:2200" ||
		direct.SetupIdentity != "/fakehome/.ssh/id_vscode" || direct.SetupBlocked != "" || !direct.Connected {
		t.Fatalf("vs-direct = %+v", direct)
	}
	if jump := found["vs-jump"]; jump.SetupBlocked != SetupNeedsJumpHost || jump.SetupDestination != "" {
		t.Fatalf("vs-jump = %+v", jump)
	}
	if ops := found["ops@build.example"]; !reflect.DeepEqual(ops.Sources, []string{SourceVSCode}) {
		t.Fatalf("a user@host of VS Code = %+v", ops)
	}
	live := found["admin@10.20.0.4"]
	if !live.Connected || !reflect.DeepEqual(live.Sources, []string{SourceLive}) {
		t.Fatalf("live session = %+v", live)
	}
	if result.Suggestions[0].Connected != true {
		t.Fatalf("connected suggestions come first: %+v", result.Suggestions[0])
	}
	for _, call := range runner.recorded() {
		if call[0] == "ssh" && !strings.Contains(strings.Join(call, " "), "-G") {
			t.Fatalf("discovery ran ssh without -G: %q", call)
		}
	}
	for _, suggestion := range result.Suggestions {
		if !ValidDestination(suggestion.Destination) {
			t.Errorf("suggestion %q has an invalid destination %q", suggestion.Name, suggestion.Destination)
		}
	}
}

func TestDiscoverReadsHistoryOnlyWhenAsked(t *testing.T) {
	runner := &fakeRunner{ps: []byte{}}
	result := Discover(context.Background(), discoveryEnv(t, runner), Options{History: true})
	if !result.HistorySearched {
		t.Fatal("history not searched")
	}
	found := byName(result)
	// rafael@10.0.0.12:2222 is devbox: the history adds its source to the alias.
	if devbox := found["devbox"]; !contains(devbox.Sources, SourceHistory) {
		t.Fatalf("devbox sources = %q", devbox.Sources)
	}
	if _, separate := found["ssh://rafael@10.0.0.12:2222"]; separate {
		t.Fatal("the history host of an alias was listed twice")
	}
	ops := found["ops@build.example"]
	if !reflect.DeepEqual(ops.Sources, []string{SourceVSCode, SourceHistory}) || ops.LastUsed == nil {
		t.Fatalf("ops = %+v", ops)
	}
	for _, name := range []string{"admin@bastion.example", "deploy@203.0.113.7", "quoted@host.example"} {
		if suggestion, ok := found[name]; !ok || !reflect.DeepEqual(suggestion.Sources, []string{SourceHistory}) {
			t.Errorf("%s = %+v, %v", name, suggestion, ok)
		}
	}
}

func contains(values []string, value string) bool {
	sorted := append([]string(nil), values...)
	sort.Strings(sorted)
	index := sort.SearchStrings(sorted, value)
	return index < len(sorted) && sorted[index] == value
}

func TestExpandAndShortenHome(t *testing.T) {
	// The home directory uses the platform's separator: on Windows a "/h" home
	// never matches the backslash paths that filepath.Join builds.
	home := filepath.FromSlash("/h")
	if got := expandHome("~/.ssh/x", home); got != filepath.Join(home, ".ssh", "x") {
		t.Fatalf("expand = %q", got)
	}
	if got := expandHome("-F", home); got != "" {
		t.Fatalf("a dash path = %q", got)
	}
	if got := ShortenHome(filepath.Join(home, ".ssh", "id"), home); got != "~"+string(filepath.Separator)+filepath.Join(".ssh", "id") {
		t.Fatalf("shorten = %q", got)
	}
}
