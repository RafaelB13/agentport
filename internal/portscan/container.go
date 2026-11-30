package portscan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// containerTimeout bounds one lookup of the running containers, socket and
// CLI together, so a slow or stuck engine never slows the scan much.
const containerTimeout = 1500 * time.Millisecond

// containerTTL is how long the last lookup is reused for the same set of
// listeners to resolve.
const containerTTL = 5 * time.Second

// maxEngineAnswer caps what is read from the engine.
const maxEngineAnswer = 8 << 20

// containerInfo is one running container, as far as naming a port needs.
type containerInfo struct {
	ID     string // full id
	Name   string
	Image  string
	Labels map[string]string
	Ports  []publishedPort
	Engine string // "docker" or "podman"
}

// publishedPort is a container port published on the host.
type publishedPort struct {
	HostIP        string
	HostPort      int
	ContainerPort int
	Proto         string
}

// Compose labels docker compose (and podman-compose) set on its containers.
const (
	labelComposeProject = "com.docker.compose.project"
	labelComposeService = "com.docker.compose.service"
	labelComposeDir     = "com.docker.compose.project.working_dir"
)

// proxyProcesses are the processes that hold a port on behalf of a container:
// docker's userland proxy, rootless networking (rootlesskit, slirp4netns,
// pasta, podman's rootlessport), the container runtime and monitors, and the
// VM port forwarders of Docker Desktop, podman machine, colima and OrbStack.
var proxyProcesses = []string{
	"docker-proxy", "dockerd", "rootlesskit", "rootlessport", "rootlessport-child", "slirp4netns", "pasta", "pasta.avx2",
	"containerd", "conmon", "podman", "vpnkit", "vpnkit-bridge", "gvproxy", "limactl",
}

// isContainerProxy reports whether a listener's process holds ports for
// containers. lsof on macOS may cut names to 9 characters ("com.docke").
func isContainerProxy(process, cmdline string) bool {
	names := []string{process}
	if fields := strings.Fields(cmdline); len(fields) > 0 {
		names = append(names, filepath.Base(fields[0]))
	}
	for _, name := range names {
		if name == "" {
			continue
		}
		if slices.Contains(proxyProcesses, name) || strings.HasPrefix(name, "containerd-shim") ||
			strings.HasPrefix(name, "com.docker.") || name == "com.docke" || strings.HasPrefix(name, "OrbStack") {
			return true
		}
	}
	return false
}

// containerLookup lists the running containers: first through the Engine API
// on a local unix socket (docker's, then podman's), then, when no socket
// answers, with the docker CLI and then the podman CLI. Every failure (no
// engine, permission denied, a timeout) gives an empty list. The last answer
// is kept for containerTTL per set of listeners to resolve.
type containerLookup struct {
	sockets  func() []string                                                        // candidate socket paths, in order
	get      func(ctx context.Context, socket string) ([]byte, error)               // GET /containers/json on a socket
	run      func(ctx context.Context, name string, args ...string) ([]byte, error) // runs a CLI
	lookPath func(string) (string, error)
	timeout  time.Duration
	ttl      time.Duration
	now      func() time.Time

	mu    sync.Mutex
	key   string
	at    time.Time
	cache []containerInfo
	valid bool
}

func newContainerLookup() *containerLookup {
	return &containerLookup{
		sockets:  engineSockets,
		get:      getContainersJSON,
		run:      runTool,
		lookPath: exec.LookPath,
		timeout:  containerTimeout,
		ttl:      containerTTL,
		now:      time.Now,
	}
}

// list returns the running containers. key names the listeners the caller
// wants resolved: the same key within the TTL reuses the last answer, empty
// lists included, so frequent rescans do not ask the engine again.
func (c *containerLookup) list(ctx context.Context, key string) []containerInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.valid && c.key == key && c.now().Sub(c.at) < c.ttl {
		return c.cache
	}
	lookupCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	list, _ := c.fetch(lookupCtx)
	if ctx.Err() == nil { // a scan canceled by its caller says nothing about the engine
		c.key, c.at, c.cache, c.valid = key, c.now(), list, true
	}
	return list
}

