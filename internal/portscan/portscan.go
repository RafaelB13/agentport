package portscan

import (
	"context"
	"errors"
)

// ErrUnsupported is returned by Scan on platforms without a listener source.
var ErrUnsupported = errors.New("portscan: listing listening ports is not supported on this platform")

// Listener is one TCP port in the LISTEN state.
type Listener struct {
	Port    int    // listening TCP port
	Bind    string // "127.0.0.1", "0.0.0.0", "::", "::1"...
	PID     int    // 0 if unknown (other user's process)
	Process string // short name (comm), "" if unknown
	Cmdline string // full command line if readable
	User    string // username (or numeric uid when the name is unknown), "" if unknown
	Cwd     string // working directory if readable
	// Container is the name of the docker or podman container behind the port:
	// one that publishes it (the listener is then docker-proxy, rootlesskit,
	// com.docker.backend...) or one running with the host network whose own
	// process listens. Empty when there is none or the engine cannot be asked.
	Container string

	// The fields below are new; they are omitted from JSON when empty, so the
	// encoding of a plain listener does not change.

	ContainerID    string `json:",omitempty"` // short (12 hex) container id
	Image          string `json:",omitempty"` // image as the engine reports it, e.g. "postgres:16"
	ContainerPort  string `json:",omitempty"` // port inside the container, e.g. "5432/tcp"
	ComposeProject string `json:",omitempty"` // label com.docker.compose.project
	ComposeService string `json:",omitempty"` // label com.docker.compose.service
	ComposeDir     string `json:",omitempty"` // label com.docker.compose.project.working_dir
	Engine         string `json:",omitempty"` // "docker", "podman", "containerd"...
	Project        string `json:",omitempty"` // package or folder name of the project around Cwd
	ProjectDir     string `json:",omitempty"` // folder of that project
	Framework      string `json:",omitempty"` // "Next.js", "Vite", "PostgreSQL"... from the command line or the image
	// DisplayName is the name to show for the port when the user gave it no
	// label; see DisplayName.
	DisplayName string `json:",omitempty"`
	// CPUPercent is the CPU share of the owner (its container, or the
	// listening process) since the previous scan, in percent of one core; nil
	// on the first scan or when it cannot be read. See usage.go.
	CPUPercent *float64 `json:",omitempty"`
	// MemBytes is the owner's resident memory, 0 when it cannot be read.
	MemBytes int64 `json:",omitempty"`

	fullID string // full container id, to find its cgroup
}

// Options narrows the result of Scan.
type Options struct {
	IncludePrivileged bool  // keep ports below 1024
	IncludeSystem     bool  // keep known system daemons (see filter.go)
	ExcludePorts      []int // ports to drop, e.g. the bridge port
}

// Scan returns the TCP ports in the LISTEN state, deduplicated by port and
// sorted by port, each with a display name (see name.go). It returns
// ErrUnsupported on platforms without a listener source.
func Scan(ctx context.Context, opt Options) ([]Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := listen(ctx)
	if err != nil {
		return nil, err
	}
	out := normalize(raw, opt)
	defaultNamer.name(ctx, out)
	defaultUsage.fill(ctx, out)
	return out, nil
}
