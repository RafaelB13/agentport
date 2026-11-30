// Package monitor watches the services behind the Companion's open forwards
// and tells the user when one goes down or comes back.
//
// A check connects to the local end of the forward. ssh accepts that
// connection on the host, then asks the server to dial the service; when the
// server's dial fails (nothing listens there any more), ssh closes the local
// socket at once. So a connection closed right away (EOF or reset) is the
// server-side dial failure, which is what "down" means here. A service that
// keeps the connection open (most wait for the client to speak) or greets
// first is up. The forward package does not report remote dial errors per
// port (the ControlMaster logs them without the port), so this is the
// signal it can use.
//
// A new state counts only after it is seen in two checks in a row, so one
// lost check never alerts. No check runs while the tunnel is down: the panel
// shows the tunnel's own state then, and the forwards keep their last state.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/rafaelb13/agentport/internal/i18n"
	"github.com/rafaelb13/agentport/internal/portsproto"
)

// Defaults of Options.
const (
	DefaultInterval  = 10 * time.Second
	DefaultJitter    = 2 * time.Second
	DefaultTimeout   = 2 * time.Second
	DefaultRateLimit = time.Minute
	// confirmations is how many checks in a row must agree before a state changes.
	confirmations = 2
)

// Target is one open forward to check.
type Target struct {
	Remote, Local int
	// Label is the user's name for the port, if any; it names the port in alerts.
	Label string
	Muted bool
}

// Options configures a Monitor. Targets and Publish are required; tests
// inject the clock, the probe and the notifier.
type Options struct {
	// Targets lists the forwards that are open now (not waiting for the tunnel).
	Targets func() []Target
	// TunnelUp reports whether the tunnel is connected. Nil means always.
	TunnelUp func() bool
	// Probe checks one local port; nil error means the service answers.
	Probe func(ctx context.Context, port int) error
	// Publish receives every state change (and a new error while down).
	Publish func(remote, local int, health portsproto.ForwardHealth)
	// Notify shows a desktop notification. Nil disables them.
	Notify func(title, body string) error
	// NotifyEnabled is the profile's "notify" setting. Nil means on.
	NotifyEnabled func() bool
	// OnError receives notification failures.
	OnError func(error)

	Now                func() time.Time
	Interval, Jitter   time.Duration
	Timeout, RateLimit time.Duration
}

// Monitor keeps the health state of every open forward. Check and Run are
// safe to call from any goroutine, though Run is meant to be the only caller.
type Monitor struct {
	opts Options

	mu         sync.Mutex
	tracks     map[int]*track // by remote port
	tunnelDown bool
}

// track is what the monitor knows about one forward.
type track struct {
	local   int
	state   string
	since   time.Time
	lastErr string
	// candidate is a state seen but not confirmed yet, and streak how many
	// checks in a row saw it.
	candidate string
	streak    int
	notified  time.Time
}

// New builds a Monitor with defaults applied.
func New(opts Options) *Monitor {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.Jitter < 0 {
		opts.Jitter = 0
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.RateLimit <= 0 {
		opts.RateLimit = DefaultRateLimit
	}
	if opts.Probe == nil {
		timeout := opts.Timeout
		opts.Probe = func(ctx context.Context, port int) error { return Probe(ctx, port, timeout) }
	}
	return &Monitor{opts: opts, tracks: map[int]*track{}}
}

// Run checks every interval (plus a random part of the jitter) until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	for {
		wait := m.opts.Interval
		if m.opts.Jitter > 0 {
			wait += rand.N(m.opts.Jitter)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		m.Check(ctx)
	}
}

// Check runs one round: every open forward is probed at once, then the
// results move the state machine. It does nothing while the tunnel is down,
// and skips the first round after it comes back, while forwards reopen.
func (m *Monitor) Check(ctx context.Context) {
	if m.opts.TunnelUp != nil && !m.opts.TunnelUp() {
		m.mu.Lock()
		m.tunnelDown = true
		for _, t := range m.tracks {
			t.candidate, t.streak = "", 0
		}
		m.mu.Unlock()
		return
	}
	m.mu.Lock()
	settling := m.tunnelDown
	m.tunnelDown = false
	m.mu.Unlock()
	if settling {
		return
	}

	targets := m.opts.Targets()
	results := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			probeCtx, cancel := context.WithTimeout(ctx, m.opts.Timeout+time.Second)
			defer cancel()
			results[i] = m.opts.Probe(probeCtx, target.Local)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[int]bool{}
	for i, target := range targets {
		seen[target.Remote] = true
		m.applyLocked(target, results[i])
	}
	for remote := range m.tracks {
		if !seen[remote] {
			delete(m.tracks, remote)
		}
	}
}

