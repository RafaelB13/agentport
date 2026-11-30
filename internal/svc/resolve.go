package svc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/rafaelb13/agentport/internal/portscan"
)

// Resolver finds what serves a port. Its fields are parameters so tests can
// use a fake scan and a procfs fixture.
type Resolver struct {
	// Scan lists the listening ports; nil uses portscan.Scan.
	Scan func(context.Context, portscan.Options) ([]portscan.Listener, error)
	// ProcRoot is the procfs root that holds <pid>/cgroup; empty means /proc.
	ProcRoot string
	// UID is this user's id, to tell a user unit of ours from another user's.
	UID int
	// LookPath finds a container CLI for --container; nil uses exec.LookPath.
	LookPath func(string) (string, error)
}

// NewResolver is a Resolver for this machine.
func NewResolver() *Resolver { return &Resolver{UID: os.Getuid()} }

// Resolve finds what serves port: a container, a systemd service unit or a
// plain process. Nothing listening on the port is an *Error.
func (r *Resolver) Resolve(ctx context.Context, port int) (Target, error) {
	if !ValidPort(port) {
		return Target{}, failure(ReasonInvalid, "port must be between 1 and 65535")
	}
	scan := r.Scan
	if scan == nil {
		scan = portscan.Scan
	}
	// Every port counts here, the privileged ones and system services included:
	// the port was named on purpose.
	listeners, err := scan(ctx, portscan.Options{IncludePrivileged: true, IncludeSystem: true})
	if err != nil {
		if errors.Is(err, portscan.ErrUnsupported) {
			return Target{}, failure(ReasonFailed, "listing listening ports is not supported on this platform")
		}
		return Target{}, failure(ReasonFailed, "list the listening ports: %v", err)
	}
	for _, l := range listeners {
		if l.Port == port {
			return r.target(l), nil
		}
	}
	return Target{}, failure(ReasonNotListening, "nothing listens on port %d", port)
}

// target classifies one listener.
func (r *Resolver) target(l portscan.Listener) Target {
	t := Target{Port: l.Port, PID: l.PID, Process: l.Process}
	if l.ContainerID != "" || l.Container != "" {
		t.Kind = KindContainer
		t.ContainerID, t.Container, t.Image, t.Engine = l.ContainerID, l.Container, l.Image, l.Engine
		return t
	}
	t.Kind = KindProcess
	if l.PID <= 0 {
		return t
	}
	root := r.ProcRoot
	if root == "" {
		root = "/proc"
	}
	content, err := os.ReadFile(filepath.Join(root, strconv.Itoa(l.PID), "cgroup"))
	if err != nil {
		return t
	}
	if unit, ok := parseCgroupUnit(string(content)); ok {
		t.Kind, t.Unit, t.UserUnit = KindUnit, unit.unit, unit.user
		t.OtherUser = unit.user && unit.uid != r.UID
	}
	return t
}

// ResolveContainer is the target of `--container ID` without a port: the
// container is asked for by id, from docker when its CLI is installed, else podman.
func (r *Resolver) ResolveContainer(id string) (Target, error) {
	if !ValidContainerID(id) {
		return Target{}, failure(ReasonInvalid, "a container id is 12 to 64 lowercase hex digits")
	}
	look := r.LookPath
	if look == nil {
		look = exec.LookPath
	}
	for _, engine := range []string{"docker", "podman"} {
		if _, err := look(engine); err == nil {
			return Target{Kind: KindContainer, ContainerID: id, Engine: engine}, nil
		}
	}
	return Target{}, failure(ReasonToolMissing, "neither docker nor podman is installed")
}

// Expect is who should own a port, as the caller saw it: a container id, or
// the pid of a process. Zero values check nothing.
type Expect struct {
	ContainerID string
	PID         int
}

// Check refuses a target that is no longer the expected owner of its port.
func (e Expect) Check(t Target) error {
	if e.ContainerID != "" {
		if !ValidContainerID(e.ContainerID) {
			return failure(ReasonInvalid, "a container id is 12 to 64 lowercase hex digits")
		}
		if t.Kind != KindContainer || !sameContainer(t.ContainerID, e.ContainerID) {
			return failure(ReasonOwnerChanged, "port %d is no longer served by container %s", t.Port, e.ContainerID[:12])
		}
	}
	if e.PID != 0 {
		if !ValidPID(e.PID) {
			return failure(ReasonInvalid, "pid must be a positive process id")
		}
		if t.PID != e.PID {
			return failure(ReasonOwnerChanged, "port %d is no longer held by process %d", t.Port, e.PID)
		}
	}
	return nil
}
