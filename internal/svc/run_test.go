package svc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/portscan"
)

// TestHelperProcess is the fake docker, journalctl and systemctl: the tests
// run this test binary in its place. SVC_HELPER picks what it does.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("SVC_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "print":
		fmt.Fprint(os.Stdout, os.Getenv("SVC_STDOUT"))
		fmt.Fprint(os.Stderr, os.Getenv("SVC_STDERR"))
		code, _ := strconv.Atoi(os.Getenv("SVC_EXIT"))
		os.Exit(code)
	case "follow":
		// Writes a line every few milliseconds and never ends on its own.
		for i := 0; ; i++ {
			if _, err := fmt.Fprintf(os.Stdout, "2026-11-27T19:47:%02d.000000000Z tick %d\n", i%60, i); err != nil {
				os.Exit(3)
			}
			if i%3 == 0 {
				fmt.Fprintf(os.Stderr, "2026-11-27T19:47:%02d.500000000Z warn %d\n", i%60, i)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	os.Exit(0)
}

// recorder is a Runner.Exec that records each argv and runs the helper.
type recorder struct {
	mu   sync.Mutex
	runs [][]string
	env  []string
}

func (r *recorder) exec(ctx context.Context, name string, args ...string) *exec.Cmd {
	r.mu.Lock()
	r.runs = append(r.runs, append([]string{name}, args...))
	r.mu.Unlock()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), r.env...)
	return cmd
}

func (r *recorder) calls() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.runs...)
}

func printing(stdout, stderr string, code int) *recorder {
	return &recorder{env: []string{"SVC_HELPER=print", "SVC_STDOUT=" + stdout, "SVC_STDERR=" + stderr, "SVC_EXIT=" + strconv.Itoa(code)}}
}

func TestLogsMergesStreamsByTimeAndSetsTheCursor(t *testing.T) {
	stdout := "2026-11-27T19:47:48.100000000Z GET /\n2026-11-27T19:47:50.1Z GET /a\n2026-11-27T19:47:50.9Z GET /b\n"
	stderr := "2026-11-27T19:47:49.5Z warn slow\n2026-11-27T19:47:50.5Z error boom\n"
	rec := printing(stdout, stderr, 0)
	result := Runner{Exec: rec.exec}.Logs(context.Background(), dockerTarget, 200)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	want := []string{
		"2026-11-27T19:47:48.100000000Z GET /",
		"2026-11-27T19:47:49.5Z warn slow",
		"2026-11-27T19:47:50.1Z GET /a",
		"2026-11-27T19:47:50.5Z error boom",
		"2026-11-27T19:47:50.9Z GET /b",
	}
	if !reflect.DeepEqual(result.Lines, want) {
		t.Errorf("lines:\n got %q\nwant %q", result.Lines, want)
	}
	at, _ := time.Parse(time.RFC3339, "2026-11-27T19:47:50Z")
	if result.Cursor != at.Unix() || result.Boundary != 3 {
		t.Errorf("cursor %d boundary %d, want %d and 3", result.Cursor, result.Boundary, at.Unix())
	}
	if got := rec.calls(); len(got) != 1 || !reflect.DeepEqual(got[0], []string{"docker", "logs", "--tail", "200", "--timestamps", "4f2a9c1e7b3d"}) {
		t.Errorf("ran %q", got)
	}
	if result.Tail != 200 || result.V != Version || result.Target == nil || result.Target.ContainerID != "4f2a9c1e7b3d" {
		t.Errorf("result = %+v", result)
	}
}

func TestLogsOfAUnitKeepsJournalOrderAndTheHint(t *testing.T) {
	stdout := "2026-11-27T19:47:50+0000 host nginx[101]: start\n2026-11-27T19:47:51+0000 host nginx[101]: ready\n"
	rec := printing(stdout, "Hint: You are currently not seeing messages from other users and the system.\n", 0)
	now := time.Date(2026, 11, 27, 20, 0, 0, 0, time.UTC)
	result := Runner{Exec: rec.exec, Now: func() time.Time { return now }}.Logs(context.Background(), userTarget, 0)
	if !result.OK || len(result.Lines) != 2 || !strings.HasPrefix(result.Note, "Hint:") || result.Tail != DefaultTail {
		t.Fatalf("result = %+v", result)
	}
	if result.Cursor != time.Date(2026, 11, 27, 19, 47, 51, 0, time.UTC).Unix() || result.Boundary != 1 {
		t.Errorf("cursor %d boundary %d", result.Cursor, result.Boundary)
	}
	if got := rec.calls()[0]; !reflect.DeepEqual(got, []string{"journalctl", "--user", "-u", "web-dev.service", "-n", "200", "--no-pager", "-o", "short-iso"}) {
		t.Errorf("ran %q", got)
	}

	// An empty journal is no lines, with the server's clock as the cursor.
	empty := Runner{Exec: printing("-- No entries --\n", "", 0).exec, Now: func() time.Time { return now }}.Logs(context.Background(), systemTarget, 10)
	if !empty.OK || len(empty.Lines) != 0 || empty.Cursor != now.Unix() || empty.Boundary != 0 {
		t.Errorf("empty = %+v", empty)
	}
}

