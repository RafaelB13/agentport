package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rafaelb13/agentport/internal/agents"
	"github.com/rafaelb13/agentport/internal/buildinfo"
	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/control"
	"github.com/rafaelb13/agentport/internal/daemon"
	"github.com/rafaelb13/agentport/internal/harness"
	"github.com/rafaelb13/agentport/internal/i18n"
	"github.com/rafaelb13/agentport/internal/mcpserver"
	"github.com/rafaelb13/agentport/internal/monitor"
	"github.com/rafaelb13/agentport/internal/namedurl"
	"github.com/rafaelb13/agentport/internal/paths"
	"github.com/rafaelb13/agentport/internal/portsproto"
	"github.com/rafaelb13/agentport/internal/release"
	"github.com/rafaelb13/agentport/internal/remote"
	"github.com/rafaelb13/agentport/internal/selfupgrade"
	"github.com/rafaelb13/agentport/internal/setup"
	"github.com/rafaelb13/agentport/internal/standalone"
	"github.com/rafaelb13/agentport/internal/upgrader"
)

const (
	startupTimeout = 3 * time.Second
	remotePortMin  = 32000
	remotePortMax  = 44999
)

type bridgeBootstrap struct {
	ControlToken string `json:"control_token"`
}

func main() {
	i18n.Init()
	arguments := os.Args[1:]
	table := commandTable()
	// ssh runs agentport as SSH_ASKPASS during a setup started from the connect
	// screen, with the prompt as the only argument. A prompt is never a command
	// name, so a command run with the variable inherited still runs as itself.
	if os.Getenv(standalone.AskpassTokenEnv) != "" && len(arguments) == 1 {
		if _, isCommand := findCommand(table, arguments[0]); !isCommand {
			os.Exit(runAskpass(arguments))
		}
	}
	if len(arguments) == 0 {
		printHelp(os.Stdout, table)
		return
	}
	selected, found := findCommand(table, arguments[0])
	if !found {
		fmt.Fprintln(os.Stderr, unknownCommand(arguments[0]))
		os.Exit(2)
	}
	// Asking a command for help never runs it.
	if selected.name != "help" && wantsHelp(arguments[1:]) {
		printCommandHelp(os.Stdout, selected)
		return
	}
	if err := selected.run(arguments[1:]); err != nil {
		var mistake usageError
		if errors.As(err, &mistake) {
			fmt.Fprintln(os.Stderr, mistake)
			os.Exit(2)
		}
		log.Fatal(err)
	}
}

func acquireBridgeLock() (func(), error) {
	dir, err := paths.Dir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create agentport cache directory: %w", err)
	}
	path := filepath.Join(dir, "bridge.lock")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > 30*time.Second {
			_ = os.Remove(path)
			file, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		}
	}
	if err != nil {
		if os.IsExist(err) {
			return nil, errors.New("another agentport bridge operation is already in progress")
		}
		return nil, fmt.Errorf("lock agentport arm operation: %w", err)
	}
	return func() {
		_ = file.Close()
		_ = os.Remove(path)
	}, nil
}

func runMCP() error {
	port, err := strconv.Atoi(os.Getenv("AGENTPORT_BRIDGE_PORT"))
	if err != nil {
		return fmt.Errorf("read AGENTPORT_BRIDGE_PORT: %w", err)
	}
	token := os.Getenv("AGENTPORT_SESSION_TOKEN")
	provider, err := mcpserver.NewHTTPProvider(port, token)
	if err != nil {
		return err
	}
	client, err := mcpserver.NewBridgeClient(port, token, mcpserver.AgentFromEnv())
	if err != nil {
		return err
	}
	// Closing the client when stdio ends unregisters this agent session.
	defer client.Close()
	tools := &mcpserver.PortTools{Bridge: client, ExcludePorts: []int{port}}
	return mcpserver.New(provider, tools).Run(context.Background(), &mcp.StdioTransport{})
}

func runHarness(arguments []string) error {
	if len(arguments) < 2 {
		return errors.New("usage: agentport harness <install|remove> <agy|opencode|pi> --name NAME [--port PORT --token TOKEN]")
	}
	settings := flag.NewFlagSet("harness", flag.ContinueOnError)
	settings.SetOutput(io.Discard)
	name := settings.String("name", "", "agentport MCP entry name")
	port := settings.Int("port", 0, "bridge loopback port")
	token := settings.String("token", "", "bridge session token")
	if err := settings.Parse(arguments[2:]); err != nil {
		return fmt.Errorf("parse harness options: %w", err)
	}
	if *name == "" || settings.NArg() != 0 {
		return errors.New("usage: agentport harness <install|remove> <agy|opencode|pi> --name NAME [--port PORT --token TOKEN]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find home directory: %w", err)
	}
	switch arguments[0] {
	case "install":
		if *port < 1 || *port > 65535 || strings.TrimSpace(*token) == "" {
			return errors.New("harness install requires --port and --token")
		}
		return harness.Install(home, arguments[1], *name, *port, *token)
	case "remove":
		return harness.Remove(home, arguments[1], *name)
	default:
		return fmt.Errorf("unsupported harness action %q; expected install or remove", arguments[0])
	}
}

