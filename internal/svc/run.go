package svc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Timeouts of the commands that end on their own.
const (
	snapshotTimeout = 30 * time.Second
	restartTimeout  = 90 * time.Second
	// followWaitDelay bounds how long a stopped follow waits for its pipes.
	followWaitDelay = 2 * time.Second
)

// Output caps: one line, and what a snapshot keeps (the end of the output).
const (
	maxLineBytes   = 16 << 10
	maxOutputBytes = 8 << 20
	maxMessage     = 2 << 10
)

// noEntries is what journalctl prints for an empty journal; it is not a log line.
const noEntries = "-- No entries --"

// Result is the answer of `agentport svc --json`: whether it worked, and the
// lines, the target or the reason it did not.
type Result struct {
	V       int     `json:"v"`
	OK      bool    `json:"ok"`
	Reason  string  `json:"reason,omitempty"`
	Message string  `json:"message,omitempty"`
	Target  *Target `json:"target,omitempty"`
	// Lines are the last log lines, oldest first, with their timestamps.
	Lines []string `json:"lines,omitempty"`
	// Cursor is the unix second of the last line (or the server's clock when
	// there is none), and Boundary how many of the last lines fall in it. A
	// follow started with --since Cursor prints those Boundary lines again.
	Cursor    int64 `json:"cursor,omitempty"`
	Boundary  int   `json:"boundary,omitempty"`
	Tail      int   `json:"tail,omitempty"`
	Truncated bool  `json:"truncated,omitempty"`
	// Command is the command to run by hand: sudo for a system unit.
	Command string `json:"command,omitempty"`
	// Note is a remark of the log tool, such as journalctl's hint about permissions.
	Note string `json:"note,omitempty"`
}

// resultOf turns an error into a Result with its reason.
func resultOf(err error, target *Target) Result {
	result := Result{V: Version, Target: target, Reason: ReasonFailed, Message: err.Error()}
	var known *Error
	if errors.As(err, &known) {
		result.Reason = known.Reason
	}
	if result.Reason == ReasonSystemUnit && target != nil {
		result.Command = SudoRestart(target.Unit)
	}
	return result
}

// Runner runs the log and restart commands.
type Runner struct {
	// Exec builds a command; nil uses exec.CommandContext. Tests record the argv here.
	Exec func(ctx context.Context, name string, args ...string) *exec.Cmd
	// Now is the server's clock, for the cursor of an empty log.
	Now func() time.Time
}

func (r Runner) command(ctx context.Context, c Command) *exec.Cmd {
	if r.Exec != nil {
		return r.Exec(ctx, c.Name, c.Args...)
	}
	return exec.CommandContext(ctx, c.Name, c.Args...)
}

func (r Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Logs reads the last tail lines of t.
func (r Runner) Logs(ctx context.Context, t Target, tail int) Result {
	tail = ClampTail(tail)
	command, err := LogsCommand(t, LogsOptions{Tail: tail})
	if err != nil {
		return resultOf(err, &t)
	}
	ctx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	stdout, stderr := &tailBuffer{limit: maxOutputBytes}, &tailBuffer{limit: maxOutputBytes}
	cmd := r.command(ctx, command)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		return resultOf(commandError(ctx, command, err, stderr.Bytes()), &t)
	}
	outLines, errLines := splitLines(stdout.Bytes()), splitLines(stderr.Bytes())
	result := Result{V: Version, OK: true, Target: &t, Tail: tail, Truncated: stdout.dropped || stderr.dropped}
	if t.Kind == KindContainer {
		// docker logs writes the container's stdout and stderr to its own; the
		// timestamps put them back in order.
		result.Lines = mergeByTime(outLines, errLines)
	} else {
		result.Lines = outLines
		result.Note = firstLine(errLines)
	}
	result.Lines = dropNoEntries(result.Lines)
	if len(result.Lines) > tail {
		result.Lines = result.Lines[len(result.Lines)-tail:]
	}
	result.Cursor, result.Boundary = cursorOf(result.Lines, r.now())
	return result
}

