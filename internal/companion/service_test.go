package companion

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/svc"
)

// fakeRemote stands in for ssh: it records each remote command line and
// answers what the test set.
type fakeRemote struct {
	mu     sync.Mutex
	lines  []string // the remote command line of each call
	stdout string
	stderr string
	code   int
	err    error
}

func (f *fakeRemote) run(_ context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "ssh" {
		return nil, nil, 0, errors.New("not ssh")
	}
	f.lines = append(f.lines, args[len(args)-1])
	return []byte(f.stdout), []byte(f.stderr), f.code, f.err
}

func (f *fakeRemote) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lines...)
}

func remoteLine(args string) string {
	return `sh -lc 'PATH="$HOME/.local/bin:$PATH" exec agentport svc ` + args + `'`
}

func startServiceControl(t *testing.T, remote *ServiceRemote) *ControlServer {
	t.Helper()
	control, err := StartControlWith(ControlOptions{
		Profile: "dev",
		Status:  func() any { return map[string]any{} },
		Stop:    func() {},
		Service: func() (*ServiceRemote, error) { return remote, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = control.Close() })
	return control
}

func serviceURL(control *ControlServer, path string) string {
	return "http://" + control.State.Address + "/view/" + control.State.ViewToken + "/api/service" + path
}

func getJSON(t *testing.T, url string, out any) int {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if out != nil {
		if err := json.NewDecoder(response.Body).Decode(out); err != nil {
			t.Fatalf("decode %s: %v", url, err)
		}
	}
	return response.StatusCode
}

func TestSvcCommandLineAcceptsOnlyFlagsNumbersAndHexIDs(t *testing.T) {
	line, err := svcCommandLine([]string{"logs", "--port", "5432", "--container", "4f2a9c1e7b3d", "--tail", "200", "--json"})
	if err != nil || line != remoteLine("logs --port 5432 --container 4f2a9c1e7b3d --tail 200 --json") {
		t.Fatalf("line = %q, %v", line, err)
	}
	for _, bad := range []string{"", "a b", "x;id", "$(id)", "`id`", "'", `"`, "a|b", "A1", "../x", "-x", "--", "--Port", "a\nb", "~"} {
		if _, err := svcCommandLine([]string{"logs", bad}); err == nil {
			t.Errorf("argument %q was accepted", bad)
		}
	}
}

func TestServiceSSHArgumentsUseTheControlMaster(t *testing.T) {
	remote := &ServiceRemote{Destination: "dev@box", ControlPath: "/tmp/ctl", IdentityFile: "/keys/id"}
	got, err := remote.sshArguments([]string{"resolve", "--port", "22", "--json"})
	want := []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-i", "/keys/id", "-o", "IdentitiesOnly=yes",
		"-S", "/tmp/ctl", "-o", "ControlMaster=no", "dev@box", remoteLine("resolve --port 22 --json")}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := (&ServiceRemote{Destination: "-oProxyCommand=x"}).sshArguments([]string{"logs"}); err == nil {
		t.Error("a destination that looks like an option was accepted")
	}
}

func TestClassifyServiceTellsAnOldServerFromOtherFailures(t *testing.T) {
	answer := `{"v":1,"ok":false,"reason":"plain_process","message":"python3 (pid 4) is a plain process"}`
	if got := classifyService([]byte(answer), nil, 3, nil); got.Reason != svc.ReasonPlainProcess || got.OK {
		t.Errorf("JSON answer = %+v", got)
	}
	cases := []struct {
		stderr string
		code   int
		err    error
		reason string
	}{
		{"unknown command \"svc\"; run \"agentport help\" to list the commands\n", 2, nil, ReasonOutdated},
		{"comando desconhecido \"svc\"; rode \"agentport help\" para listar os comandos\n", 2, nil, ReasonOutdated},
		{"sh: 1: agentport: not found\n", 127, nil, ReasonNotInstalled},
		{"ssh: connect to host box port 22: Connection refused\n", 255, nil, ReasonUnreachable},
		{"", 0, context.DeadlineExceeded, ReasonUnreachable},
		{"usage: something else\n", 2, nil, svc.ReasonFailed},
		{"panic: boom\n", 1, nil, svc.ReasonFailed},
	}
	for _, c := range cases {
		if got := classifyService([]byte("not json"), []byte(c.stderr), c.code, c.err); got.Reason != c.reason || got.OK || got.Message == "" {
			t.Errorf("stderr %q code %d: got %+v, want %s", c.stderr, c.code, got, c.reason)
		}
	}
}