func runPair(arguments []string) error {
	if len(arguments) < 2 {
		return errors.New("usage: agentport pair <profile> <ssh-destination> [--agent all|codex|claude|gemini|agy|opencode|pi] [--remote-port N] [--skip-agent]")
	}
	settings := flag.NewFlagSet("pair", flag.ContinueOnError)
	settings.SetOutput(io.Discard)
	remotePort := settings.Int("remote-port", remote.DefaultRemotePort, "remote loopback port")
	agent := settings.String("agent", "all", "remote agent: all, codex, claude, gemini, agy, opencode, or pi")
	skipAgent := settings.Bool("skip-agent", false, "do not configure an agent on the server")
	skipCodex := settings.Bool("skip-codex", false, "deprecated alias for --skip-agent")
	if err := settings.Parse(arguments[2:]); err != nil {
		return fmt.Errorf("parse pair options: %w", err)
	}
	explicitPort := false
	settings.Visit(func(f *flag.Flag) { explicitPort = explicitPort || f.Name == "remote-port" })
	port, err := choosePairPort(arguments[0], arguments[1], *remotePort, explicitPort)
	if err != nil {
		return err
	}
	profile, err := pairProfile(arguments[0], arguments[1], port, *agent, *skipAgent || *skipCodex)
	if err != nil {
		return err
	}
	fmt.Println(i18n.T("Paired profile %q. Start it with: agentport companion start %s", profile.Name, profile.Name))
	return nil
}

func runSetup(arguments []string) error {
	options, err := setup.ParseArgs(arguments)
	if err != nil {
		return err
	}
	return newSetupRunner(os.Stdout, os.Stderr).Run(options)
}

// newSetupRunner wires `agentport setup` to the real SSH, profile and process
// steps. stdout receives the progress lines and stderr the install notices; the
// connect screen gives both its job's stream.
func newSetupRunner(stdout, stderr io.Writer) setup.Runner {
	return setup.Runner{
		Stdout:         stdout,
		LoadProfile:    companion.LoadProfile,
		EnsureIdentity: remote.EnsureSetupSSHIdentity,
		ReleaseTag:     setup.ReleaseTag,
		Install: func(destination, identityFile, tag string) error {
			_, err := remote.InstallVerified(context.Background(), destination, identityFile, tag, stderr)
			return err
		},
		CompanionRunning: func(name string) bool {
			state, err := companion.LoadRuntime(name)
			return err == nil && companion.RuntimeHealthy(state)
		},
		StopCompanion: stopCompanion,
		ChoosePort:    chooseRemotePort,
		Pair: func(name, destination string, remotePort int, agent string, skipAgent bool, identityFile string) (companion.Profile, error) {
			return pairProfileTo(stdout, name, destination, remotePort, agent, skipAgent, identityFile)
		},
		StartCompanion: func(name string) error { return startCompanion(name, false) },
	}
}

func runConnect(arguments []string) error {
	if len(arguments) < 1 {
		return errors.New("usage: agentport connect <profile> [--agent all|codex|claude|gemini|agy|opencode|pi]")
	}
	settings := flag.NewFlagSet("connect", flag.ContinueOnError)
	settings.SetOutput(io.Discard)
	agent := settings.String("agent", "all", "remote agent: all, codex, claude, gemini, agy, opencode, or pi")
	if err := settings.Parse(arguments[1:]); err != nil {
		return fmt.Errorf("parse connect options: %w", err)
	}
	if settings.NArg() != 0 {
		return errors.New("usage: agentport connect <profile> [--agent all|codex|claude|gemini|agy|opencode|pi]")
	}
	profile, err := companion.LoadProfile(arguments[0])
	if err != nil {
		return err
	}
	adapters, err := agents.Configure(profile, *agent)
	if err != nil {
		return err
	}
	fmt.Println(i18n.T("Connected %s to profile %q.", agents.Display(adapters), profile.Name))
	return nil
}

func runUninstall(arguments []string) error {
	if len(arguments) < 1 {
		return errors.New("usage: agentport uninstall <profile> --agent <codex|claude|gemini|agy|opencode|pi>")
	}
	settings := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	settings.SetOutput(io.Discard)
	agent := settings.String("agent", "", "remote agent: codex, claude, gemini, agy, opencode, or pi")
	if err := settings.Parse(arguments[1:]); err != nil {
		return fmt.Errorf("parse uninstall options: %w", err)
	}
	if *agent == "" || settings.NArg() != 0 {
		return errors.New("usage: agentport uninstall <profile> --agent <codex|claude|gemini|agy|opencode|pi>")
	}
	profile, err := companion.LoadProfile(arguments[0])
	if err != nil {
		return err
	}
	adapter, err := agents.Resolve(*agent)
	if err != nil {
		return err
	}
	if err := remote.LoginForProfile(profile, adapter.RemoveArguments("agentport-"+profile.Name)...).Run(); err != nil {
		return fmt.Errorf("remove agentport MCP from %s on %s: %w", adapter.DisplayName, profile.Destination, err)
	}
	fmt.Println(i18n.T("Removed the agentport MCP entry from %s for profile %q. The harness remains installed.", adapter.DisplayName, profile.Name))
	return nil
}