// Follow prints the new lines of t to out until the command ends, ctx ends,
// or stdin reaches its end. Watching stdin is how a follow run over SSH stops:
// when the Companion closes the session, the server closes the command's
// stdin, and the log command is killed with it.
func (r Runner) Follow(ctx context.Context, t Target, opt LogsOptions, out io.Writer, stdin io.Reader) error {
	opt.Follow = true
	command, err := LogsCommand(t, opt)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if stdin != nil {
		go func() {
			_, _ = io.Copy(io.Discard, stdin)
			cancel()
		}()
	}
	cmd := r.command(ctx, command)
	cmd.WaitDelay = followWaitDelay
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return commandError(ctx, command, err, nil)
	}
	writer := &lineWriter{out: out, cancel: cancel}
	var wg sync.WaitGroup
	for _, pipe := range []io.Reader{stdout, stderr} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			writer.copyLines(pipe)
		}()
	}
	wg.Wait()
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil // stopped on purpose: stdin ended, or the caller gave up
	}
	if err != nil {
		return failure(ReasonFailed, "%s exited: %v", command.Name, err)
	}
	return nil
}

// Restart restarts t. A system unit is not restarted: the result carries the
// sudo command instead.
func (r Runner) Restart(ctx context.Context, t Target) Result {
	command, err := RestartCommand(t)
	if err != nil {
		return resultOf(err, &t)
	}
	ctx, cancel := context.WithTimeout(ctx, restartTimeout)
	defer cancel()
	stderr := &tailBuffer{limit: maxMessage * 4}
	cmd := r.command(ctx, command)
	cmd.Stdout, cmd.Stderr = io.Discard, stderr
	if err := cmd.Run(); err != nil {
		return resultOf(commandError(ctx, command, err, stderr.Bytes()), &t)
	}
	return Result{V: Version, OK: true, Target: &t}
}

// commandError explains a command that did not run or failed.
func commandError(ctx context.Context, command Command, err error, stderr []byte) error {
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return failure(ReasonToolMissing, "%s is not installed on the server", command.Name)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return failure(ReasonFailed, "%s did not finish in time", command.Name)
	}
	message := lastLines(splitLines(stderr), 3)
	if message == "" {
		message = err.Error()
	}
	return failure(ReasonFailed, "%s: %s", command.Name, message)
}

// Service resolves a port and runs the command for what serves it.
type Service struct {
	Resolver *Resolver
	Runner   Runner
}

// Resolve answers what serves port, checked against expect.
func (s Service) Resolve(ctx context.Context, port int, expect Expect) Result {
	target, err := s.target(ctx, port, expect)
	if err != nil {
		return resultOf(err, target)
	}
	return Result{V: Version, OK: true, Target: target}
}

// Logs reads the last lines of what serves port.
func (s Service) Logs(ctx context.Context, port int, expect Expect, tail int) Result {
	target, err := s.target(ctx, port, expect)
	if err != nil {
		return resultOf(err, target)
	}
	return s.Runner.Logs(ctx, *target, tail)
}

// Restart restarts what serves port. The caller must say who it expects there
// (a container id or a pid): the port is resolved again here and nothing is
// restarted when its owner changed.
func (s Service) Restart(ctx context.Context, port int, expect Expect) Result {
	if expect.ContainerID == "" && expect.PID == 0 {
		return resultOf(failure(ReasonInvalid, "restart needs --container ID or --pid N to check who owns the port"), nil)
	}
	target, err := s.target(ctx, port, expect)
	if err != nil {
		return resultOf(err, target)
	}
	return s.Runner.Restart(ctx, *target)
}

// target resolves port and checks expect. The target is returned with an
// owner-changed error, so the caller can say who owns the port now.
func (s Service) target(ctx context.Context, port int, expect Expect) (*Target, error) {
	resolver := s.Resolver
	if resolver == nil {
		resolver = NewResolver()
	}
	target, err := resolver.Resolve(ctx, port)
	if err != nil {
		return nil, err
	}
	if err := expect.Check(target); err != nil {
		return &target, err
	}
	return &target, nil
}

// --- output -----------------------------------------------------------------

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	data    []byte
	limit   int
	dropped bool
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if len(b.data) > 2*b.limit {
		b.trim()
	}
	return len(p), nil
}

func (b *tailBuffer) trim() {
	if len(b.data) <= b.limit {
		return
	}
	cut := len(b.data) - b.limit
	b.data = append(b.data[:0:0], b.data[cut:]...)
	b.dropped = true
}

