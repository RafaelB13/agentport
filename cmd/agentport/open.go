package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/rafaelb13/agentport/internal/buildinfo"
	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/connect"
	"github.com/rafaelb13/agentport/internal/i18n"
	"github.com/rafaelb13/agentport/internal/paths"
	"github.com/rafaelb13/agentport/internal/remote"
	"github.com/rafaelb13/agentport/internal/setup"
	"github.com/rafaelb13/agentport/internal/standalone"
)

const openUsage = "usage: agentport open [profile]"

// runOpen serves `agentport open`: without a profile it opens the connect
// screen; with one, the panel of that profile's running Companion.
func runOpen(arguments []string) error {
	switch {
	case len(arguments) == 0:
		url, err := ensureConnectScreen()
		if err != nil {
			return err
		}
		if err := companion.OpenURL(url); err != nil {
			fmt.Println(i18n.T("Open this address in your browser: %s", url))
			return nil
		}
		fmt.Println(i18n.T("The connect screen is open in your browser."))
		return nil
	case len(arguments) == 1 && arguments[0] == "--serve":
		return runConnectScreen()
	case len(arguments) == 1 && connect.ValidProfileName(arguments[0]):
		return openCompanionView(arguments[0])
	default:
		return usageError{openUsage}
	}
}

// ensureConnectScreen returns the address of the connect screen, starting it
// in the background when it is not running. There is one per user: a second
// `agentport open`, or "Connect to a server" in a Companion's panel, reuses it.
func ensureConnectScreen() (string, error) {
	if state, err := standalone.LoadState(); err == nil && standalone.Healthy(state) {
		return standalone.ViewURL(state), nil
	}
	release, err := acquireConnectScreenLock()
	if err != nil {
		return "", err
	}
	defer release()
	// Another start may have finished while this one waited for the lock.
	if state, err := standalone.LoadState(); err == nil && standalone.Healthy(state) {
		return standalone.ViewURL(state), nil
	}
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate agentport executable: %w", err)
	}
	command := exec.Command(executable, "open", "--serve")
	if err := startDetached(command); err != nil {
		return "", fmt.Errorf("start the connect screen: %w", err)
	}
	pid := command.Process.Pid
	deadline := time.Now().Add(startupTimeout)
	for time.Now().Before(deadline) {
		state, err := standalone.LoadState()
		if err == nil && state.PID == pid && standalone.Healthy(state) {
			_ = command.Process.Release()
			return standalone.ViewURL(state), nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = command.Process.Kill()
	_, _ = command.Process.Wait()
	return "", errors.New("the connect screen did not start within the expected time")
}

// acquireConnectScreenLock keeps two starts from launching two servers.
func acquireConnectScreenLock() (func(), error) {
	directory, err := paths.Dir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create agentport cache directory: %w", err)
	}
	path := filepath.Join(directory, "standalone.lock")
	deadline := time.Now().Add(2 * startupTimeout)
	for {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return func() {
				_ = file.Close()
				_ = os.Remove(path)
			}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("lock the connect screen start: %w", err)
		}
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > 30*time.Second {
			if os.Remove(path) == nil {
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, errors.New("another start of the connect screen is in progress")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// runConnectScreen serves the connect screen in the foreground until it is
// stopped, idle or interrupted.
func runConnectScreen() error {
	server, err := standalone.Start(connectScreenHooks())
	if err != nil {
		return fmt.Errorf("start the connect screen: %w", err)
	}
	defer server.Close()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	select {
	case <-signals:
	case <-server.Done():
	}
	return nil
}

// connectScreenHooks wires the connect screen to this machine: discovery reads
// local files and runs `ssh -G` and `ps`; a test runs one BatchMode ssh; a
// setup is `agentport setup`.
func connectScreenHooks() standalone.Hooks {
	return standalone.Hooks{
		Version: buildinfo.Version,
		Discover: func(ctx context.Context, options connect.Options) connect.Result {
			return connect.Discover(ctx, connect.SystemEnv(), options)
		},
		Test: func(ctx context.Context, destination, configFile string) connect.TestResult {
			return connect.RunTest(ctx, connect.ExecRunner, destination, configFile)
		},
		Setup:       runPanelSetup,
		Profiles:    func() ([]companion.ProfileEntry, error) { return companion.ListPanelProfiles("") },
		OpenProfile: openProfilePanel,
		Executable:  os.Executable,
	}
}

// runPanelSetup is `agentport setup <destination> --profile <name>` for the
// connect screen: the same runner, its output in the job's stream, and the one
// password login asked through the panel.
func runPanelSetup(job standalone.SetupJob) error {
	runner := newSetupRunner(job.Out, job.Out)
	identity := remote.IdentitySetup{Stdout: job.Out, Stderr: job.Out, Env: job.AskpassEnv}
	runner.EnsureIdentity = func(destination, profileName, existingIdentityFile string) (string, error) {
		if existingIdentityFile == "" {
			existingIdentityFile = job.IdentityFile
		}
		return identity.Ensure(destination, profileName, existingIdentityFile)
	}
	// Setting up a profile again stops its running Companion; say so in the stream.
	runner.StopCompanion = func(name string) error {
		state, err := companion.LoadRuntime(name)
		if err != nil || !companion.RuntimeHealthy(state) {
			return nil
		}
		if _, err := stopCompanionProcess(state); err != nil {
			return fmt.Errorf("stop Companion %q: %w", name, err)
		}
		fmt.Fprintln(job.Out, i18n.T("Companion %q stopped.", name))
		return nil
	}
	options, err := setup.ParseArgs([]string{job.Destination, "--profile", job.Profile})
	if err != nil {
		return err
	}
	return runner.Run(options)
}

// openProfilePanel returns the panel address of a profile, starting its
// Companion when it is stopped.
func openProfilePanel(name string) (string, error) {
	if state, err := companion.LoadRuntime(name); err == nil && companion.RuntimeHealthy(state) {
		return companion.ViewURL(state), nil
	}
	if err := startCompanion(name, false); err != nil {
		return "", err
	}
	state, err := companion.LoadRuntime(name)
	if err != nil {
		return "", err
	}
	return companion.ViewURL(state), nil
}

// runAskpass is agentport run by ssh as SSH_ASKPASS: it prints the answer the
// person gave in the connect screen, or exits 1 when there is none.
func runAskpass(arguments []string) int {
	prompt := ""
	if len(arguments) > 0 {
		prompt = arguments[0]
	}
	if standalone.RunAskpass(prompt, os.Stdout, os.Getenv) {
		return 0
	}
	return 1
}