func pairProfile(name, destination string, remotePort int, agent string, skipAgent bool) (companion.Profile, error) {
	return pairProfileWithIdentity(name, destination, remotePort, agent, skipAgent, "")
}

func pairProfileWithIdentity(name, destination string, remotePort int, agent string, skipAgent bool, identityFile string) (companion.Profile, error) {
	return pairProfileTo(os.Stdout, name, destination, remotePort, agent, skipAgent, identityFile)
}

// pairProfileTo pairs a profile and prints its progress to stdout.
func pairProfileTo(stdout io.Writer, name, destination string, remotePort int, agent string, skipAgent bool, identityFile string) (companion.Profile, error) {
	token, err := randomToken(32)
	if err != nil {
		return companion.Profile{}, err
	}
	profile := companion.Profile{
		Name: name, Destination: destination, RemotePort: remotePort,
		Token: token, SSHIdentityFile: identityFile, CreatedAt: time.Now().UTC(),
		Agent: agent,
	}
	if skipAgent {
		profile.Agent = companion.AgentNone
	}
	if err := profile.Validate(); err != nil {
		return companion.Profile{}, err
	}
	if !skipAgent {
		adapters, err := agents.Configure(profile, agent)
		if err != nil {
			return companion.Profile{}, err
		}
		fmt.Fprintln(stdout, i18n.T("Configured %s on %s.", agents.Display(adapters), profile.Destination))
	}
	if err := companion.SaveProfile(profile); err != nil {
		return companion.Profile{}, err
	}
	return profile, nil
}

func runCompanion(arguments []string) error {
	if len(arguments) > 0 && arguments[0] == "autostart" {
		return runAutostart(arguments[1:], os.Stdout)
	}
	if len(arguments) == 2 && arguments[0] == "ensure" {
		return ensureCompanion(arguments[1], os.Stdout, startCompanion)
	}
	if len(arguments) < 2 || len(arguments) > 4 {
		return errors.New("usage: agentport companion <start|stop|status|open|view|run|ensure> <profile> [--verbose] | agentport companion autostart <enable|disable|status> <profile>")
	}
	verbose := false
	if len(arguments) == 3 && arguments[2] == "--verbose" && (arguments[0] == "start" || arguments[0] == "run" || arguments[0] == "serve") {
		verbose = true
	}
	if len(arguments) == 4 {
		return errors.New("unknown Companion option; expected --verbose")
	}
	switch arguments[0] {
	case "start":
		return startCompanion(arguments[1], verbose)
	case "stop":
		return stopCompanion(arguments[1])
	case "status":
		return printCompanionStatus(arguments[1])
	case "open", "view":
		return openCompanionView(arguments[1])
	case "run", "serve":
		if verbose {
			os.Setenv("AGENTPORT_LOG_LEVEL", "debug")
		}
		return runCompanionService(arguments[1], arguments[0] == "run")
	default:
		return errors.New("usage: agentport companion <start|stop|status|open|view|run|ensure> <profile>")
	}
}