func TestLogsReportsAFailingCommandAndAMissingTool(t *testing.T) {
	result := Runner{Exec: printing("", "Error response from daemon: No such container: 4f2a9c1e7b3d\n", 1).exec}.Logs(context.Background(), dockerTarget, 5)
	if result.OK || result.Reason != ReasonFailed || !strings.Contains(result.Message, "No such container") {
		t.Errorf("failure = %+v", result)
	}
	missing := Runner{Exec: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "agentport-test-no-such-tool")
	}}.Logs(context.Background(), dockerTarget, 5)
	if missing.OK || missing.Reason != ReasonToolMissing {
		t.Errorf("missing tool = %+v", missing)
	}
	plain := Runner{Exec: printing("", "", 0).exec}.Logs(context.Background(), plainTarget, 5)
	if plain.OK || plain.Reason != ReasonPlainProcess || !strings.Contains(plain.Message, "terminal") {
		t.Errorf("plain process = %+v", plain)
	}
}

// A restart resolves the port again: when another container or process holds
// it now, nothing runs.
func TestRestartRefusesWhenThePortOwnerChanged(t *testing.T) {
	rec := printing("", "", 0)
	service := Service{
		Resolver: &Resolver{UID: 1000, Scan: fakeScan(
			portscan.Listener{Port: 5432, PID: 900, ContainerID: "aabbccddeeff", Container: "other-db", Engine: "docker"},
			portscan.Listener{Port: 3000, PID: 999, Process: "node"},
		), ProcRoot: fakeProc(t, map[int]string{999: "v2-user.txt"})},
		Runner: Runner{Exec: rec.exec},
	}
	changed := service.Restart(context.Background(), 5432, Expect{ContainerID: "4f2a9c1e7b3d"})
	if changed.OK || changed.Reason != ReasonOwnerChanged || changed.Target == nil || changed.Target.Container != "other-db" {
		t.Errorf("container changed = %+v", changed)
	}
	if moved := service.Restart(context.Background(), 3000, Expect{PID: 202}); moved.OK || moved.Reason != ReasonOwnerChanged {
		t.Errorf("pid changed = %+v", moved)
	}
	if gone := service.Restart(context.Background(), 6000, Expect{PID: 202}); gone.OK || gone.Reason != ReasonNotListening {
		t.Errorf("port free = %+v", gone)
	}
	if blind := service.Restart(context.Background(), 5432, Expect{}); blind.OK || blind.Reason != ReasonInvalid {
		t.Errorf("no expectation = %+v", blind)
	}
	if runs := rec.calls(); len(runs) != 0 {
		t.Fatalf("a refused restart ran %q", runs)
	}

	done := service.Restart(context.Background(), 5432, Expect{ContainerID: "aabbccddeeff"})
	if !done.OK {
		t.Fatalf("restart = %+v", done)
	}
	unit := service.Restart(context.Background(), 3000, Expect{PID: 999})
	if !unit.OK {
		t.Fatalf("unit restart = %+v", unit)
	}
	want := [][]string{{"docker", "restart", "aabbccddeeff"}, {"systemctl", "--user", "restart", "web-dev.service"}}
	if runs := rec.calls(); !reflect.DeepEqual(runs, want) {
		t.Errorf("ran %q, want %q", runs, want)
	}
}

func TestRestartOfASystemUnitOnlyGivesTheSudoCommand(t *testing.T) {
	rec := printing("", "", 0)
	service := Service{
		Resolver: &Resolver{Scan: fakeScan(portscan.Listener{Port: 80, PID: 101, Process: "nginx"}), ProcRoot: fakeProc(t, map[int]string{101: "v2-system.txt"})},
		Runner:   Runner{Exec: rec.exec},
	}
	result := service.Restart(context.Background(), 80, Expect{PID: 101})
	if result.OK || result.Reason != ReasonSystemUnit || result.Command != "sudo systemctl restart nginx.service" {
		t.Errorf("result = %+v", result)
	}
	if runs := rec.calls(); len(runs) != 0 {
		t.Errorf("ran %q", runs)
	}
}

