package connect

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// TestTimeout bounds one test: ssh's own ConnectTimeout is 8 seconds, and the
// remote command must answer soon after.
const TestTimeout = 20 * time.Second

// testRemoteCommand is the command a test runs on the server. ~/.local/bin,
// where setup installs agentport, is put on PATH first, because a
// non-interactive shell often lacks it.
const testRemoteCommand = `PATH="$HOME/.local/bin:$PATH"; command -v agentport; agentport version`

// Outcomes of a test.
const (
	// OutcomeInstalled: the key works and agentport is installed (Version says which).
	OutcomeInstalled = "installed"
	// OutcomeKeyWorks: the key works; agentport is not installed yet.
	OutcomeKeyWorks = "key_works"
	// OutcomePassword: no key is accepted, the server asks for a password.
	OutcomePassword = "password"
	// OutcomeKeyRejected: no key is accepted and the server offers no password login.
	OutcomeKeyRejected = "key_rejected"
	// OutcomeHostUnknown: the host key is not in known_hosts yet.
	OutcomeHostUnknown = "host_unknown"
	// OutcomeHostChanged: the host key differs from the one in known_hosts.
	OutcomeHostChanged = "host_changed"
	// OutcomeUnreachable: the name does not resolve, or the port refuses.
	OutcomeUnreachable = "unreachable"
	// OutcomeTimeout: no answer in time.
	OutcomeTimeout = "timeout"
	// OutcomeError: anything else; Message says what ssh said.
	OutcomeError = "error"
)

// TestResult is what a test found.
type TestResult struct {
	Outcome string `json:"outcome"`
	Version string `json:"version,omitempty"`
	Message string `json:"message,omitempty"`
}

// TestArguments are the ssh arguments of a test: never a password prompt
// (BatchMode), a short connect timeout, the config file of a VS Code host, and
// the remote check.
func TestArguments(destination, configFile string) ([]string, error) {
	if !ValidDestination(destination) {
		return nil, errors.New("invalid SSH destination")
	}
	arguments := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=8"}
	if configFile != "" {
		arguments = append([]string{"-F", configFile}, arguments...)
	}
	return append(arguments, destination, testRemoteCommand), nil
}

// Runner runs a command and returns its standard output, its standard error
// and its exit code. err is set only when the command could not run or was
// stopped by ctx.
type Runner func(ctx context.Context, name string, arguments ...string) (stdout, stderr []byte, exitCode int, err error)

// ExecRunner runs commands with os/exec, an argument vector and no shell.
func ExecRunner(ctx context.Context, name string, arguments ...string) ([]byte, []byte, int, error) {
	command := exec.CommandContext(ctx, name, arguments...)
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && ctx.Err() == nil {
		return []byte(stdout.String()), []byte(stderr.String()), exit.ExitCode(), nil
	}
	if err != nil {
		return []byte(stdout.String()), []byte(stderr.String()), -1, err
	}
	return []byte(stdout.String()), []byte(stderr.String()), 0, nil
}

// RunTest tests one destination with run.
func RunTest(ctx context.Context, run Runner, destination, configFile string) TestResult {
	arguments, err := TestArguments(destination, configFile)
	if err != nil {
		return TestResult{Outcome: OutcomeError, Message: err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, TestTimeout)
	defer cancel()
	stdout, stderr, code, err := run(ctx, "ssh", arguments...)
	if err != nil {
		if ctx.Err() != nil {
			return TestResult{Outcome: OutcomeTimeout}
		}
		return TestResult{Outcome: OutcomeError, Message: cleanMessage(err.Error())}
	}
	return ClassifyTest(string(stdout), string(stderr), code)
}

var versionLine = regexp.MustCompile(`^v?\d+\.\d+\.\d+[0-9A-Za-z.+-]*$`)

// ClassifyTest reads what a test's ssh printed and its exit code. ssh exits with
// 255 when it could not connect or log in; any other code is the remote
// command's, so the key worked.
func ClassifyTest(stdout, stderr string, exitCode int) TestResult {
	if exitCode != 255 {
		installed, version := false, ""
		for _, line := range strings.Split(stdout, "\n") {
			line = strings.TrimSpace(line)
			switch {
			case strings.HasSuffix(line, "/agentport") && strings.HasPrefix(line, "/"):
				installed = true
			case installed && version == "" && versionLine.MatchString(line):
				version = line
			}
		}
		if installed {
			return TestResult{Outcome: OutcomeInstalled, Version: version}
		}
		return TestResult{Outcome: OutcomeKeyWorks}
	}
	message := strings.ToLower(stderr)
	switch {
	case strings.Contains(message, "remote host identification has changed"):
		return TestResult{Outcome: OutcomeHostChanged, Message: sshMessage(stderr)}
	case strings.Contains(message, "host key verification failed"):
		return TestResult{Outcome: OutcomeHostUnknown, Message: sshMessage(stderr)}
	case strings.Contains(message, "permission denied"):
		methods := message[strings.Index(message, "permission denied"):]
		if strings.Contains(methods, "password") || strings.Contains(methods, "keyboard-interactive") {
			return TestResult{Outcome: OutcomePassword}
		}
		return TestResult{Outcome: OutcomeKeyRejected, Message: sshMessage(stderr)}
	case strings.Contains(message, "too many authentication failures"), strings.Contains(message, "no supported authentication methods"):
		return TestResult{Outcome: OutcomeKeyRejected, Message: sshMessage(stderr)}
	case strings.Contains(message, "timed out"):
		return TestResult{Outcome: OutcomeTimeout, Message: sshMessage(stderr)}
	case strings.Contains(message, "could not resolve hostname"), strings.Contains(message, "connection refused"),
		strings.Contains(message, "no route to host"), strings.Contains(message, "network is unreachable"),
		strings.Contains(message, "name or service not known"), strings.Contains(message, "nodename nor servname"):
		return TestResult{Outcome: OutcomeUnreachable, Message: sshMessage(stderr)}
	}
	return TestResult{Outcome: OutcomeError, Message: sshMessage(stderr)}
}

// sshMessage keeps the last meaningful line of ssh's error output: ssh prints
// warnings first and the reason last.
func sshMessage(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" || strings.HasPrefix(line, "@@@") || strings.HasPrefix(strings.ToLower(line), "warning:") {
			continue
		}
		return cleanMessage(line)
	}
	return ""
}

// cleanMessage drops control characters and bounds the length, so a server's
// banner cannot paint the panel.
func cleanMessage(text string) string {
	var builder strings.Builder
	for _, character := range text {
		if character < 0x20 || character == 0x7f {
			continue
		}
		builder.WriteRune(character)
		if builder.Len() >= 300 {
			builder.WriteString("…")
			break
		}
	}
	return strings.TrimSpace(builder.String())
}