func startCompanion(name string, verbose bool) error {
	if _, err := companion.LoadProfile(name); err != nil {
		return err
	}
	if state, err := companion.LoadRuntime(name); err == nil && companion.RuntimeHealthy(state) {
		return fmt.Errorf("Companion %q is already running; use `agentport companion open %s`", name, name)
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate agentport executable: %w", err)
	}
	command := exec.Command(executable, "companion", "serve", name)
	if verbose {
		command.Env = append(os.Environ(), "AGENTPORT_LOG_LEVEL=debug")
	}
	if err := startDetached(command); err != nil {
		return fmt.Errorf("start Companion: %w", err)
	}
	pid := command.Process.Pid
	deadline := time.Now().Add(startupTimeout)
	for time.Now().Before(deadline) {
		state, err := companion.LoadRuntime(name)
		if err == nil && state.PID == pid && companion.RuntimeHealthy(state) {
			_ = command.Process.Release()
			fmt.Println(i18n.T("Companion %q started. Open: agentport companion open %s", name, name))
			fmt.Println(i18n.T("Logs: %s", companionLogPath(name)))
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = command.Process.Kill()
	_, _ = command.Process.Wait()
	return errors.New("Companion did not start within the expected time")
}

func companionLogPath(name string) string {
	path, err := paths.Dir("logs", name+".log")
	if err != nil {
		return filepath.Join("~", ".cache", "agentport", "logs", name+".log")
	}
	return path
}

func runLogs(arguments []string) error {
	if len(arguments) < 1 {
		return errors.New("usage: agentport logs <profile> [--export PATH]")
	}
	settings := flag.NewFlagSet("logs", flag.ContinueOnError)
	settings.SetOutput(io.Discard)
	exportPath := settings.String("export", "", "copy the complete log to this file")
	if err := settings.Parse(arguments[1:]); err != nil {
		return fmt.Errorf("parse logs options: %w", err)
	}
	if settings.NArg() != 0 {
		return errors.New("usage: agentport logs <profile> [--export PATH]")
	}
	if err := companion.RequireLog(arguments[0]); err != nil {
		return err
	}
	logger, err := companion.NewLogger(arguments[0])
	if err != nil {
		return err
	}
	defer logger.Close()
	if *exportPath != "" {
		if err := logger.Export(*exportPath); err != nil {
			return err
		}
		fmt.Println(i18n.T("Log exported to %s", *exportPath))
		return nil
	}
	fmt.Println(logger.Path())
	return nil
}

// runUpgrade updates every configured server, then atomically replaces the
// executable that launched this command. A remote failure is reported after
// every profile has been attempted and does not discard a verified local
// upgrade.
func runUpgrade(arguments []string) error {
	if len(arguments) != 0 {
		return errors.New("usage: agentport upgrade")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner := upgradeRunner()
	// Homebrew owns the files of its keg: this process must not replace them. The
	// saved servers are still updated to this binary's version. If the check
	// itself fails, the normal upgrade runs.
	if executable, err := os.Executable(); err == nil {
		if brew, err := selfupgrade.InstalledWithHomebrew(executable, os.Getenv); err == nil && brew {
			return runner.RunHomebrew(ctx)
		}
	}
	return runner.Run(ctx)
}

// upgradeRunner wires the upgrade to the real release, SSH and process steps.
func upgradeRunner() selfupgrade.Runner {
	checker := release.NewChecker()
	return selfupgrade.Runner{
		GOOS:           runtime.GOOS,
		Stdout:         os.Stdout,
		Stderr:         os.Stderr,
		CurrentVersion: buildinfo.Version,
		LatestTag:      checker.FetchLatest,
		Executable:     os.Executable,
		Prepare: func(ctx context.Context, tag, executable string) (upgrader.StagedBinary, error) {
			return upgrader.Prepare(ctx, upgrader.Options{Version: tag, Executable: executable, SkipAttestation: os.Getenv(upgrader.SkipAttestationEnv) == "1"})
		},
		Profiles:         companion.ListProfiles,
		ActiveCompanions: activeCompanions,
		InstallRemote: func(profile companion.Profile, tag string) (bool, error) {
			return remote.InstallVerified(context.Background(), profile.Destination, profile.SSHIdentityFile, tag, os.Stderr)
		},
		StopCompanions:           stopCompanions,
		RestartCompanions:        restartCompanions,
		Replace:                  os.Rename,
		LaunchWindowsReplacement: launchWindowsReplacement,
	}
}

func activeCompanions(profiles []companion.Profile) ([]string, error) {
	active := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		state, err := companion.LoadRuntime(profile.Name)
		if err == nil && companion.RuntimeHealthy(state) {
			active = append(active, profile.Name)
		}
	}
	return active, nil
}

func stopCompanions(names []string) error {
	var failures []string
	for _, name := range names {
		state, err := companion.LoadRuntime(name)
		if err != nil || !companion.RuntimeHealthy(state) {
			continue
		}
		if _, err := stopCompanionProcess(state); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
		}
	}
	if len(failures) != 0 {
		return fmt.Errorf("stop active Companion(s): %s", strings.Join(failures, "; "))
	}
	return nil
}

func restartCompanions(names []string) error {
	var failures []string
	for _, name := range names {
		if err := startCompanion(name, false); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
		}
	}
	if len(failures) != 0 {
		return fmt.Errorf("restart Companion(s): %s", strings.Join(failures, "; "))
	}
	return nil
}

// launchWindowsReplacement delegates the locked .exe replacement to a fresh
// PowerShell process. It waits for this upgrade process to exit, swaps the
// verified staged executable, starts only the previously active Companions,
// then removes its own script.
func launchWindowsReplacement(staged upgrader.StagedBinary, companions []string) error {
	script, err := os.CreateTemp(filepath.Dir(staged.Target), ".agentport-upgrade-*.ps1")
	if err != nil {
		return fmt.Errorf("create Windows upgrade helper: %w", err)
	}
	scriptPath := script.Name()
	profiles, err := json.Marshal(companions)
	if err == nil {
		_, err = script.WriteString(windowsReplacementScript())
	}
	if closeErr := script.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(scriptPath)
		return fmt.Errorf("write Windows upgrade helper: %w", err)
	}
	command := windowsReplacementCommand(scriptPath, staged, string(profiles), os.Getpid())
	if err := command.Start(); err != nil {
		_ = os.Remove(scriptPath)
		return fmt.Errorf("start Windows upgrade helper: %w", err)
	}
	return command.Process.Release()
}

func windowsReplacementCommand(scriptPath string, staged upgrader.StagedBinary, profiles string, processID int) *exec.Cmd {
	return exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scriptPath, "-ProcessId", strconv.Itoa(processID), "-Source", staged.Path, "-Target", staged.Target, "-Profiles", profiles)
}

func windowsReplacementScript() string {
	return "param([int]$ProcessId,[string]$Source,[string]$Target,[string]$Profiles)\n" +
		"$ErrorActionPreference = 'Stop'\n" +
		"Wait-Process -Id $ProcessId\n" +
		"Move-Item -Force -LiteralPath $Source -Destination $Target\n" +
		"$profiles = ConvertFrom-Json $Profiles\n" +
		"foreach ($profile in @($profiles)) { Start-Process -WindowStyle Hidden -FilePath $Target -ArgumentList @('companion','serve',$profile) }\n" +
		"Remove-Item -Force -LiteralPath $PSCommandPath\n"
}