func TestRestartReportsTheErrorOfAFailingCommand(t *testing.T) {
	result := Runner{Exec: printing("", "Error response from daemon: cannot restart container\n", 1).exec}.Restart(context.Background(), dockerTarget)
	if result.OK || result.Reason != ReasonFailed || !strings.Contains(result.Message, "cannot restart container") {
		t.Errorf("result = %+v", result)
	}
}

// syncBuffer is a bytes.Buffer safe for the follow's writer and the test.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Over SSH the follow ends when the Companion closes the session: the server
// closes the command's stdin, and the log command must be killed then.
func TestFollowStopsAndKillsTheLogCommandWhenStdinEnds(t *testing.T) {
	rec := &recorder{env: []string{"SVC_HELPER=follow"}}
	stdin, closeStdin := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- Runner{Exec: rec.exec}.Follow(context.Background(), dockerTarget, LogsOptions{Since: 1764272870}, out, stdin)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), "tick 3") || !strings.Contains(out.String(), "warn 3") {
		if time.Now().After(deadline) {
			t.Fatalf("no lines followed: %q", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = closeStdin.Close()
	select {
	case err := <-done:
		// Follow returns only after the command was waited for, so it is gone.
		if err != nil {
			t.Fatalf("follow = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the follow did not stop when stdin ended")
	}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if !strings.HasPrefix(line, "2026-11-27T19:47:") {
			t.Fatalf("a line was split or mixed: %q", line)
		}
	}
	if runs := rec.calls(); !reflect.DeepEqual(runs, [][]string{{"docker", "logs", "--follow", "--timestamps", "--since", "1764272870", "4f2a9c1e7b3d"}}) {
		t.Errorf("ran %q", runs)
	}
}

func TestFollowStopsWithItsContextAndRefusesPlainProcesses(t *testing.T) {
	rec := &recorder{env: []string{"SVC_HELPER=follow"}}
	ctx, cancel := context.WithCancel(context.Background())
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- Runner{Exec: rec.exec}.Follow(ctx, systemTarget, LogsOptions{}, out, nil) }()
	for !strings.Contains(out.String(), "tick 1") {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("follow = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the follow did not stop with its context")
	}
	if err := (Runner{Exec: rec.exec}).Follow(context.Background(), plainTarget, LogsOptions{}, io.Discard, nil); reasonOf(err) != ReasonPlainProcess {
		t.Errorf("plain process follow = %v", err)
	}
}

func TestOutputHelpersCapLinesAndKeepTheEnd(t *testing.T) {
	long := strings.Repeat("é", maxLineBytes)
	lines := splitLines([]byte("a\r\n" + long + "\n\n"))
	if len(lines) != 2 || lines[0] != "a" || len(lines[1]) > maxLineBytes+len("…") || !strings.HasSuffix(lines[1], "…") {
		t.Errorf("splitLines = %d lines, first %q, second len %d", len(lines), lines[0], len(lines[1]))
	}
	// The end is kept, and the line the cut fell in is dropped whole.
	buffer := &tailBuffer{limit: 15}
	_, _ = buffer.Write([]byte("line one\nline two\nline three\n"))
	if got := string(buffer.Bytes()); got != "line three\n" || !buffer.dropped {
		t.Errorf("tail buffer kept %q (dropped %v)", got, buffer.dropped)
	}
	small := &tailBuffer{limit: 100}
	_, _ = small.Write([]byte("a\nb\n"))
	if got := string(small.Bytes()); got != "a\nb\n" || small.dropped {
		t.Errorf("small buffer kept %q (dropped %v)", got, small.dropped)
	}
	if got, want := lastLines([]string{"a", "", "b", "c", "d"}, 3), "b c d"; got != want {
		t.Errorf("lastLines = %q, want %q", got, want)
	}
	if _, ok := lineTime("not a time"); ok {
		t.Error("lineTime read a time from plain text")
	}
	if at, ok := lineTime("2026-11-27T19:47:50-0300 host x: y"); !ok || at.UTC().Hour() != 22 {
		t.Errorf("short-iso with an offset = %v %v", at, ok)
	}
}