// fetch asks the engines in order and returns the first answer.
func (c *containerLookup) fetch(ctx context.Context) ([]containerInfo, error) {
	var errs []error
	for _, socket := range c.sockets() {
		data, err := c.get(ctx, socket)
		if err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				return nil, errors.Join(errs...)
			}
			continue
		}
		list, err := parseContainers(data, engineOfSocket(socket))
		if err == nil {
			return list, nil
		}
		errs = append(errs, err)
	}
	for _, cli := range []struct {
		name string
		args []string
	}{
		{"docker", []string{"ps", "--no-trunc", "--format", "{{json .}}"}},
		{"podman", []string{"ps", "--format", "json"}},
	} {
		if ctx.Err() != nil {
			break
		}
		if _, err := c.lookPath(cli.name); err != nil {
			continue
		}
		data, err := c.run(ctx, cli.name, cli.args...)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s ps: %w", cli.name, err))
			continue
		}
		list, err := parseContainers(data, cli.name)
		if err == nil {
			return list, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// engineSockets lists the unix sockets an engine may answer on, existing ones
// only: DOCKER_HOST when it is a unix socket, the rootful and rootless docker
// sockets, Docker Desktop, colima, OrbStack and Rancher Desktop, then podman.
func engineSockets() []string {
	if runtime.GOOS == "windows" {
		return nil // Docker Desktop listens on a named pipe; the CLI is used instead
	}
	var candidates []string
	if host, ok := strings.CutPrefix(os.Getenv("DOCKER_HOST"), "unix://"); ok {
		candidates = append(candidates, host)
	}
	runDir := os.Getenv("XDG_RUNTIME_DIR")
	userRun := "/run/user/" + strconv.Itoa(os.Getuid())
	home, _ := os.UserHomeDir()
	candidates = append(candidates, "/var/run/docker.sock")
	if runDir != "" {
		candidates = append(candidates, filepath.Join(runDir, "docker.sock"))
	}
	candidates = append(candidates, userRun+"/docker.sock")
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".docker/run/docker.sock"),
			filepath.Join(home, ".docker/desktop/docker.sock"),
			filepath.Join(home, ".colima/default/docker.sock"),
			filepath.Join(home, ".orbstack/run/docker.sock"),
			filepath.Join(home, ".rd/docker.sock"))
	}
	if runDir != "" {
		candidates = append(candidates, filepath.Join(runDir, "podman/podman.sock"))
	}
	candidates = append(candidates, userRun+"/podman/podman.sock", "/run/podman/podman.sock")

	var out []string
	for _, path := range candidates {
		if slices.Contains(out, path) {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
			out = append(out, path)
		}
	}
	return out
}

func engineOfSocket(socket string) string {
	if strings.Contains(socket, "podman") {
		return "podman"
	}
	return "docker"
}

// getContainersJSON asks the Engine API on a unix socket for the running
// containers. Podman serves the same API.
func getContainersJSON(ctx context.Context, socket string) ([]byte, error) {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://engine/containers/json", nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", socket, response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, maxEngineAnswer))
}