// Bytes is what was kept. When the start was dropped, the cut line is dropped too.
func (b *tailBuffer) Bytes() []byte {
	b.trim()
	if b.dropped {
		if i := strings.IndexByte(string(b.data), '\n'); i >= 0 {
			return b.data[i+1:]
		}
	}
	return b.data
}

// splitLines splits output into lines without their line ends, each cut to
// maxLineBytes.
func splitLines(data []byte) []string {
	text := strings.TrimRight(string(data), "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = capLine(strings.TrimRight(line, "\r"))
	}
	return lines
}

func capLine(line string) string {
	if len(line) <= maxLineBytes {
		return line
	}
	cut := maxLineBytes
	for cut > 0 && !utf8Start(line[cut]) {
		cut--
	}
	return line[:cut] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func firstLine(lines []string) string {
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			return truncate(line, maxMessage)
		}
	}
	return ""
}

func lastLines(lines []string, n int) string {
	var kept []string
	for i := len(lines) - 1; i >= 0 && len(kept) < n; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			kept = append([]string{line}, kept...)
		}
	}
	return truncate(strings.Join(kept, " "), maxMessage)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return capLine(s[:n])
}

func dropNoEntries(lines []string) []string {
	kept := lines[:0]
	for _, line := range lines {
		if line != noEntries {
			kept = append(kept, line)
		}
	}
	return kept
}

// Timestamp layouts: docker's --timestamps (RFC 3339 with nanoseconds) and
// journalctl's short-iso ("2026-11-27T19:47:50+0000").
var timeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05-0700", time.RFC3339}

// lineTime reads the timestamp a log line starts with.
func lineTime(line string) (time.Time, bool) {
	first, _, _ := strings.Cut(line, " ")
	if len(first) < len("2006-01-02T15:04:05Z") || first[4] != '-' {
		return time.Time{}, false
	}
	for _, layout := range timeLayouts {
		if at, err := time.Parse(layout, first); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// lineTimes gives each line a time: its own, or that of the line before it.
func lineTimes(lines []string) []time.Time {
	times := make([]time.Time, len(lines))
	var last time.Time
	for i, line := range lines {
		if at, ok := lineTime(line); ok {
			last = at
		}
		times[i] = last
	}
	return times
}

// mergeByTime merges two streams that are each in time order, keeping the
// order of each; on a tie the first stream comes first.
func mergeByTime(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	ta, tb := lineTimes(a), lineTimes(b)
	merged := make([]string, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if tb[j].Before(ta[i]) {
			merged = append(merged, b[j])
			j++
		} else {
			merged = append(merged, a[i])
			i++
		}
	}
	merged = append(merged, a[i:]...)
	return append(merged, b[j:]...)
}

// cursorOf is the unix second of the last timed line and how many of the last
// lines fall in that second. Without a timed line it is now, and none do.
func cursorOf(lines []string, now time.Time) (int64, int) {
	times := lineTimes(lines)
	if len(times) == 0 || times[len(times)-1].IsZero() {
		return now.Unix(), 0
	}
	cursor := times[len(times)-1].Unix()
	boundary := 0
	for i := len(times) - 1; i >= 0 && times[i].Unix() == cursor; i-- {
		boundary++
	}
	return cursor, boundary
}

// lineWriter writes whole lines from several readers to one writer.
type lineWriter struct {
	mu     sync.Mutex
	out    io.Writer
	cancel context.CancelFunc
	failed bool
}

// copyLines copies the lines of r, each cut to maxLineBytes, until r ends.
// A write that fails stops the follow.
func (w *lineWriter) copyLines(r io.Reader) {
	reader := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	for {
		chunk, isPrefix, err := reader.ReadLine()
		if len(chunk) > 0 && len(line) <= maxLineBytes {
			line = append(line, chunk...)
		}
		if err != nil {
			if len(line) > 0 {
				w.write(string(line))
			}
			return
		}
		if isPrefix {
			continue
		}
		w.write(string(line))
		line = line[:0]
	}
}

func (w *lineWriter) write(line string) {
	line = capLine(strings.TrimRight(line, "\r"))
	if line == noEntries {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failed {
		return
	}
	if _, err := fmt.Fprintln(w.out, line); err != nil {
		w.failed = true
		w.cancel()
	}
}