func TestServiceLogsAPIPassesOnlyValidatedValues(t *testing.T) {
	fake := &fakeRemote{stdout: `{"v":1,"ok":true,"target":{"kind":"container","port":5432,"container_id":"4f2a9c1e7b3d","container":"shop-db-1"},"lines":["2026-11-27T19:47:50Z ready"],"cursor":1764272870,"boundary":1,"tail":200}`}
	control := startServiceControl(t, &ServiceRemote{Destination: "dev@box", Run: fake.run})
	var result svc.Result
	if status := getJSON(t, serviceURL(control, "/logs?port=5432&container=4f2a9c1e7b3d"), &result); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if !result.OK || len(result.Lines) != 1 || result.Target.Container != "shop-db-1" || result.Cursor != 1764272870 {
		t.Fatalf("result = %+v", result)
	}
	getJSON(t, serviceURL(control, "/logs?port=80&pid=101&tail=99999"), &result)
	getJSON(t, serviceURL(control, "/target?port=3000"), &result)
	want := []string{
		remoteLine("logs --port 5432 --container 4f2a9c1e7b3d --tail 200 --json"),
		remoteLine("logs --port 80 --pid 101 --tail 5000 --json"),
		remoteLine("resolve --port 3000 --json"),
	}
	if got := fake.calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("remote lines:\n got %q\nwant %q", got, want)
	}

	for _, query := range []string{"", "port=", "port=abc", "port=0", "port=65536", "port=+80", "port=80%3Bid", "port=80&container=XYZ",
		"port=80&container=4f2a9c1e7b3d%3Bid", "port=80&container=--privileged", "port=80&pid=-1", "port=80&pid=x", "port=80&tail=0",
		"port=80&tail=-5", "port=80&since=abc"} {
		var failure serviceError
		if status := getJSON(t, serviceURL(control, "/logs?"+query), &failure); status != http.StatusBadRequest || failure.Code != svc.ReasonInvalid {
			t.Errorf("query %q: status %d %+v", query, status, failure)
		}
	}
	if got := fake.calls(); len(got) != 3 {
		t.Fatalf("an invalid request reached the server: %q", got[3:])
	}
}

func TestServiceLogsAPIReportsNotAvailableAndAnOldServer(t *testing.T) {
	fake := &fakeRemote{stdout: `{"v":1,"ok":false,"reason":"plain_process","message":"python3 (pid 404) is a plain process","target":{"kind":"process","port":5000,"pid":404}}`, code: 3}
	control := startServiceControl(t, &ServiceRemote{Destination: "dev@box", Run: fake.run})
	var result svc.Result
	getJSON(t, serviceURL(control, "/logs?port=5000"), &result)
	if result.OK || result.Reason != svc.ReasonPlainProcess || result.Target == nil || result.Target.PID != 404 {
		t.Fatalf("plain process = %+v", result)
	}
	fake.mu.Lock()
	fake.stdout, fake.stderr, fake.code = "", "unknown command \"svc\"; run \"agentport help\" to list the commands\n", 2
	fake.mu.Unlock()
	if status := getJSON(t, serviceURL(control, "/logs?port=5000"), &result); status != http.StatusOK || result.Reason != ReasonOutdated {
		t.Fatalf("old server: status %d %+v", status, result)
	}
}

func postService(t *testing.T, control *ControlServer, body string, headers map[string]string) (int, svc.Result) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, serviceURL(control, "/restart"), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var result svc.Result
	_ = json.NewDecoder(response.Body).Decode(&result)
	return response.StatusCode, result
}

