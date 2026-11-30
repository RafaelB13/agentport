package connect

import (
	"context"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sources of a suggestion.
const (
	SourceSSHConfig = "ssh_config"
	SourceVSCode    = "vscode"
	SourceLive      = "live"
	SourcePuTTY     = "putty"
	SourceHistory   = "history"
)

// SetupNeedsJumpHost is why a VS Code host cannot be set up from the panel:
// setup gives ssh a destination, and only ~/.ssh/config can carry the jump host.
const SetupNeedsJumpHost = "needs_jump_host"

// Limits of one discovery.
const (
	maxResolved     = 100
	resolveTimeout  = 3 * time.Second
	resolveParallel = 4
	maxHistoryHosts = 50
	// MaxReadBytes bounds one file read; a longer file is read from its end,
	// where a shell history keeps its latest commands.
	MaxReadBytes = 8 << 20
)

// Suggestion is one server the connect screen offers.
type Suggestion struct {
	ID string `json:"id"`
	// Name is the alias, the PuTTY session name, or the destination.
	Name string `json:"name"`
	// Destination is what Test gives ssh (with ConfigFile for a VS Code host).
	Destination  string `json:"destination"`
	User         string `json:"user,omitempty"`
	Host         string `json:"host,omitempty"`
	Port         int    `json:"port,omitempty"`
	IdentityFile string `json:"identity_file,omitempty"`
	ProxyJump    string `json:"proxy_jump,omitempty"`
	// Sources lists where it was found, in the order of the constants above.
	Sources []string `json:"sources"`
	// Connected is true while an ssh session to it is open.
	Connected bool       `json:"connected"`
	LastUsed  *time.Time `json:"last_used,omitempty"`
	// SetupBlocked says why Set up is not offered; empty when it is.
	SetupBlocked string `json:"setup_blocked,omitempty"`

	// ConfigFile is the -F file a test needs (a VS Code host), never sent to the page.
	ConfigFile string `json:"-"`
	// SetupDestination and SetupIdentity are what setup is given.
	SetupDestination string `json:"-"`
	SetupIdentity    string `json:"-"`

	order int
	entry *HostEntry
	// explicitIdentity is true when the config sets IdentityFile itself.
	explicitIdentity bool
}

// Result is the outcome of a discovery.
type Result struct {
	Suggestions []Suggestion `json:"suggestions"`
	// HistorySearched is true when the shell history was read for this result.
	HistorySearched bool `json:"history_searched"`
}

// Env is what discovery may read. Every field is injected so tests use a
// fake home and fake commands.
type Env struct {
	Home string
	// ConfigDir is the user configuration directory (os.UserConfigDir), where
	// VS Code keeps its settings.
	ConfigDir string
	GOOS      string
	ReadFile  func(path string) ([]byte, error)
	Glob      func(pattern string) ([]string, error)
	Run       Runner
}

// SystemEnv is the environment of this machine.
func SystemEnv() Env {
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	return Env{Home: home, ConfigDir: configDir, GOOS: runtime.GOOS, ReadFile: readBounded, Glob: filepath.Glob, Run: ExecRunner}
}

// readBounded reads a regular file, at most MaxReadBytes of it from its end.
func readBounded(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	if info.Size() > MaxReadBytes {
		if _, err := file.Seek(info.Size()-MaxReadBytes, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(file, MaxReadBytes))
}

// Options choose what a discovery reads beyond the default sources.
type Options struct {
	// History reads ~/.zsh_history and ~/.bash_history. It is off unless the
	// person ticks the option on the connect screen.
	History bool
}

type discovery struct {
	env         Env
	suggestions []*Suggestion
	// byKey finds a suggestion by alias (default config) or by destination.
	byKey map[string]*Suggestion
}

// Discover lists the servers this machine knows. It reads ~/.ssh/config and its
// Include files, VS Code's Remote-SSH settings, the running ssh sessions and,
// on Windows, PuTTY's saved sessions; the shell history only with
// options.History. It writes nothing.
func Discover(ctx context.Context, env Env, options Options) Result {
	d := &discovery{env: env, byKey: map[string]*Suggestion{}}
	reader := ConfigReader{Home: env.Home, ReadFile: env.ReadFile, Glob: env.Glob}
	defaultConfig := filepath.Join(env.Home, ".ssh", "config")
	for _, entry := range reader.Hosts(defaultConfig) {
		d.addConfigHost(entry, "", SourceSSHConfig)
	}
	settings := d.vscodeSettings()
	if path := expandHome(settings.ConfigFile, env.Home); path != "" && filepath.Clean(path) != filepath.Clean(defaultConfig) && filepath.IsAbs(path) {
		for _, entry := range reader.Hosts(path) {
			d.addConfigHost(entry, path, SourceVSCode)
		}
	}
	d.resolve(ctx)
	for _, host := range settings.Hosts {
		if suggestion := d.byKey[aliasKey(host)]; suggestion != nil {
			suggestion.addSource(SourceVSCode)
			continue
		}
		if target, ok := ParseDestination(host); ok && target.User != "" {
			d.addTarget(target, "", SourceVSCode)
		}
	}
	if env.GOOS != "windows" {
		d.addLiveSessions(ctx)
	}
	for _, session := range puttySessions(ctx, env.Run) {
		d.addTarget(session.Target, session.Name, SourcePuTTY)
	}
	result := Result{}
	if options.History {
		result.HistorySearched = true
		d.addHistory()
	}
	sort.SliceStable(d.suggestions, func(i, j int) bool {
		a, b := d.suggestions[i], d.suggestions[j]
		if a.Connected != b.Connected {
			return a.Connected
		}
		return a.order < b.order
	})
	result.Suggestions = make([]Suggestion, 0, len(d.suggestions))
	for _, suggestion := range d.suggestions {
		sort.SliceStable(suggestion.Sources, func(i, j int) bool {
			return sourceRank(suggestion.Sources[i]) < sourceRank(suggestion.Sources[j])
		})
		shown := *suggestion
		shown.IdentityFile = ShortenHome(shown.IdentityFile, env.Home)
		result.Suggestions = append(result.Suggestions, shown)
	}
	return result
}

func sourceRank(source string) int {
	for index, known := range []string{SourceLive, SourceSSHConfig, SourceVSCode, SourcePuTTY, SourceHistory} {
		if source == known {
			return index
		}
	}
	return 99
}

func aliasKey(alias string) string { return "alias:" + alias }

func (d *discovery) add(suggestion *Suggestion) *Suggestion {
	suggestion.order = len(d.suggestions)
	suggestion.ID = suggestionID(suggestion.Sources[0], suggestion.Destination, suggestion.ConfigFile)
	d.suggestions = append(d.suggestions, suggestion)
	return suggestion
}

func suggestionID(parts ...string) string {
	hash := fnv.New64a()
	for _, part := range parts {
		_, _ = hash.Write([]byte(part))
		_, _ = hash.Write([]byte{0})
	}
	return strconv.FormatUint(hash.Sum64(), 36)
}

func (s *Suggestion) addSource(source string) {
	for _, existing := range s.Sources {
		if existing == source {
			return
		}
	}
	s.Sources = append(s.Sources, source)
}

// addConfigHost adds an alias of an ssh_config file. configFile is empty for
// ~/.ssh/config; a VS Code host from another file keeps its file for the test.
func (d *discovery) addConfigHost(entry HostEntry, configFile, source string) {
	key := aliasKey(entry.Alias)
	if configFile != "" {
		key = "file:" + configFile + ":" + entry.Alias
	}
	if existing := d.byKey[key]; existing != nil {
		existing.addSource(source)
		return
	}
	copied := entry
	suggestion := d.add(&Suggestion{
		Name: entry.Alias, Destination: entry.Alias, Sources: []string{source},
		ConfigFile: configFile, SetupDestination: entry.Alias, entry: &copied,
		explicitIdentity: entry.IdentityFile != "",
	})
	d.byKey[key] = suggestion
	if configFile != "" {
		if _, taken := d.byKey[fileAliasKey(entry.Alias)]; !taken {
			d.byKey[fileAliasKey(entry.Alias)] = suggestion
		}
	}
}

// fileAliasKey finds an alias of another config file (VS Code's) by name alone.
func fileAliasKey(alias string) string { return "file-alias:" + alias }

// resolve asks `ssh -G` what each alias resolves to: user, host name, port,
// key and jump host. ssh -G reads the configuration and connects nowhere. When
// it fails, the directives of the file are used.
func (d *discovery) resolve(ctx context.Context) {
	var wait sync.WaitGroup
	slots := make(chan struct{}, resolveParallel)
	for index, suggestion := range d.suggestions {
		if suggestion.entry == nil {
			continue
		}
		if index >= maxResolved || d.env.Run == nil {
			d.fallback(suggestion)
			continue
		}
		wait.Add(1)
		go func(suggestion *Suggestion) {
			defer wait.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			arguments := []string{"-G", suggestion.entry.Alias}
			if suggestion.ConfigFile != "" {
				arguments = append([]string{"-F", suggestion.ConfigFile}, arguments...)
			}
			resolveCtx, cancel := context.WithTimeout(ctx, resolveTimeout)
			defer cancel()
			stdout, _, code, err := d.env.Run(resolveCtx, "ssh", arguments...)
			if err != nil || code != 0 {
				d.fallback(suggestion)
				return
			}
			d.apply(suggestion, ParseSSHG(stdout))
		}(suggestion)
	}
	wait.Wait()
	for _, suggestion := range d.suggestions {
		if suggestion.entry == nil {
			continue
		}
		if suggestion.ConfigFile != "" {
			d.prepareFileSetup(suggestion)
		}
		target := Target{User: suggestion.User, Host: suggestion.Host, Port: suggestion.Port}
		if _, taken := d.byKey[target.Destination()]; !taken && target.Host != "" {
			d.byKey[target.Destination()] = suggestion
		}
	}
}

func (d *discovery) apply(suggestion *Suggestion, resolved Resolved) {
	suggestion.User = resolved.User
	suggestion.Host = resolved.HostName
	suggestion.Port = resolved.Port
	suggestion.ProxyJump = resolved.ProxyJump
	if suggestion.ProxyJump == "" && resolved.ProxyCommand != "" {
		suggestion.ProxyJump = "ProxyCommand"
	}
	if suggestion.explicitIdentity && len(resolved.IdentityFiles) > 0 {
		suggestion.IdentityFile = expandHome(resolved.IdentityFiles[0], d.env.Home)
	}
}

func (d *discovery) fallback(suggestion *Suggestion) {
	entry := suggestion.entry
	suggestion.User = entry.User
	suggestion.Host = entry.HostName
	if suggestion.Host == "" {
		suggestion.Host = entry.Alias
	}
	if port, ok := parsePort(entry.Port); ok {
		suggestion.Port = port
	}
	if entry.ProxyJump != "" && !strings.EqualFold(entry.ProxyJump, "none") {
		suggestion.ProxyJump = entry.ProxyJump
	}
	if entry.IdentityFile != "" {
		suggestion.IdentityFile = expandHome(entry.IdentityFile, d.env.Home)
	}
}

// prepareFileSetup decides how setup reaches a host of another config file.
// Setup has only a destination and a key, so a jump host cannot be carried.
func (d *discovery) prepareFileSetup(suggestion *Suggestion) {
	if suggestion.ProxyJump != "" {
		suggestion.SetupDestination = ""
		suggestion.SetupBlocked = SetupNeedsJumpHost
		return
	}
	target := Target{User: suggestion.User, Host: suggestion.Host, Port: suggestion.Port}
	if !validHost(target.Host) || (target.User != "" && !validUser(target.User)) {
		suggestion.SetupDestination = ""
		suggestion.SetupBlocked = SetupNeedsJumpHost
		return
	}
	suggestion.SetupDestination = target.Destination()
	suggestion.SetupIdentity = suggestion.IdentityFile
}

// addTarget adds a destination found outside the config files, or adds its
// source to the suggestion that already reaches it.
func (d *discovery) addTarget(target Target, name, source string) *Suggestion {
	if existing := d.match(target); existing != nil {
		existing.addSource(source)
		return existing
	}
	destination := target.Destination()
	if name == "" {
		name = destination
	}
	port := target.Port
	suggestion := d.add(&Suggestion{
		Name: name, Destination: destination, User: target.User, Host: target.Host, Port: port,
		Sources: []string{source}, SetupDestination: destination,
	})
	d.byKey[destination] = suggestion
	return suggestion
}

// match finds the suggestion that reaches target: an alias of ~/.ssh/config
// written alone, or the same user, host and port.
func (d *discovery) match(target Target) *Suggestion {
	if target.User == "" && target.Port == 0 {
		if suggestion := d.byKey[aliasKey(target.Host)]; suggestion != nil {
			return suggestion
		}
		if suggestion := d.byKey[fileAliasKey(target.Host)]; suggestion != nil {
			return suggestion
		}
	}
	if suggestion := d.byKey[target.Destination()]; suggestion != nil {
		return suggestion
	}
	if target.Port == 0 {
		withPort := target
		withPort.Port = 22
		if suggestion := d.byKey[withPort.Destination()]; suggestion != nil {
			return suggestion
		}
	}
	return nil
}

// addLiveSessions marks the servers an ssh session is open to now.
func (d *discovery) addLiveSessions(ctx context.Context) {
	if d.env.Run == nil {
		return
	}
	listCtx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	stdout, _, code, err := d.env.Run(listCtx, "ps", "-A", "-o", "pid=", "-o", "args=")
	if err != nil || code != 0 {
		return
	}
	for _, session := range ParseProcessList(stdout) {
		if session.ConfigFile != "" {
			// Another config file: only an alias that a known file declares is
			// trusted, since the destination means nothing without its file.
			suggestion := d.byKey["file:"+expandHome(session.ConfigFile, d.env.Home)+":"+session.Target.Host]
			if suggestion == nil && session.Target.User == "" && session.Target.Port == 0 {
				suggestion = d.byKey[fileAliasKey(session.Target.Host)]
			}
			if suggestion != nil {
				suggestion.Connected = true
				suggestion.addSource(SourceLive)
			}
			continue
		}
		suggestion := d.addTarget(session.Target, "", SourceLive)
		suggestion.Connected = true
	}
}

// addHistory adds the user@host servers of the shell history, most used first.
func (d *discovery) addHistory() {
	if d.env.ReadFile == nil {
		return
	}
	added := 0
	for _, name := range []string{".zsh_history", ".bash_history"} {
		payload, err := d.env.ReadFile(filepath.Join(d.env.Home, name))
		if err != nil {
			continue
		}
		for _, host := range ParseShellHistory(payload) {
			if added >= maxHistoryHosts {
				return
			}
			before := len(d.suggestions)
			suggestion := d.addTarget(host.Target, "", SourceHistory)
			if len(d.suggestions) > before {
				added++
			}
			if !host.LastUsed.IsZero() && (suggestion.LastUsed == nil || host.LastUsed.After(*suggestion.LastUsed)) {
				last := host.LastUsed
				suggestion.LastUsed = &last
			}
		}
	}
}

// vscodeSettings reads Remote-SSH's settings from the VS Code family of
// editors. The first settings file that names a config file wins.
func (d *discovery) vscodeSettings() VSCodeSettings {
	var merged VSCodeSettings
	if d.env.ReadFile == nil {
		return merged
	}
	seen := map[string]bool{}
	for _, path := range vscodeSettingsPaths(d.env) {
		payload, err := d.env.ReadFile(path)
		if err != nil {
			continue
		}
		settings, err := ParseVSCodeSettings(payload)
		if err != nil {
			continue
		}
		if merged.ConfigFile == "" {
			merged.ConfigFile = settings.ConfigFile
		}
		for _, host := range settings.Hosts {
			if !seen[host] {
				seen[host] = true
				merged.Hosts = append(merged.Hosts, host)
			}
		}
	}
	return merged
}

// vscodeSettingsPaths are the user settings files of VS Code, VS Code
// Insiders, VSCodium and Cursor.
func vscodeSettingsPaths(env Env) []string {
	base := env.ConfigDir
	if env.GOOS == "darwin" {
		base = filepath.Join(env.Home, "Library", "Application Support")
	}
	if base == "" {
		return nil
	}
	var paths []string
	for _, editor := range []string{"Code", "Code - Insiders", "VSCodium", "Cursor"} {
		paths = append(paths, filepath.Join(base, editor, "User", "settings.json"))
	}
	return paths
}

// expandHome turns a leading ~ into the home directory. It returns "" for a
// path that starts with a dash, which ssh would read as an option.
func expandHome(path, home string) string {
	path = strings.TrimSpace(path)
	if strings.HasPrefix(path, "-") {
		return ""
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(home, path[2:])
	}
	return path
}

// ShortenHome writes a path under home as ~/..., for display.
func ShortenHome(path, home string) string {
	if home != "" && strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
}

func sortStrings(values []string) { sort.Strings(values) }

func sortHistory(hosts []HistoryHost) {
	sort.SliceStable(hosts, func(i, j int) bool {
		if hosts[i].Count != hosts[j].Count {
			return hosts[i].Count > hosts[j].Count
		}
		return hosts[i].LastUsed.After(hosts[j].LastUsed)
	})
}
