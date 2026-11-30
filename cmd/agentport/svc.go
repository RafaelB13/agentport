package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/rafaelb13/agentport/internal/i18n"
	"github.com/rafaelb13/agentport/internal/svc"
)

const svcUsage = "usage: agentport svc logs (--port N | --container ID) [--tail N] [--follow [--since UNIX]] [--json]\n" +
	"       agentport svc restart --port N (--container ID | --pid N) [--json]\n" +
	"       agentport svc resolve --port N [--json]"

// Exit statuses of `agentport svc`: 1 when a command failed, 2 for a wrong
// command line, 3 when the port's service has no logs or restart from here.
const (
	svcExitFailed      = 1
	svcExitUnavailable = 3
)

const svcContainerFlagMsg = "--container must be a container id: 12 to 64 lowercase hex digits"

// svcRequest is a parsed `agentport svc` command line.
type svcRequest struct {
	action    string
	port      int
	container string
	pid       int
	tail      int
	follow    bool
	since     int64
	json      bool
}

// parseSvc reads the command line. The values are checked here, before any
// of them reaches a command: ports and pids are numbers in range, a container
// id is hex.
func parseSvc(args []string) (svcRequest, error) {
	if len(args) == 0 {
		return svcRequest{}, usageError{svcUsage}
	}
	request := svcRequest{action: args[0]}
	switch request.action {
	case "logs", "restart", "resolve":
	default:
		return request, usageError{svcUsage}
	}
	fs := flag.NewFlagSet("svc "+request.action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.IntVar(&request.port, "port", 0, "")
	fs.StringVar(&request.container, "container", "", "")
	fs.IntVar(&request.pid, "pid", 0, "")
	fs.IntVar(&request.tail, "tail", svc.DefaultTail, "")
	fs.BoolVar(&request.follow, "follow", false, "")
	fs.Int64Var(&request.since, "since", 0, "")
	fs.BoolVar(&request.json, "json", false, "")
	if err := fs.Parse(args[1:]); err != nil {
		return request, usageError{err.Error() + "\n" + svcUsage}
	}
	if fs.NArg() != 0 {
		return request, usageError{"unexpected argument " + fs.Arg(0) + "\n" + svcUsage}
	}
	switch {
	case request.port != 0 && !svc.ValidPort(request.port):
		return request, usageError{"--port must be between 1 and 65535"}
	case request.container != "" && !svc.ValidContainerID(request.container):
		return request, usageError{svcContainerFlagMsg}
	case request.pid != 0 && !svc.ValidPID(request.pid):
		return request, usageError{"--pid must be a process id"}
	case request.tail < 1:
		return request, usageError{"--tail must be at least 1"}
	case request.since != 0 && (!request.follow || !svc.ValidSince(request.since)):
		return request, usageError{"--since needs --follow and a unix time in seconds"}
	}
	request.tail = svc.ClampTail(request.tail)
	switch request.action {
	case "logs":
		if request.port == 0 && request.container == "" {
			return request, usageError{"logs needs --port N or --container ID\n" + svcUsage}
		}
		if request.port == 0 && request.pid != 0 {
			return request, usageError{"--pid needs --port N"}
		}
	case "restart":
		if request.port == 0 || (request.container == "") == (request.pid == 0) {
			return request, usageError{"restart needs --port N and one of --container ID or --pid N, to check who owns the port\n" + svcUsage}
		}
	case "resolve":
		if request.port == 0 {
			return request, usageError{"resolve needs --port N\n" + svcUsage}
		}
	}
	if request.follow && request.action != "logs" {
		return request, usageError{"--follow is for logs"}
	}
	return request, nil
}

// runSvc is `agentport svc`: the logs and the restart of the service behind a
// port of this machine. The Companion runs it on the server over SSH for the
// panel, with --json.
func runSvc(args []string) error {
	request, err := parseSvc(args)
	if err != nil {
		if request.json {
			_ = writeJSONTo(os.Stdout, svc.Result{V: svc.Version, Reason: svc.ReasonInvalid, Message: err.Error()})
		}
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	service := svc.Service{Resolver: svc.NewResolver()}
	expect := svc.Expect{ContainerID: request.container, PID: request.pid}

	if request.action == "logs" && request.follow {
		return svcFollow(ctx, service, request, expect)
	}
	var result svc.Result
	switch request.action {
	case "logs":
		if request.port == 0 {
			target, err := service.Resolver.ResolveContainer(request.container)
			if err != nil {
				result = svcFailure(err)
			} else {
				result = service.Runner.Logs(ctx, target, request.tail)
			}
		} else {
			result = service.Logs(ctx, request.port, expect, request.tail)
		}
	case "restart":
		result = service.Restart(ctx, request.port, expect)
	case "resolve":
		result = service.Resolve(ctx, request.port, expect)
	}
	if request.json {
		if err := writeJSONTo(os.Stdout, result); err != nil {
			return err
		}
	} else {
		printSvcResult(request.action, result)
	}
	if !result.OK {
		stop()
		os.Exit(svcExitCode(result.Reason))
	}
	return nil
}

// svcFollow streams new log lines until the log command ends, the user
// interrupts it, or stdin ends when it is a pipe (an SSH session without a
// terminal, which the Companion closes to stop the stream).
func svcFollow(ctx context.Context, service svc.Service, request svcRequest, expect svc.Expect) error {
	var target svc.Target
	var err error
	if request.port == 0 {
		target, err = service.Resolver.ResolveContainer(request.container)
	} else {
		resolved := service.Resolve(ctx, request.port, expect)
		if !resolved.OK {
			err = &svc.Error{Reason: resolved.Reason, Message: resolved.Message}
		} else {
			target = *resolved.Target
		}
	}
	if err == nil {
		err = service.Runner.Follow(ctx, target, svc.LogsOptions{Tail: request.tail, Since: request.since}, os.Stdout, stdinToWatch())
	}
	if err != nil {
		result := svcFailure(err)
		fmt.Fprintln(os.Stderr, svcMessage(result))
		os.Exit(svcExitCode(result.Reason))
	}
	return nil
}

// stdinToWatch is stdin when it is a pipe or a socket, as under sshd without a
// terminal; its end then stops a follow. A terminal or /dev/null is not watched.
func stdinToWatch() io.Reader {
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return nil
	}
	return os.Stdin
}

func svcFailure(err error) svc.Result {
	result := svc.Result{V: svc.Version, Reason: svc.ReasonFailed, Message: err.Error()}
	var known *svc.Error
	if errors.As(err, &known) {
		result.Reason = known.Reason
	}
	return result
}

// svcExitCode is 3 when the service has no logs or restart from here, 1 when
// something failed.
func svcExitCode(reason string) int {
	switch reason {
	case svc.ReasonPlainProcess, svc.ReasonUnknownOwner, svc.ReasonOwnerChanged, svc.ReasonSystemUnit,
		svc.ReasonOtherUser, svc.ReasonEngine:
		return svcExitUnavailable
	case svc.ReasonInvalid:
		return 2
	}
	return svcExitFailed
}

// svcMessage words a failed result for a person.
func svcMessage(result svc.Result) string {
	switch result.Reason {
	case svc.ReasonPlainProcess, svc.ReasonUnknownOwner:
		return i18n.T("Logs are not available for this port: %s", result.Message)
	case svc.ReasonSystemUnit:
		return i18n.T("This is a system unit; agentport does not restart it. Run on the server: %s", result.Command)
	case svc.ReasonOwnerChanged:
		return i18n.T("The port changed hands; nothing was done: %s", result.Message)
	}
	return result.Message
}

// printSvcResult prints a result for a person: the log lines, or what was done.
func printSvcResult(action string, result svc.Result) {
	if !result.OK {
		fmt.Fprintln(os.Stderr, svcMessage(result))
		return
	}
	switch action {
	case "logs":
		for _, line := range result.Lines {
			fmt.Fprintln(os.Stdout, line)
		}
		if result.Note != "" {
			fmt.Fprintln(os.Stderr, result.Note)
		}
	case "restart":
		fmt.Fprintln(os.Stdout, i18n.T("Restarted %s.", result.Target.Name()))
	case "resolve":
		fmt.Fprintln(os.Stdout, describeTarget(*result.Target))
	}
}

// describeTarget is one line about what serves a port.
func describeTarget(t svc.Target) string {
	var parts []string
	add := func(label, value string) {
		if value != "" {
			parts = append(parts, label+"="+value)
		}
	}
	add("kind", string(t.Kind))
	add("container", t.Container)
	add("id", t.ContainerID)
	add("image", t.Image)
	add("engine", t.Engine)
	add("unit", t.Unit)
	if t.UserUnit {
		add("scope", "user")
	} else if t.Unit != "" {
		add("scope", "system")
	}
	add("process", t.Process)
	if t.PID != 0 {
		add("pid", fmt.Sprint(t.PID))
	}
	return fmt.Sprintf("port %d: %s", t.Port, strings.Join(parts, " "))
}