// applyLocked moves one forward's state machine with one probe result.
func (m *Monitor) applyLocked(target Target, result error) {
	now := m.opts.Now()
	t := m.tracks[target.Remote]
	if t == nil || t.local != target.Local {
		t = &track{local: target.Local, state: portsproto.HealthUnknown, since: now}
		m.tracks[target.Remote] = t
	}
	observed, message := portsproto.HealthUp, ""
	if result != nil {
		observed, message = portsproto.HealthDown, result.Error()
	}
	if observed == t.state {
		t.candidate, t.streak = "", 0
		if observed == portsproto.HealthDown && message != t.lastErr {
			t.lastErr = message
			m.publishLocked(target, t)
		}
		return
	}
	if observed == t.candidate {
		t.streak++
	} else {
		t.candidate, t.streak = observed, 1
	}
	// The first verdict on a new forward that answers needs no confirmation:
	// nothing is announced for it. Every other change needs two checks.
	need := confirmations
	if t.state == portsproto.HealthUnknown && observed == portsproto.HealthUp {
		need = 1
	}
	if t.streak < need {
		return
	}
	previous, downSince := t.state, t.since
	t.state, t.since, t.lastErr = observed, now, message
	t.candidate, t.streak = "", 0
	m.publishLocked(target, t)
	// Only a real change is announced: a forward opened while its service
	// does not run yet shows Down in the panel without an alert.
	switch {
	case previous == portsproto.HealthUp && observed == portsproto.HealthDown:
		m.notifyLocked(target, t, i18n.T("%s is down", portName(target)))
	case previous == portsproto.HealthDown && observed == portsproto.HealthUp:
		m.notifyLocked(target, t, i18n.T("%s is back up after %s", portName(target), FormatDuration(now.Sub(downSince))))
	}
}

func (m *Monitor) publishLocked(target Target, t *track) {
	m.opts.Publish(target.Remote, target.Local, portsproto.ForwardHealth{State: t.state, Since: t.since.UTC(), LastError: t.lastErr})
}

// notifyLocked shows body unless notifications are off, the port is muted, or
// this port already notified within the rate limit.
func (m *Monitor) notifyLocked(target Target, t *track, body string) {
	if m.opts.Notify == nil || target.Muted {
		return
	}
	if m.opts.NotifyEnabled != nil && !m.opts.NotifyEnabled() {
		return
	}
	now := m.opts.Now()
	if !t.notified.IsZero() && now.Sub(t.notified) < m.opts.RateLimit {
		return
	}
	t.notified = now
	if err := m.opts.Notify("agentport", body); err != nil && m.opts.OnError != nil {
		m.opts.OnError(fmt.Errorf("notify: %w", err))
	}
}

// Health returns the state of the forward on remote, for tests and callers
// that read it directly.
func (m *Monitor) Health(remote int) (portsproto.ForwardHealth, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tracks[remote]
	if t == nil {
		return portsproto.ForwardHealth{}, false
	}
	return portsproto.ForwardHealth{State: t.state, Since: t.since.UTC(), LastError: t.lastErr}, true
}

// portName names a port in an alert: "web (:3025)" or ":3025".
func portName(t Target) string {
	if t.Label != "" {
		return fmt.Sprintf("%s (:%d)", t.Label, t.Remote)
	}
	return ":" + strconv.Itoa(t.Remote)
}

// FormatDuration writes d briefly: "45 s", "2 min", "1 h 5 min".
func FormatDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	default:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
}

// ErrClosed is the down verdict for a connection the forward closed at once:
// the server could not reach anything on the remote port.
var ErrClosed = errors.New("connection closed by the server: nothing answers on the remote port")

// Probe connects to 127.0.0.1:port and waits up to timeout (in total) for the
// forward to close the connection. A refused connection means the forward
// itself is gone; a connection closed at once means the server could not
// reach the service. Data, or silence until the deadline, means it is up.
func Probe(ctx context.Context, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("nothing listens on localhost:%d: the forward is not open", port)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(deadline); err != nil {
		return err
	}
	var one [1]byte
	_, err = conn.Read(one[:])
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &netErr) && netErr.Timeout():
		return nil
	case errors.Is(err, io.EOF), errors.Is(err, syscall.ECONNRESET):
		return ErrClosed
	default:
		return err
	}
}
