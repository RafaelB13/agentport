package companion

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rafaelb13/agentport/internal/svc"
)

// The panel's "Logs" and "Restart" run `agentport svc` on the server over the
// profile's ControlMaster. The server resolves the port itself, with the same
// scan as the port list, so only numbers and hex container ids ever travel in
// the command line, and each argument is checked again before it is joined.

// Timeouts of one server call: a logs snapshot or a resolve, and a restart
// (docker waits up to 10 s for a container to stop).
const (
	serviceTimeout = 40 * time.Second
	restartTimeout = 120 * time.Second
)

// maxLogStreams bounds the follow streams one Companion keeps open.
const maxLogStreams = 4

// Caps on what is read back from the server.
const (
	maxServiceAnswer = 16 << 20
	maxServiceStderr = 64 << 10
	maxStreamLine    = 16 << 10
)

// streamFlush is how often followed lines are sent to the panel, in batches.
const streamFlush = 100 * time.Millisecond

// Reasons the Companion adds to the server's (svc.Reason*).
const (
	ReasonOutdated     = "outdated"      // the server's agentport has no svc command
	ReasonNotInstalled = "not_installed" // agentport is not on the server's PATH
	ReasonUnreachable  = "unreachable"   // ssh could not reach the server
)

// RemoteStream is a server command that keeps running: its output, and its
// end once the output is closed.
type RemoteStream interface {
	Stdout() io.Reader
	// Wait returns the end of the standard error and the exit status. err is
	// set only when the status is unknown.
	Wait() (stderr []byte, code int, err error)
}

// ServiceRemote runs `agentport svc` on one server.
type ServiceRemote struct {
	Destination  string
	ControlPath  string // the ControlMaster socket; empty opens a connection of its own
	IdentityFile string
	// Run runs a command to its end; nil runs it. code is the exit status; err
	// is set only when the command could not run.
	Run func(ctx context.Context, name string, args ...string) (stdout, stderr []byte, code int, err error)
	// Start starts a command that keeps running; nil starts it. Cancelling ctx
	// must stop it.
	Start func(ctx context.Context, name string, args ...string) (RemoteStream, error)
}

// ProfileService is the ServiceRemote of a saved profile.
func ProfileService(profile string) (*ServiceRemote, error) {
	saved, err := LoadProfile(profile)
	if err != nil {
		return nil, err
	}
	if err := saved.Validate(); err != nil {
		return nil, err
	}
	remote := &ServiceRemote{Destination: saved.Destination, IdentityFile: saved.SSHIdentityFile}
	if controlMasterSupported {
		if remote.ControlPath, err = ControlPath(profile); err != nil {
			return nil, err
		}
	}
	return remote, nil
}