func TestServiceRestartAPIChecksTheOwnerAndTheOrigin(t *testing.T) {
	fake := &fakeRemote{stdout: `{"v":1,"ok":true,"target":{"kind":"container","port":5432,"container_id":"4f2a9c1e7b3d"}}`}
	control := startServiceControl(t, &ServiceRemote{Destination: "dev@box", Run: fake.run})
	if status, result := postService(t, control, `{"port":5432,"container_id":"4f2a9c1e7b3d"}`, nil); status != http.StatusOK || !result.OK {
		t.Fatalf("restart: %d %+v", status, result)
	}
	if status, _ := postService(t, control, `{"port":3000,"pid":202}`, nil); status != http.StatusOK {
		t.Fatalf("restart by pid: %d", status)
	}
	refused := []struct {
		body    string
		headers map[string]string
		status  int
	}{
		{`{"port":5432}`, nil, http.StatusBadRequest},
		{`{"port":5432,"container_id":"4f2a9c1e7b3d","pid":3}`, nil, http.StatusBadRequest},
		{`{"port":0,"pid":3}`, nil, http.StatusBadRequest},
		{`{"port":5432,"container_id":"4f2a9c1e7b3d; reboot"}`, nil, http.StatusBadRequest},
		{`{"port":"5432","pid":3}`, nil, http.StatusBadRequest},
		{`{"port":5432,"pid":3}`, map[string]string{"Content-Type": "text/plain"}, http.StatusForbidden},
		{`{"port":5432,"pid":3}`, map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
	}
	for _, c := range refused {
		if status, _ := postService(t, control, c.body, c.headers); status != c.status {
			t.Errorf("%s %v: status %d, want %d", c.body, c.headers, status, c.status)
		}
	}
	if status := getJSON(t, serviceURL(control, "/restart?port=5432&container=4f2a9c1e7b3d"), nil); status != http.StatusMethodNotAllowed {
		t.Errorf("GET restart: %d", status)
	}
	want := []string{remoteLine("restart --port 5432 --container 4f2a9c1e7b3d --json"), remoteLine("restart --port 3000 --pid 202 --json")}
	if got := fake.calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("remote lines:\n got %q\nwant %q", got, want)
	}
}

// The service routes live under the view token only: the control token's
// /v1/ports API, which the bridge relays to agents, has none of them.
func TestServiceAPIIsOnlyUnderTheViewToken(t *testing.T) {
	fake := &fakeRemote{stdout: `{"v":1,"ok":true}`}
	control := startServiceControl(t, &ServiceRemote{Destination: "dev@box", Run: fake.run})
	wrong := "http://" + control.State.Address + "/view/not-the-token/api/service/logs?port=80"
	if status := getJSON(t, wrong, nil); status != http.StatusNotFound {
		t.Errorf("wrong view token: %d", status)
	}
	request, _ := http.NewRequest(http.MethodGet, "http://"+control.State.Address+"/v1/ports/service/logs?port=80", nil)
	request.Header.Set("Authorization", "Bearer "+control.State.ControlToken)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode == http.StatusOK {
		t.Error("the control API serves the service routes")
	}
	if got := fake.calls(); len(got) != 0 {
		t.Errorf("reached the server: %q", got)
	}
}

// fakeStream is a follow on the server: it prints lines until it is stopped.
type fakeStream struct {
	out     *io.PipeReader
	done    chan struct{}
	stderr  string
	code    int
	stopped chan struct{} // closed when the Companion stopped it (context cancelled)
}

func (f *fakeStream) Stdout() io.Reader { return f.out }

func (f *fakeStream) Wait() ([]byte, int, error) {
	<-f.done
	return []byte(f.stderr), f.code, nil
}

// fakeStarter starts fake follows. With lines > 0 a follow prints that many
// lines and ends on its own with code and stderr.
type fakeStarter struct {
	mu      sync.Mutex
	streams []*fakeStream
	args    [][]string
	lines   int
	code    int
	stderr  string
}

func (s *fakeStarter) start(ctx context.Context, name string, args ...string) (RemoteStream, error) {
	reader, writer := io.Pipe()
	stream := &fakeStream{out: reader, done: make(chan struct{}), stopped: make(chan struct{}), code: s.code, stderr: s.stderr}
	s.mu.Lock()
	s.streams = append(s.streams, stream)
	s.args = append(s.args, append([]string{name}, args...))
	s.mu.Unlock()
	go func() {
		defer close(stream.done)
		for i := 0; s.lines == 0 || i < s.lines; i++ {
			select {
			case <-ctx.Done():
				close(stream.stopped)
				_ = writer.Close()
				return
			default:
			}
			if _, err := fmt.Fprintf(writer, "2026-11-27T19:47:50Z line %d\n", i); err != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = writer.Close()
	}()
	return stream, nil
}

func (s *fakeStarter) last() *fakeStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams[len(s.streams)-1]
}