// parseContainers reads a list of running containers in any of the shapes
// the engines print: the Engine API's JSON array (docker and podman), the
// JSON lines of `docker ps --format '{{json .}}'` and the array of
// `podman ps --format json`. Their field names and types differ, so each
// record is read field by field.
func parseContainers(data []byte, engine string) ([]containerInfo, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, nil
	}
	var records []map[string]json.RawMessage
	if data[0] == '[' {
		if err := json.Unmarshal(data, &records); err != nil {
			return nil, fmt.Errorf("read the container list: %w", err)
		}
	} else {
		dec := json.NewDecoder(bytes.NewReader(data))
		for {
			var record map[string]json.RawMessage
			err := dec.Decode(&record)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("read the container list: %w", err)
			}
			records = append(records, record)
		}
	}
	out := make([]containerInfo, 0, len(records))
	for _, r := range records {
		c := containerInfo{Engine: engine}
		c.ID = jsonString(r, "Id", "ID")
		c.Name = containerName(r["Names"])
		c.Image = jsonString(r, "Image")
		c.Labels = containerLabels(r["Labels"])
		c.Ports = containerPorts(r["Ports"])
		if c.ID == "" && c.Name == "" {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// jsonString returns the first of keys holding a JSON string.
func jsonString(r map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		var s string
		if raw, ok := r[k]; ok && json.Unmarshal(raw, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

// containerName reads Names: ["/name"] in the API, ["name"] in podman,
// "name" (or "name,other/link") in docker ps. Linked aliases ("a/b") are skipped.
func containerName(raw json.RawMessage) string {
	var names []string
	if json.Unmarshal(raw, &names) != nil {
		var joined string
		if json.Unmarshal(raw, &joined) != nil {
			return ""
		}
		names = strings.Split(joined, ",")
	}
	for _, n := range names {
		n = strings.TrimPrefix(strings.TrimSpace(n), "/")
		if n != "" && !strings.Contains(n, "/") {
			return n
		}
	}
	return ""
}

// containerLabels reads Labels: an object in the API and podman, or the
// "k=v,k=v" string of docker ps. A comma inside a value (compose's
// config_files) is kept: a piece without "=" belongs to the previous value.
func containerLabels(raw json.RawMessage) map[string]string {
	labels := map[string]string{}
	if json.Unmarshal(raw, &labels) == nil {
		return labels
	}
	var joined string
	if json.Unmarshal(raw, &joined) != nil || joined == "" {
		return labels
	}
	last := ""
	for _, piece := range strings.Split(joined, ",") {
		k, v, ok := strings.Cut(piece, "=")
		if !ok || k == "" || strings.ContainsAny(k, " /") {
			if last != "" {
				labels[last] += "," + piece
			}
			continue
		}
		labels[k], last = v, k
	}
	return labels
}

// containerPorts reads Ports: API objects {IP, PrivatePort, PublicPort, Type},
// podman objects {host_ip, container_port, host_port, range, protocol}, or the
// docker ps string "0.0.0.0:8080->80/tcp, [::]:8080->80/tcp". Ports exposed
// but not published are skipped.
func containerPorts(raw json.RawMessage) []publishedPort {
	var objects []map[string]json.RawMessage
	if json.Unmarshal(raw, &objects) == nil {
		var out []publishedPort
		for _, o := range objects {
			if _, api := o["PrivatePort"]; api {
				p := publishedPort{HostIP: jsonString(o, "IP"), HostPort: jsonInt(o, "PublicPort"),
					ContainerPort: jsonInt(o, "PrivatePort"), Proto: jsonString(o, "Type")}
				if p.HostPort > 0 {
					out = append(out, p)
				}
				continue
			}
			host, inner, n := jsonInt(o, "host_port"), jsonInt(o, "container_port"), jsonInt(o, "range")
			n = max(1, min(n, maxPortRange))
			for i := 0; i < n && host > 0; i++ {
				out = append(out, publishedPort{HostIP: jsonString(o, "host_ip"), HostPort: host + i,
					ContainerPort: inner + i, Proto: jsonString(o, "protocol")})
			}
		}
		return out
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return nil
	}
	return parsePortsText(text)
}

// maxPortRange bounds how many ports one published range expands to.
const maxPortRange = 1024

func jsonInt(r map[string]json.RawMessage, key string) int {
	var n int
	if raw, ok := r[key]; ok && json.Unmarshal(raw, &n) == nil {
		return n
	}
	return 0
}

// parsePortsText reads the Ports column of docker ps.
func parsePortsText(text string) []publishedPort {
	var out []publishedPort
	for _, entry := range strings.Split(text, ",") {
		entry = strings.TrimSpace(entry)
		host, inner, ok := strings.Cut(entry, "->")
		if !ok {
			continue // exposed only, such as "5432/tcp"
		}
		i := strings.LastIndexByte(host, ':')
		if i < 0 {
			continue
		}
		ip := strings.TrimSuffix(strings.TrimPrefix(host[:i], "["), "]")
		hostFrom, hostTo, ok := portRange(host[i+1:])
		if !ok {
			continue
		}
		innerPorts, proto, _ := strings.Cut(inner, "/")
		innerFrom, _, ok := portRange(innerPorts)
		if !ok {
			continue
		}
		for p := hostFrom; p <= hostTo && p-hostFrom < maxPortRange; p++ {
			out = append(out, publishedPort{HostIP: ip, HostPort: p, ContainerPort: innerFrom + (p - hostFrom), Proto: proto})
		}
	}
	return out
}

// portRange reads "8080" or "8000-8010".
func portRange(s string) (from, to int, ok bool) {
	a, b, isRange := strings.Cut(s, "-")
	from, err := strconv.Atoi(a)
	if err != nil || from < 1 || from > 65535 {
		return 0, 0, false
	}
	to = from
	if isRange {
		if to, err = strconv.Atoi(b); err != nil || to < from || to > 65535 {
			return 0, 0, false
		}
	}
	return from, to, true
}

// needsContainers reports whether some listener may belong to a container,
// and returns the key that identifies that set: the ports held by a container
// proxy or by a process this user cannot see, and the container ids read from
// cgroups. An empty key means the engine need not be asked.
func needsContainers(ls []Listener) string {
	var parts []string
	for _, l := range ls {
		switch {
		case l.ContainerID != "":
			parts = append(parts, "id:"+l.ContainerID)
		case l.PID == 0 || isContainerProxy(l.Process, l.Cmdline):
			parts = append(parts, "port:"+strconv.Itoa(l.Port))
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// applyContainers fills the container fields of the listeners that belong to
// one of containers: by the container id read from the process's cgroup (a
// container on the host network), or by the published host port when the
// listener is a container proxy or a process this user cannot see.
func applyContainers(ls []Listener, containers []containerInfo) {
	if len(containers) == 0 {
		return
	}
	for i := range ls {
		l := &ls[i]
		if l.ContainerID != "" {
			for _, c := range containers {
				if strings.HasPrefix(c.ID, l.ContainerID) {
					fillContainer(l, c, nil)
					break
				}
			}
			continue
		}
		if l.PID != 0 && !isContainerProxy(l.Process, l.Cmdline) {
			continue
		}
		if c, p, ok := publisher(containers, l.Port, l.Bind); ok {
			fillContainer(l, c, &p)
		}
	}
}

// publisher finds the container publishing a TCP host port, preferring one
// published on the listener's own address.
func publisher(containers []containerInfo, port int, bind string) (containerInfo, publishedPort, bool) {
	var (
		best      containerInfo
		bestPort  publishedPort
		found     bool
		bestExact bool
	)
	for _, c := range containers {
		for _, p := range c.Ports {
			if p.HostPort != port || (p.Proto != "" && p.Proto != "tcp") {
				continue
			}
			exact := p.HostIP == bind
			if !found || (exact && !bestExact) {
				best, bestPort, found, bestExact = c, p, true, exact
			}
		}
	}
	return best, bestPort, found
}

func fillContainer(l *Listener, c containerInfo, p *publishedPort) {
	l.Container = c.Name
	l.ContainerID = shortID(c.ID)
	if isContainerID(c.ID) {
		l.fullID = c.ID
	}
	l.Image = c.Image
	l.Engine = c.Engine
	l.ComposeProject = c.Labels[labelComposeProject]
	l.ComposeService = c.Labels[labelComposeService]
	l.ComposeDir = c.Labels[labelComposeDir]
	if p != nil && p.ContainerPort > 0 {
		proto := p.Proto
		if proto == "" {
			proto = "tcp"
		}
		l.ContainerPort = strconv.Itoa(p.ContainerPort) + "/" + proto
	}
}