// svcArgument is what an argument of the remote command may be: a subcommand,
// a flag, a number or a hex id. Nothing the shell would read differently.
var svcArgument = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$|^--[a-z]+$`)

// svcCommandLine is the command the server's login shell runs. Every argument
// is checked against svcArgument, so none needs quoting.
func svcCommandLine(args []string) (string, error) {
	for _, arg := range args {
		if !svcArgument.MatchString(arg) {
			return "", fmt.Errorf("refusing the server argument %q", arg)
		}
	}
	return `sh -lc 'PATH="$HOME/.local/bin:$PATH" exec agentport svc ` + strings.Join(args, " ") + `'`, nil
}

// sshArguments are the ssh arguments that run args on the server.
func (s *ServiceRemote) sshArguments(args []string) ([]string, error) {
	if s.Destination == "" || strings.HasPrefix(s.Destination, "-") {
		return nil, errors.New("the server destination is not usable")
	}
	line, err := svcCommandLine(args)
	if err != nil {
		return nil, err
	}
	arguments := []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	if s.IdentityFile != "" {
		arguments = append(arguments, "-i", s.IdentityFile, "-o", "IdentitiesOnly=yes")
	}
	if s.ControlPath != "" {
		arguments = append(arguments, "-S", s.ControlPath, "-o", "ControlMaster=no")
	}
	return append(arguments, s.Destination, line), nil
}

// call runs `agentport svc args...` and reads its answer.
func (s *ServiceRemote) call(ctx context.Context, timeout time.Duration, args []string) svc.Result {
	arguments, err := s.sshArguments(args)
	if err != nil {
		return svc.Result{V: svc.Version, Reason: svc.ReasonInvalid, Message: err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	run := s.Run
	if run == nil {
		run = runSSH
	}
	stdout, stderr, code, err := run(ctx, "ssh", arguments...)
	return classifyService(stdout, stderr, code, err)
}

// classifyService reads what the server answered. A JSON answer is used as
// it is; without one, the exit status and the error say why: exit 2 with
// `unknown command "svc"` is an agentport too old for svc (every release says
// so, in any language), 127 is no agentport at all, 255 is ssh failing.
func classifyService(stdout, stderr []byte, code int, err error) svc.Result {
	if err != nil {
		return svc.Result{V: svc.Version, Reason: ReasonUnreachable, Message: "the server could not be asked: " + err.Error()}
	}
	var answer svc.Result
	if json.Unmarshal(bytes.TrimSpace(stdout), &answer) == nil && answer.V == svc.Version {
		if len(answer.Lines) > svc.MaxTail {
			answer.Lines = answer.Lines[len(answer.Lines)-svc.MaxTail:]
		}
		return answer
	}
	detail := lastLine(stderr)
	switch {
	case code == 2 && bytes.Contains(stderr, []byte(`"svc"`)):
		return svc.Result{V: svc.Version, Reason: ReasonOutdated, Message: "the agentport on the server has no svc command; update it with agentport upgrade"}
	case code == 127:
		return svc.Result{V: svc.Version, Reason: ReasonNotInstalled, Message: "agentport was not found on the server: " + detail}
	case code == 255:
		return svc.Result{V: svc.Version, Reason: ReasonUnreachable, Message: "ssh could not reach the server: " + detail}
	}
	if detail == "" {
		detail = "agentport svc exited with status " + strconv.Itoa(code)
	}
	return svc.Result{V: svc.Version, Reason: svc.ReasonFailed, Message: detail}
}

// lastLine is the last non-empty line of output, cut to a readable length.
func lastLine(output []byte) string {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 500 {
		line = line[:500] + "…"
	}
	return line
}

// cappedBuffer keeps the first limit bytes written to it.
type cappedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); room > 0 {
		if len(p) > room {
			b.Buffer.Write(p[:room])
		} else {
			b.Buffer.Write(p)
		}
	}
	return len(p), nil
}

// exitStatus splits a finished command's error into its exit status, or an
// error when it has none.
func exitStatus(err error) (int, error) {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, err
}

func runSSH(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	stdout, stderr := &cappedBuffer{limit: maxServiceAnswer}, &cappedBuffer{limit: maxServiceStderr}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	code, err := exitStatus(cmd.Run())
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return stdout.Bytes(), stderr.Bytes(), code, err
}

// sshStream is a running ssh. Its stdin stays open: closing it, or killing
// ssh, ends the session, and the server's agentport svc then stops its log
// command (it watches its stdin).
type sshStream struct {
	cmd    *exec.Cmd
	stdout io.Reader
	stderr *cappedBuffer
}

func (s *sshStream) Stdout() io.Reader { return s.stdout }

func (s *sshStream) Wait() ([]byte, int, error) {
	code, err := exitStatus(s.cmd.Wait())
	return s.stderr.Bytes(), code, err
}

func startSSH(ctx context.Context, name string, args ...string) (RemoteStream, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := &cappedBuffer{limit: maxServiceStderr}
	cmd.Stderr = stderr
	cmd.Cancel = func() error {
		_ = stdin.Close()
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &sshStream{cmd: cmd, stdout: stdout, stderr: stderr}, nil
}

// --- panel API ----------------------------------------------------------------

// serviceQuery is a validated request of the panel: numbers and a hex id only.
type serviceQuery struct {
	Port        int    `json:"port"`
	ContainerID string `json:"container_id,omitempty"`
	PID         int    `json:"pid,omitempty"`
	Tail        int    `json:"-"`
	Since       int64  `json:"-"`
}

var decimal = regexp.MustCompile(`^[0-9]{1,13}$`)

func parseNumber(value string) (int64, error) {
	if !decimal.MatchString(value) {
		return 0, errors.New("not a number")
	}
	return strconv.ParseInt(value, 10, 64)
}

// parseServiceQuery reads port, container, pid, tail and since from the URL.
func parseServiceQuery(values url.Values) (serviceQuery, error) {
	var q serviceQuery
	port, err := parseNumber(values.Get("port"))
	if err != nil || !svc.ValidPort(int(port)) {
		return q, errors.New("port must be between 1 and 65535")
	}
	q.Port = int(port)
	if id := values.Get("container"); id != "" {
		q.ContainerID = id
	}
	if pid := values.Get("pid"); pid != "" {
		value, err := parseNumber(pid)
		if err != nil || !svc.ValidPID(int(value)) {
			return q, errors.New("pid must be a process id")
		}
		q.PID = int(value)
	}
	if tail := values.Get("tail"); tail != "" {
		value, err := parseNumber(tail)
		if err != nil || value < 1 {
			return q, errors.New("tail must be a positive number")
		}
		q.Tail = svc.ClampTail(int(min(value, int64(svc.MaxTail))))
	}
	if since := values.Get("since"); since != "" {
		value, err := parseNumber(since)
		if err != nil || !svc.ValidSince(value) {
			return q, errors.New("since must be a unix time in seconds")
		}
		q.Since = value
	}
	return q, q.validate()
}

func (q serviceQuery) validate() error {
	if !svc.ValidPort(q.Port) {
		return errors.New("port must be between 1 and 65535")
	}
	if q.ContainerID != "" && !svc.ValidContainerID(q.ContainerID) {
		return errors.New("container must be 12 to 64 lowercase hex digits")
	}
	if q.PID != 0 && !svc.ValidPID(q.PID) {
		return errors.New("pid must be a process id")
	}
	return nil
}

// args are the arguments of `agentport svc <action>` for q.
func (q serviceQuery) args(action string, extra ...string) []string {
	args := []string{action, "--port", strconv.Itoa(q.Port)}
	if q.ContainerID != "" {
		args = append(args, "--container", q.ContainerID)
	}
	if q.PID != 0 {
		args = append(args, "--pid", strconv.Itoa(q.PID))
	}
	return append(args, extra...)
}

type serviceError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeServiceError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(serviceError{Code: code, Message: message})
}

// serviceAPI serves the panel's service routes under /api/service:
//
//	GET  /logs?port=N[&container=ID|&pid=N][&tail=N]   the last lines (JSON)
//	GET  /logs/stream?port=N[...][&since=UNIX]          new lines (server-sent events)
//	GET  /target?port=N[...]                            what serves the port
//	POST /restart {"port":N,"container_id":ID|"pid":N}  restart it, after checking its owner
//
// They are reached only through the view token: the bridge relays nothing here.
func (c *ControlServer) serviceAPI(w http.ResponseWriter, r *http.Request, options ControlOptions, route string) {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeServiceError(w, http.StatusForbidden, "forbidden", "forbidden")
		return
	}
	method := map[string]string{"/logs": http.MethodGet, "/logs/stream": http.MethodGet, "/target": http.MethodGet, "/restart": http.MethodPost}[route]
	if method == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != method {
		writeServiceError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	if method == http.MethodPost && !panelRequestAllowed(r) {
		writeServiceError(w, http.StatusForbidden, "forbidden", "forbidden")
		return
	}
	var query serviceQuery
	var err error
	if method == http.MethodPost {
		err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&query)
		if err == nil {
			err = query.validate()
		}
		if err == nil && (query.ContainerID == "") == (query.PID == 0) {
			err = errors.New("restart needs container_id or pid, to check who owns the port")
		}
	} else {
		query, err = parseServiceQuery(r.URL.Query())
	}
	if err != nil {
		writeServiceError(w, http.StatusBadRequest, svc.ReasonInvalid, err.Error())
		return
	}
	if options.Service == nil {
		writeServiceError(w, http.StatusNotImplemented, "unavailable", "logs and restart are not available from this Companion")
		return
	}
	remote, err := options.Service()
	if err != nil {
		writeServiceError(w, http.StatusConflict, "unavailable", "the server profile could not be read")
		return
	}
	controller := http.NewResponseController(w)
	switch route {
	case "/logs":
		_ = controller.SetWriteDeadline(time.Now().Add(serviceTimeout + 10*time.Second))
		tail := query.Tail
		if tail == 0 {
			tail = svc.DefaultTail
		}
		writeJSON(w, remote.call(r.Context(), serviceTimeout, query.args("logs", "--tail", strconv.Itoa(tail), "--json")))
	case "/target":
		_ = controller.SetWriteDeadline(time.Now().Add(serviceTimeout + 10*time.Second))
		writeJSON(w, remote.call(r.Context(), serviceTimeout, query.args("resolve", "--json")))
	case "/restart":
		_ = controller.SetWriteDeadline(time.Now().Add(restartTimeout + 10*time.Second))
		writeJSON(w, remote.call(r.Context(), restartTimeout, query.args("restart", "--json")))
	case "/logs/stream":
		c.streamLogs(w, r, remote, query)
	}
}

// streamLogs follows the logs of a port as server-sent events: "lines" events
// carry a JSON array of new lines, and one "end" event says why the stream
// ended. When the panel goes away, the request's context ends, which kills the
// ssh session and, on the server, the log command with it.
func (c *ControlServer) streamLogs(w http.ResponseWriter, r *http.Request, remote *ServiceRemote, query serviceQuery) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeServiceError(w, http.StatusInternalServerError, "internal", "streaming unsupported")
		return
	}
	extra := []string{"--follow"}
	if query.Since != 0 {
		extra = append(extra, "--since", strconv.FormatInt(query.Since, 10))
	} else if query.Tail != 0 {
		extra = append(extra, "--tail", strconv.Itoa(query.Tail))
	}
	arguments, err := remote.sshArguments(query.args("logs", extra...))
	if err != nil {
		writeServiceError(w, http.StatusBadRequest, svc.ReasonInvalid, err.Error())
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	id, ok := c.logStreams.begin(cancel)
	if !ok {
		writeServiceError(w, http.StatusTooManyRequests, "too_many", "too many log streams are open")
		return
	}
	defer c.logStreams.end(id)
	start := remote.Start
	if start == nil {
		start = startSSH
	}
	stream, err := start(ctx, "ssh", arguments...)
	if err != nil {
		writeServiceError(w, http.StatusBadGateway, ReasonUnreachable, "the log stream could not start")
		return
	}
	// Stopping must kill ssh and reap it, whatever ends the stream.
	waited := false
	defer func() {
		cancel()
		if !waited {
			go func() { _, _, _ = stream.Wait() }()
		}
	}()

	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	lines := make(chan string, 1024)
	go readStreamLines(ctx, stream.Stdout(), lines)
	send := func(event string, data any) bool {
		payload, err := json.Marshal(data)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	ticker := time.NewTicker(streamFlush)
	defer ticker.Stop()
	keepAlive := time.NewTicker(keepAliveEvery)
	defer keepAlive.Stop()
	var batch []string
	for {
		select {
		case <-ctx.Done():
			return
		case line, open := <-lines:
			if !open {
				if len(batch) > 0 && !send("lines", batch) {
					return
				}
				stderr, code, err := stream.Wait()
				waited = true
				send("end", streamEnd(stderr, code, err))
				return
			}
			batch = append(batch, line)
			if len(batch) >= 500 {
				if !send("lines", batch) {
					return
				}
				batch = nil
			}
		case <-ticker.C:
			if len(batch) > 0 {
				if !send("lines", batch) {
					return
				}
				batch = nil
			}
		case <-keepAlive.C:
			if _, err := io.WriteString(w, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// keepAliveEvery keeps an idle log stream open through proxies.
const keepAliveEvery = 15 * time.Second

// streamEndEvent is the last event of a log stream.
type streamEndEvent struct {
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// streamEnd says why a follow ended: the server's log command ended (no
// reason), agentport svc refused it (exit 3: the port changed hands or has no
// logs), or the reason classifyService finds in the exit.
func streamEnd(stderr []byte, code int, err error) streamEndEvent {
	if err == nil && code == 0 {
		return streamEndEvent{}
	}
	if err == nil && code == 3 {
		return streamEndEvent{Reason: "unavailable", Message: lastLine(stderr)}
	}
	result := classifyService(nil, stderr, code, err)
	return streamEndEvent{Reason: result.Reason, Message: result.Message}
}

// readStreamLines sends each line of r, cut to maxStreamLine, until r ends
// or ctx does.
func readStreamLines(ctx context.Context, r io.Reader, lines chan<- string) {
	defer close(lines)
	reader := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	send := func() bool {
		select {
		case lines <- cutLine(line):
			line = line[:0]
			return true
		case <-ctx.Done():
			return false
		}
	}
	for {
		chunk, isPrefix, err := reader.ReadLine()
		if len(chunk) > 0 && len(line) <= maxStreamLine {
			line = append(line, chunk...)
		}
		if err != nil {
			if len(line) > 0 {
				send()
			}
			return
		}
		if !isPrefix && !send() {
			return
		}
	}
}

func cutLine(line []byte) string {
	text := strings.TrimRight(string(line), "\r")
	if len(text) > maxStreamLine {
		text = strings.ToValidUTF8(text[:maxStreamLine], "") + "…"
	}
	return text
}