// Time limits of stopping a process. A Companion that is asked to stop closes
// its tunnel and its state within the first; after that it is killed.
const (
	companionStopTimeout = 8 * time.Second
	companionKillTimeout = 3 * time.Second
	stopPollInterval     = 100 * time.Millisecond
)

// companionStopper stops one Companion process: a stop request, a wait for the
// health check to fail, then a kill and a second wait. The hooks are fields so
// the escalation can be tested without real processes.
type companionStopper struct {
	request   func() error
	running   func() bool
	kill      func() error
	grace     time.Duration
	forceWait time.Duration
	poll      time.Duration
}

// stop reports whether the Companion had to be killed.
func (s companionStopper) stop() (bool, error) {
	requestErr := s.request()
	grace := s.grace
	if requestErr != nil {
		// A Companion that refuses the request will not stop by waiting.
		grace = 0
	}
	if s.waitStopped(grace) {
		return false, nil
	}
	if err := s.kill(); err != nil {
		return false, fmt.Errorf("kill the Companion after it did not stop: %w", err)
	}
	if s.waitStopped(s.forceWait) {
		return true, nil
	}
	return true, errors.New("the Companion is still running after it was killed")
}

func (s companionStopper) waitStopped(limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		if !s.running() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(s.poll)
	}
}

// stopCompanionProcess stops a running Companion and reports whether it had to be
// killed. A killed process cannot remove its runtime state, so this does.
func stopCompanionProcess(state companion.RuntimeState) (bool, error) {
	forced, err := companionStopper{
		request:   func() error { return companion.StopRuntime(state) },
		running:   func() bool { return companion.RuntimeHealthy(state) },
		kill:      func() error { return killProcess(state.PID) },
		grace:     companionStopTimeout,
		forceWait: companionKillTimeout,
		poll:      stopPollInterval,
	}.stop()
	companion.RemoveRuntime(state)
	return forced, err
}

