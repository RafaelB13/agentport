package svc

import "strconv"

// Command is a program and its arguments, run without a shell.
type Command struct {
	Name string
	Args []string
}

// LogsOptions says which lines to read: the last Tail lines, or, with Follow,
// new lines as they come (after the lines since Since, a unix time, when it is set).
type LogsOptions struct {
	Tail   int
	Follow bool
	Since  int64
}

// LogsCommand builds the command that prints the logs of t:
//
//	docker logs --tail N --timestamps <id>
//	docker logs --follow --timestamps --since <unix> <id>
//	journalctl [--user] -u <unit> -n N --no-pager -o short-iso
//	journalctl [--user] -u <unit> --follow --no-pager -o short-iso --since @<unix> -n all
//
// A plain process has no logs: the error says so, and log files are not guessed.
func LogsCommand(t Target, opt LogsOptions) (Command, error) {
	tail := strconv.Itoa(ClampTail(opt.Tail))
	if opt.Since != 0 && !ValidSince(opt.Since) {
		return Command{}, failure(ReasonInvalid, "since must be a unix time in seconds")
	}
	since := strconv.FormatInt(opt.Since, 10)
	switch t.Kind {
	case KindContainer:
		engine, err := containerEngine(t)
		if err != nil {
			return Command{}, err
		}
		args := []string{"logs"}
		switch {
		case !opt.Follow:
			args = append(args, "--tail", tail, "--timestamps")
		case opt.Since != 0:
			args = append(args, "--follow", "--timestamps", "--since", since)
		default:
			args = append(args, "--follow", "--timestamps", "--tail", tail)
		}
		return Command{Name: engine, Args: append(args, t.ContainerID)}, nil
	case KindUnit:
		if !ValidUnit(t.Unit) {
			return Command{}, failure(ReasonInvalid, "unit %q is not a plain service name", t.Unit)
		}
		if t.OtherUser {
			return Command{}, failure(ReasonOtherUser, "%s is a unit of another user's systemd manager", t.Unit)
		}
		var args []string
		if t.UserUnit {
			args = append(args, "--user")
		}
		args = append(args, "-u", t.Unit)
		switch {
		case !opt.Follow:
			args = append(args, "-n", tail, "--no-pager", "-o", "short-iso")
		case opt.Since != 0:
			args = append(args, "--follow", "--no-pager", "-o", "short-iso", "--since", "@"+since, "-n", "all")
		default:
			args = append(args, "--follow", "--no-pager", "-o", "short-iso", "-n", tail)
		}
		return Command{Name: "journalctl", Args: args}, nil
	}
	return Command{}, notAvailable(t)
}

// RestartCommand builds the command that restarts t: `docker restart <id>`
// (or podman) for a container, `systemctl --user restart <unit>` for a unit
// of this user's manager. A system unit is never restarted from here: the
// error carries the sudo command for the user to run. A plain process has no restart.
func RestartCommand(t Target) (Command, error) {
	switch t.Kind {
	case KindContainer:
		engine, err := containerEngine(t)
		if err != nil {
			return Command{}, err
		}
		return Command{Name: engine, Args: []string{"restart", t.ContainerID}}, nil
	case KindUnit:
		if !ValidUnit(t.Unit) {
			return Command{}, failure(ReasonInvalid, "unit %q is not a plain service name", t.Unit)
		}
		if t.OtherUser {
			return Command{}, failure(ReasonOtherUser, "%s is a unit of another user's systemd manager", t.Unit)
		}
		if !t.UserUnit {
			return Command{}, failure(ReasonSystemUnit, "%s is a system unit; restart it with: %s", t.Unit, SudoRestart(t.Unit))
		}
		return Command{Name: "systemctl", Args: []string{"--user", "restart", t.Unit}}, nil
	}
	return Command{}, notAvailable(t)
}

// SudoRestart is the command a user runs to restart a system unit.
func SudoRestart(unit string) string { return "sudo systemctl restart " + unit }

// containerEngine is the CLI of a container target, checked to be docker or
// podman, with a hex id.
func containerEngine(t Target) (string, error) {
	if !ValidContainerID(t.ContainerID) {
		return "", failure(ReasonFailed, "the id of container %s is not known", t.Name())
	}
	switch t.Engine {
	case "", "docker":
		return "docker", nil
	case "podman":
		return "podman", nil
	}
	return "", failure(ReasonEngine, "containers of %s are not supported; only docker and podman are", t.Engine)
}

// notAvailable explains why a process target has no logs and no restart.
func notAvailable(t Target) error {
	if t.PID == 0 {
		return failure(ReasonUnknownOwner, "the process on port %d belongs to another user and cannot be inspected", t.Port)
	}
	name := t.Process
	if name == "" {
		name = "the process"
	}
	return failure(ReasonPlainProcess, "%s (pid %d) is a plain process, not a container or a systemd service: its logs are not known; open a terminal on the server to look at it", name, t.PID)
}