// readEvents reads server-sent events until stop returns true.
func readEvents(t *testing.T, body io.Reader, stop func(event, data string) bool) {
	t.Helper()
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	event := ""
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if stop(event, strings.TrimPrefix(line, "data: ")) {
				return
			}
		}
	}
	t.Fatalf("the stream ended early: %v", scanner.Err())
}

func TestLogStreamFollowsAndKillsTheRemoteCommandWhenThePanelLeaves(t *testing.T) {
	starter := &fakeStarter{}
	control := startServiceControl(t, &ServiceRemote{Destination: "dev@box", ControlPath: "/tmp/ctl", Start: starter.start})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, serviceURL(control, "/logs/stream?port=5432&container=4f2a9c1e7b3d&since=1764272870"), nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d type %q", response.StatusCode, response.Header.Get("Content-Type"))
	}
	seen := 0
	readEvents(t, response.Body, func(event, data string) bool {
		if event != "lines" {
			t.Fatalf("event %q %s", event, data)
		}
		var lines []string
		if err := json.Unmarshal([]byte(data), &lines); err != nil {
			t.Fatal(err)
		}
		seen += len(lines)
		return seen >= 5
	})
	args := starter.args[0]
	if args[len(args)-1] != remoteLine("logs --port 5432 --container 4f2a9c1e7b3d --follow --since 1764272870") || args[0] != "ssh" {
		t.Fatalf("started %q", args)
	}
	// The panel closes the dialog: the request ends, and the server command must be stopped.
	cancel()
	select {
	case <-starter.last().stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the remote follow was not stopped when the panel left")
	}
}

func TestLogStreamEndsWithTheReasonOfTheServer(t *testing.T) {
	cases := []struct {
		starter *fakeStarter
		reason  string
	}{
		{&fakeStarter{lines: 3}, ""},
		{&fakeStarter{lines: 1, code: 2, stderr: "unknown command \"svc\"; run \"agentport help\" to list the commands\n"}, ReasonOutdated},
		{&fakeStarter{lines: 1, code: 3, stderr: "The port changed hands; nothing was done: port 5432 is no longer served by container 4f2a9c1e7b3d\n"}, "unavailable"},
		{&fakeStarter{lines: 1, code: 255, stderr: "ssh: Connection refused\n"}, ReasonUnreachable},
	}
	for _, c := range cases {
		control := startServiceControl(t, &ServiceRemote{Destination: "dev@box", Start: c.starter.start})
		response, err := http.Get(serviceURL(control, "/logs/stream?port=5432&tail=50"))
		if err != nil {
			t.Fatal(err)
		}
		var end streamEndEvent
		readEvents(t, response.Body, func(event, data string) bool {
			if event == "end" {
				_ = json.Unmarshal([]byte(data), &end)
				return true
			}
			return false
		})
		response.Body.Close()
		if end.Reason != c.reason || (c.reason != "" && end.Message == "") {
			t.Errorf("code %d: end = %+v, want reason %q", c.starter.code, end, c.reason)
		}
		if got := c.starter.args[0]; got[len(got)-1] != remoteLine("logs --port 5432 --follow --tail 50") {
			t.Errorf("started %q", got)
		}
	}
}

func TestLogStreamsAreBoundedAndEndWithTheCompanion(t *testing.T) {
	starter := &fakeStarter{}
	control := startServiceControl(t, &ServiceRemote{Destination: "dev@box", Start: starter.start})
	var bodies []io.ReadCloser
	for i := 0; i < maxLogStreams; i++ {
		response, err := http.Get(serviceURL(control, "/logs/stream?port=5432"))
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, response.Body)
		readEvents(t, response.Body, func(event, _ string) bool { return event == "lines" })
	}
	defer func() {
		for _, body := range bodies {
			body.Close()
		}
	}()
	response, err := http.Get(serviceURL(control, "/logs/stream?port=5432"))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("stream %d: status %d", maxLogStreams+1, response.StatusCode)
	}
	_ = control.Close()
	for i, stream := range starter.streams {
		select {
		case <-stream.stopped:
		case <-time.After(5 * time.Second):
			t.Fatalf("stream %d was not stopped with the Companion", i)
		}
	}
}
