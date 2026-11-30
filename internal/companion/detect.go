package companion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/rafaelb13/agentport/internal/ports"
)

// detectTTL is how long a server scan stays fresh. The panel asks for a new scan
// when it opens the Detected tab or the port list, so the cache only absorbs the
// repeated requests of one screen.
const detectTTL = 3 * time.Second

// detectTimeout bounds one scan over SSH.
const detectTimeout = 15 * time.Second

// remoteScanCommand is what the server runs to list its listening ports.
const remoteScanCommand = `sh -lc 'PATH="$HOME/.local/bin:$PATH" agentport ports --json'`

// Runner runs an external command and returns its standard output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// RemoteDetector lists the server's listening ports. It runs
// `agentport ports --json` on the server over the profile's ControlMaster, so it
// needs no connection of its own, and keeps the last answer for detectTTL.
type RemoteDetector struct {
	Destination  string
	ControlPath  string // the ControlMaster socket; empty opens a connection of its own
	ExcludePorts []int  // ports that are never listed, such as the reverse tunnel's
	Run          Runner // nil runs ssh
	TTL          time.Duration
	Now          func() time.Time
	// DisplayName gives a friendly name for a detected port (a container or
	// project name) for named addresses. Nil leaves only the process name.
	DisplayName func(ports.DetectedPort) string

	mu       sync.Mutex
	cached   []ports.DetectedPort
	cachedAt time.Time
	hasCache bool

	// known is the last scan by port, for Hint. It has its own lock because
	// Detect holds mu for the whole SSH scan.
	knownMu sync.Mutex
	known   map[int]ports.DetectedPort
}

// Hint names the process behind a remote port from the last scan, for the
// named address of a forward without a label. It never scans and never waits
// for a scan in progress, since the Store calls it under its lock.
func (d *RemoteDetector) Hint(remote int) ports.NameHint {
	d.knownMu.Lock()
	port, ok := d.known[remote]
	d.knownMu.Unlock()
	if !ok {
		return ports.NameHint{}
	}
	hint := ports.NameHint{Process: port.Process}
	if d.DisplayName != nil {
		hint.Display = d.DisplayName(port)
	}
	return hint
}

func (d *RemoteDetector) remember(listed []ports.DetectedPort) {
	known := make(map[int]ports.DetectedPort, len(listed))
	for _, port := range listed {
		known[port.Port] = port
	}
	d.knownMu.Lock()
	d.known = known
	d.knownMu.Unlock()
}

// Detect returns the listening ports of the server. refresh skips the cache.
func (d *RemoteDetector) Detect(ctx context.Context, refresh bool) ([]ports.DetectedPort, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	ttl := detectTTL
	if d.TTL > 0 {
		ttl = d.TTL
	}
	if !refresh && d.hasCache && now().Sub(d.cachedAt) < ttl {
		return slices.Clone(d.cached), nil
	}
	listed, err := d.scan(ctx)
	if err != nil {
		return nil, err
	}
	d.cached, d.cachedAt, d.hasCache = listed, now(), true
	d.remember(listed)
	return slices.Clone(listed), nil
}

func (d *RemoteDetector) scan(ctx context.Context) ([]ports.DetectedPort, error) {
	ctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	run := d.Run
	if run == nil {
		run = runCommand
	}
	arguments := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	if d.ControlPath != "" {
		arguments = append(arguments, "-S", d.ControlPath, "-o", "ControlMaster=no")
	}
	arguments = append(arguments, d.Destination, remoteScanCommand)
	output, err := run(ctx, "ssh", arguments...)
	if err != nil {
		return nil, fmt.Errorf("scan the server over SSH: %w", err)
	}
	return parseRemotePorts(output, d.ExcludePorts)
}

// remoteListener mirrors the entries of `agentport ports --json` on the server
// (mcpserver.ListEntry). The naming fields are empty from an older server.
type remoteListener struct {
	Port           int      `json:"port"`
	Bind           string   `json:"bind"`
	DisplayName    string   `json:"display_name"`
	PID            int      `json:"pid"`
	Process        string   `json:"process"`
	Cmdline        string   `json:"cmdline"`
	User           string   `json:"user"`
	Cwd            string   `json:"cwd"`
	Container      string   `json:"container"`
	ContainerID    string   `json:"container_id"`
	Image          string   `json:"image"`
	ContainerPort  string   `json:"container_port"`
	ComposeProject string   `json:"compose_project"`
	ComposeService string   `json:"compose_service"`
	ComposeDir     string   `json:"compose_dir"`
	Engine         string   `json:"engine"`
	Project        string   `json:"project"`
	ProjectDir     string   `json:"project_dir"`
	Framework      string   `json:"framework"`
	CPUPercent     *float64 `json:"cpu_percent"`
	MemBytes       int64    `json:"mem_bytes"`
}

// parseRemotePorts reads the output of `agentport ports --json` and drops the
// excluded ports. The result is sorted by port, as the server sends it.
func parseRemotePorts(output []byte, exclude []int) ([]ports.DetectedPort, error) {
	var body struct {
		Ports []remoteListener `json:"ports"`
	}
	if err := json.Unmarshal(output, &body); err != nil {
		return nil, fmt.Errorf("read the server's port list: %w", err)
	}
	if body.Ports == nil {
		return nil, errors.New("read the server's port list: no ports field")
	}
	listed := make([]ports.DetectedPort, 0, len(body.Ports))
	for _, l := range body.Ports {
		if l.Port < 1 || l.Port > 65535 || slices.Contains(exclude, l.Port) {
			continue
		}
		listed = append(listed, ports.DetectedPort{Port: l.Port, Bind: l.Bind, DisplayName: l.DisplayName, PID: l.PID,
			Process: l.Process, Cmdline: l.Cmdline, User: l.User, Cwd: l.Cwd, Container: l.Container,
			ContainerID: l.ContainerID, Image: l.Image, ContainerPort: l.ContainerPort, ComposeProject: l.ComposeProject,
			ComposeService: l.ComposeService, ComposeDir: l.ComposeDir, Engine: l.Engine, Project: l.Project,
			ProjectDir: l.ProjectDir, Framework: l.Framework, CPUPercent: l.CPUPercent, MemBytes: l.MemBytes})
	}
	slices.SortFunc(listed, func(a, b ports.DetectedPort) int { return a.Port - b.Port })
	return listed, nil
}