func killProcess(pid int) error {
	if pid <= 0 {
		return errors.New("the process id is unknown")
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Kill()
}

func stopCompanion(name string) error {
	state, err := companion.LoadRuntime(name)
	if err != nil || !companion.RuntimeHealthy(state) {
		return fmt.Errorf("Companion %q is not running", name)
	}
	forced, err := stopCompanionProcess(state)
	if err != nil {
		return fmt.Errorf("stop Companion %q: %w", name, err)
	}
	if forced {
		fmt.Println(i18n.T("Companion %q did not stop in time and was killed.", name))
	} else {
		fmt.Println(i18n.T("Companion %q stopped.", name))
	}
	return nil
}

func printCompanionStatus(name string) error {
	state, err := companion.LoadRuntime(name)
	if err != nil || !companion.RuntimeHealthy(state) {
		return fmt.Errorf("Companion %q is not running", name)
	}
	payload, err := companion.FetchRuntimeStatus(state)
	if err != nil {
		return fmt.Errorf("get Companion status: %w", err)
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, payload, "", "  "); err != nil {
		return err
	}
	fmt.Println(formatted.String())
	return nil
}

func openCompanionView(name string) error {
	state, err := companion.LoadRuntime(name)
	if err != nil || !companion.RuntimeHealthy(state) {
		return fmt.Errorf("Companion %q is not running", name)
	}
	if err := companion.OpenURL(companion.ViewURL(state)); err != nil {
		return fmt.Errorf("open Companion view: %w", err)
	}
	return nil
}

// ensureCompanion starts the Companion of profile in the background when it is
// not running. It is a no-op otherwise, so a login item or a shell hook can call it.
func ensureCompanion(name string, stdout io.Writer, start func(name string, verbose bool) error) error {
	if _, err := companion.LoadProfile(name); err != nil {
		return err
	}
	if state, err := companion.LoadRuntime(name); err == nil && companion.RuntimeHealthy(state) {
		fmt.Fprintln(stdout, i18n.T("Companion %q is already running.", name))
		return nil
	}
	// start prints where the Companion runs and where its log is.
	return start(name, false)
}

type companionDashboardStatus struct {
	Profile     string                 `json:"profile"`
	Destination string                 `json:"destination"`
	Version     string                 `json:"version"`
	StartedAt   time.Time              `json:"started_at"`
	Tunnel      companion.TunnelStatus `json:"tunnel"`
	Release     release.Status         `json:"release"`
	Named       companion.NamedStatus  `json:"named"`
	// DesktopNotifications says whether the Companion can show system
	// notifications here; without them the panel notifies in the browser.
	DesktopNotifications bool `json:"desktop_notifications"`
}

func runCompanionService(name string, announce bool) error {
	profile, err := companion.LoadProfile(name)
	if err != nil {
		return err
	}
	// A login service must not start a second Companion for a profile that is
	// already running: they would fight over the state file and the tunnel. The
	// check and the claim (the runtime state written by StartControl) happen under
	// a start lock, so two starts at the same moment cannot both pass the check.
	releaseStart, err := acquireProfileStartLock(name, profileStartWait, profileStartStale)
	if err != nil {
		return err
	}
	startReleased := false
	defer func() {
		if !startReleased {
			releaseStart()
		}
	}()
	if state, err := companion.LoadRuntime(name); err == nil && companion.RuntimeHealthy(state) {
		if announce {
			return fmt.Errorf("Companion %q is already running; use `agentport companion open %s`", name, name)
		}
		return nil
	}
	logger, err := companion.NewLogger(name)
	if err != nil {
		return err
	}
	defer logger.Close()
	logger.Info("Companion starting: profile=%s destination=%s", profile.Name, profile.Destination)
	unlock, err := acquireBridgeLock()
	if err != nil {
		logger.Error("bridge unavailable: %v", err)
		return err
	}
	state, started, err := ensureBridge()
	unlock()
	if err != nil {
		return err
	}
	if started {
		defer shutdownBridgeIfUnused(state, name)
	}
	payload, err := json.Marshal(struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}{ID: "companion:" + profile.Name, Token: profile.Token})
	if err != nil {
		return err
	}
	if err := control.Post(state, "/v1/control/persistent-session", payload, nil); err != nil {
		return fmt.Errorf("register companion session: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serviceStartedAt := time.Now().UTC()
	var releaseMu sync.RWMutex
	releaseState := release.Status{CurrentVersion: buildinfo.Version}
	if err := control.PublishReleaseStatus(state, releaseState); err != nil {
		logger.Error("publish initial release status: %v", err)
	}
	var tunnelMu sync.RWMutex
	tunnel := companion.TunnelStatus{UpdatedAt: time.Now().UTC()}
	stop := make(chan struct{}, 1)
	portErrors := func(err error) { logger.Error("ports: %v", err) }
	panelSettings := func() companion.PanelSettings {
		settings, err := companion.LoadPanelSettings(profile.Name)
		if err != nil {
			portErrors(err)
			return companion.DefaultPanelSettings()
		}
		return settings
	}
	// Named addresses: the bridge's proxy serves http://<name>.<profile>.localhost
	// for each forward; this keeps its routes in step with the forwards.
	named := &companion.NamedAddresses{
		Profile: profile.Name, Client: control.Routes{State: state}, Settings: panelSettings,
		OnError: func(err error) { logger.Error("%v", err) },
	}
	portManager, err := companion.NewPortManagerWith(profile, companion.PortManagerOptions{OnError: portErrors, NamedURL: named.URL})
	if err != nil {
		logger.Error("start port manager: %v", err)
		return fmt.Errorf("start port manager: %w", err)
	}
	named.Store = portManager.Store
	desktopNotifier := monitor.DesktopNotifier()
	controlServer, err := companion.StartControlWith(companion.ControlOptions{
		Profile: profile.Name,
		Status: func() any {
			tunnelMu.RLock()
			currentTunnel := tunnel
			tunnelMu.RUnlock()
			return companionDashboardStatus{
				Profile: profile.Name, Destination: profile.Destination, Version: buildinfo.Version, StartedAt: serviceStartedAt,
				Tunnel: currentTunnel, DesktopNotifications: desktopNotifier.Available(), Release: func() release.Status {
					releaseMu.RLock()
					defer releaseMu.RUnlock()
					return releaseState
				}(),
				Named: named.Status(),
			}
		},
		Stop: func() {
			select {
			case stop <- struct{}{}:
			default:
			}
		},
		Ports:         portManager.Handler,
		ConnectScreen: ensureConnectScreen,
		SetSettings: func(settings companion.PanelSettings) error {
			if err := companion.SavePanelSettings(profile.Name, settings); err != nil {
				return err
			}
			named.Kick()
			return nil
		},
		Named: named.Status,
		SetProxyPort: func(port int) error {
			if err := companion.SaveProxySettings(companion.ProxySettings{FallbackPort: port}); err != nil {
				return err
			}
			if _, err := control.RebindProxy(state, namedurl.PreferredPort, port); err != nil {
				logger.Error("move the named-address proxy: %v", err)
				return err
			}
			named.Kick()
			return nil
		},
	})
	if err != nil {
		logger.Error("start Companion control server: %v", err)
		return fmt.Errorf("start Companion control server: %w", err)
	}
	// The bridge relays /v1/sessions and /v1/forwards to this Companion's port API.
	upstreamPayload, err := json.Marshal(struct {
		ID      string `json:"id"`
		Address string `json:"address"`
		Token   string `json:"token"`
	}{ID: "companion:" + profile.Name, Address: controlServer.State.Address, Token: controlServer.State.ControlToken})
	if err != nil {
		return err
	}
	if err := control.Post(state, "/v1/control/upstream", upstreamPayload, nil); err != nil {
		logger.Error("register port API with the bridge: %v", err)
	}
	// A new request opens the panel when no tab is connected, as the profile's settings say.
	autoOpen := &companion.AutoOpen{
		URL:      func() string { return companion.ViewURL(controlServer.State) },
		Settings: panelSettings,
		Clients:  controlServer.PanelClients,
		Open:     companion.OpenURL,
		Notify:   desktopNotifier.Notify,
		OnError:  portErrors,
	}
	portManager.Store.SetOnPending(autoOpen.OnPending)
	portManager.Start(ctx)
	// The monitor checks the service behind each open forward and notifies when
	// one goes down or comes back, also with the panel closed.
	healthMonitor := monitor.New(monitor.Options{
		Targets: portManager.MonitorTargets,
		TunnelUp: func() bool {
			tunnelMu.RLock()
			defer tunnelMu.RUnlock()
			return tunnel.Connected
		},
		Publish:       func(remote, local int, h portsproto.ForwardHealth) { portManager.Store.SetHealth(remote, local, h) },
		Notify:        desktopNotifier.Notify,
		NotifyEnabled: func() bool { return autoOpen.Settings().Notify },
		OnError:       portErrors,
		Jitter:        monitor.DefaultJitter,
	})
	go healthMonitor.Run(ctx)
	namedDone := make(chan struct{})
	go func() {
		named.Run(ctx)
		close(namedDone)
	}()
	// On the way out the routes are removed from the bridge; the bridge also
	// drops them by itself when they are not refreshed.
	defer func() {
		cancel()
		select {
		case <-namedDone:
		case <-time.After(3 * time.Second):
		}
	}()
	// The runtime state is written: a later start sees this Companion as running.
	startReleased = true
	releaseStart()
	defer controlServer.Close()
	go watchReleaseStatus(ctx, state, logger, func(next release.Status) {
		releaseMu.Lock()
		releaseState = next
		releaseMu.Unlock()
	})
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	errors := make(chan error, 2)
	go func() {
		errors <- companion.RunTunnelHealing(ctx, profile, control.Port(state), func(status companion.TunnelStatus) {
			tunnelMu.Lock()
			tunnel = status
			tunnelMu.Unlock()
		}, logger, func() { portManager.OnConnected(ctx, portErrors) }, healRemotePort)
	}()
	if announce {
		fmt.Println(i18n.T("Companion %q is running.", profile.Name))
	}
	runErr := waitTunnelStop(signals, stop, errors, cancel)
	if runErr != nil {
		logger.Error("Companion stopped with error: %v", runErr)
	} else {
		logger.Info("Companion stopped")
	}
	return runErr
}

// runBridgeCommand serves `agentport bridge` and `agentport bridge stop [--force]`.
func runBridgeCommand(arguments []string) error {
	switch {
	case len(arguments) == 0:
		return runBridge()
	case arguments[0] == "stop" && len(arguments) == 1:
		return runBridgeStop(false)
	case arguments[0] == "stop" && len(arguments) == 2 && arguments[1] == "--force":
		return runBridgeStop(true)
	default:
		return errors.New("usage: agentport bridge | agentport bridge stop [--force]")
	}
}

// waitTunnelStop blocks until a signal, a control stop or the tunnel ending on its
// own, then cancels the tunnel and returns its error. The tunnel is the only
// sender on tunnel, so it is read at most once: a second read would block forever.
func waitTunnelStop(signals <-chan os.Signal, stop <-chan struct{}, tunnel <-chan error, cancel context.CancelFunc) error {
	select {
	case <-signals:
	case <-stop:
	case err := <-tunnel:
		cancel()
		return err
	}
	cancel()
	return <-tunnel
}

func runBridge() error {
	var bootstrap bridgeBootstrap
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 64*1024)).Decode(&bootstrap); err != nil {
		return fmt.Errorf("read bridge bootstrap: %w", err)
	}
	if bootstrap.ControlToken == "" {
		return errors.New("bridge bootstrap did not include a control token")
	}
	proxySettings, err := companion.LoadProxySettings()
	if err != nil {
		proxySettings = companion.DefaultProxySettings()
	}
	d, err := daemon.StartWith(daemon.Options{
		ControlToken: bootstrap.ControlToken,
		Proxy:        &daemon.ProxyConfig{Preferred: namedurl.PreferredPort, Fallback: proxySettings.FallbackPort},
	})
	if err != nil {
		return fmt.Errorf("start local bridge: %w", err)
	}
	defer d.Close()
	if logger, logErr := companion.NewLogger("bridge"); logErr == nil {
		defer logger.Close()
		d.Bridge.SetLogger(logger)
		logger.Info("bridge started: pid=%d", os.Getpid())
		if status := d.Proxy.Status(); status.Running {
			logger.Info("named-address proxy on port %d: %s", status.Port, strings.Join(status.Addresses, ", "))
		} else {
			logger.Error("named-address proxy not running: %s", status.Error)
		}
		defer logger.Info("bridge stopped")
	} else {
		fmt.Fprintf(os.Stderr, "bridge logging disabled: %v\n", logErr)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	select {
	case <-signals:
	case <-d.Done():
	}
	return nil
}

// runBridgeStop asks the bridge to stop. It refuses while a Companion uses the
// bridge, unless force is set, because that Companion would lose its port API.
func runBridgeStop(force bool) error {
	state, err := daemon.LoadState()
	if err != nil || !control.Healthy(state) {
		return errors.New("bridge is not running")
	}
	if !force {
		profiles, err := companion.ListProfiles()
		if err != nil {
			return fmt.Errorf("list Companion profiles: %w", err)
		}
		if active, _ := activeCompanions(profiles); len(active) != 0 {
			return fmt.Errorf("Companion(s) %s still use the bridge; stop them first, or run `agentport bridge stop --force`", strings.Join(active, ", "))
		}
	}
	if err := stopBridgeProcess(state); err != nil {
		return fmt.Errorf("stop bridge: %w", err)
	}
	fmt.Println(i18n.T("bridge stopped"))
	return nil
}

// stopBridgeProcess asks the bridge to shut down and kills it when it does not
// stop in time.
func stopBridgeProcess(state daemon.State) error {
	_, err := companionStopper{
		request:   func() error { return control.Shutdown(state) },
		running:   func() bool { return control.Healthy(state) },
		kill:      func() error { return killProcess(state.PID) },
		grace:     companionStopTimeout,
		forceWait: companionKillTimeout,
		poll:      stopPollInterval,
	}.stop()
	return err
}

// shutdownBridgeIfUnused stops the bridge that a Companion started, once no other
// Companion is running. A bridge that another process started is left alone.
func shutdownBridgeIfUnused(state daemon.State, name string) {
	profiles, err := companion.ListProfiles()
	if err != nil {
		return
	}
	active, _ := activeCompanions(profiles)
	for _, other := range active {
		if other != name {
			return
		}
	}
	_ = stopBridgeProcess(state)
}

func runDoctor() error {
	state, err := daemon.LoadState()
	if err != nil || !control.Healthy(state) {
		return errors.New("bridge: unavailable (start the Companion with `agentport companion start <profile>`)")
	}
	fmt.Println(i18n.T("bridge: healthy at %s (PID %d)", state.Address, state.PID))
	if info, err := control.ProxyInfo(state); err == nil {
		if info.Status.Running {
			fmt.Println(i18n.T("named addresses: http://<name>.<profile>.localhost%s (%s)", portSuffix(info.Status.Port), strings.Join(info.Status.Addresses, ", ")))
		} else {
			fmt.Println(i18n.T("named addresses: not available (%s)", info.Status.Error))
		}
	}
	return nil
}

// portSuffix is ":port" unless the port is 80, which URLs leave out.
func portSuffix(port int) string {
	if port == 80 || port == 0 {
		return ""
	}
	return ":" + strconv.Itoa(port)
}

func ensureBridge() (daemon.State, bool, error) {
	state, err := daemon.LoadState()
	if err == nil && control.Healthy(state) {
		return state, false, nil
	}
	state, err = startBridge()
	return state, true, err
}

func startBridge() (daemon.State, error) {
	token, err := randomToken(32)
	if err != nil {
		return daemon.State{}, err
	}
	payload, err := json.Marshal(bridgeBootstrap{ControlToken: token})
	if err != nil {
		return daemon.State{}, fmt.Errorf("encode bridge bootstrap: %w", err)
	}
	executable, err := os.Executable()
	if err != nil {
		return daemon.State{}, fmt.Errorf("locate agentport executable: %w", err)
	}
	command := exec.Command(executable, "bridge")
	command.Stdin = bytes.NewReader(payload)
	if err := startDetached(command); err != nil {
		return daemon.State{}, fmt.Errorf("start local bridge process: %w", err)
	}
	pid := command.Process.Pid
	deadline := time.Now().Add(startupTimeout)
	for time.Now().Before(deadline) {
		state, err := daemon.LoadState()
		if err == nil && state.PID == pid && control.Healthy(state) {
			_ = command.Process.Release()
			return state, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = command.Process.Kill()
	_, _ = command.Process.Wait()
	return daemon.State{}, errors.New("local bridge did not start within the expected time")
}

// watchReleaseStatus checks once after Companion startup and then relies on
// the shared disk cache to avoid repeated GitHub calls from other Companions.
func watchReleaseStatus(ctx context.Context, state daemon.State, logger *companion.Logger, set func(release.Status)) {
	checker := release.NewChecker()
	refresh := func() {
		status, err := checker.Current(ctx)
		if err != nil {
			logger.Error("release check failed: %v", err)
		}
		set(status)
		if err := control.PublishReleaseStatus(state, status); err != nil {
			logger.Error("publish release status: %v", err)
		}
	}
	refresh()
	ticker := time.NewTicker(release.CacheTTL)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}

func randomToken(size int) (string, error) {
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate secure random value: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func randomPort() (int, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(remotePortMax-remotePortMin+1))
	if err != nil {
		return 0, fmt.Errorf("choose remote SSH port: %w", err)
	}
	return remotePortMin + int(value.Int64()), nil
}

// How long a start waits for another start of the same profile, and how old a
// start lock must be before it is taken for a leftover of a crashed start.
const (
	profileStartWait  = 25 * time.Second
	profileStartStale = 20 * time.Second
)

// acquireProfileStartLock serialises the starts of one profile. It is held only
// while a Companion decides whether to start and writes its runtime state, so a
// waiting start gets the lock as soon as the first one has either claimed the
// profile or given up.
func acquireProfileStartLock(name string, wait, stale time.Duration) (func(), error) {
	directory, err := paths.Dir("companions")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("create agentport cache directory: %w", err)
	}
	path := filepath.Join(directory, name+".start.lock")
	deadline := time.Now().Add(wait)
	for {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			return func() {
				_ = file.Close()
				_ = os.Remove(path)
			}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("lock the start of Companion %q: %w", name, err)
		}
		// A leftover of a crashed start is taken over. Where the file cannot be
		// removed (Windows keeps a file that a live process still has open), fall
		// through to the deadline instead of retrying without end.
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > stale {
			if os.Remove(path) == nil {
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another start of Companion %q is in progress", name)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
