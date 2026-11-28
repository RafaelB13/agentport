package monitor

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/portsproto"
)

// fake drives a Monitor: a settable clock, a probe answer per local port, a
// tunnel switch, and records of what was published and notified.
type fake struct {
	mu        sync.Mutex
	now       time.Time
	down      map[int]error // local port -> probe error
	tunnelUp  bool
	notifyOn  bool
	probes    int
	published []portsproto.ForwardHealth
	notes     []string
	targets   []Target
}

func newFake(targets ...Target) *fake {
	return &fake{now: time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC), down: map[int]error{}, tunnelUp: true, notifyOn: true, targets: targets}
}

func (f *fake) monitor() *Monitor {
	return New(Options{
		Targets: func() []Target {
			f.mu.Lock()
			defer f.mu.Unlock()
			return append([]Target(nil), f.targets...)
		},
		TunnelUp: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.tunnelUp
		},
		Probe: func(_ context.Context, port int) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.probes++
			return f.down[port]
		},
		Publish: func(_, _ int, h portsproto.ForwardHealth) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.published = append(f.published, h)
		},
		Notify: func(title, body string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.notes = append(f.notes, title+": "+body)
			return nil
		},
		NotifyEnabled: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.notifyOn
		},
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
	})
}

func (f *fake) set(fn func(*fake)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fake) advance(d time.Duration) { f.set(func(f *fake) { f.now = f.now.Add(d) }) }

func (f *fake) notifications() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.notes...)
}

var errRefused = errors.New("connection closed by the server")

// tick advances the clock by one interval and runs one round.
func tick(f *fake, m *Monitor) {
	f.advance(10 * time.Second)
	m.Check(context.Background())
}

func state(t *testing.T, m *Monitor, remote int) portsproto.ForwardHealth {
	t.Helper()
	h, ok := m.Health(remote)
	if !ok {
		t.Fatalf("no health for :%d", remote)
	}
	return h
}

func TestANewForwardThatAnswersIsUpAtOnceWithoutAnAlert(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025, Label: "next-server"})
	m := f.monitor()
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthUp {
		t.Fatalf("state = %+v", h)
	}
	if notes := f.notifications(); len(notes) != 0 {
		t.Fatalf("notified %v", notes)
	}
}

func TestASingleFailureDoesNotAlert(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025, Label: "next-server"})
	m := f.monitor()
	tick(f, m)
	f.set(func(f *fake) { f.down[3025] = errRefused })
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthUp {
		t.Fatalf("one failure changed the state: %+v", h)
	}
	f.set(func(f *fake) { delete(f.down, 3025) })
	tick(f, m)
	f.set(func(f *fake) { f.down[3025] = errRefused })
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthUp {
		t.Fatalf("two failures that were not in a row changed the state: %+v", h)
	}
	if notes := f.notifications(); len(notes) != 0 {
		t.Fatalf("notified %v", notes)
	}
}

func TestDownThenUpIsConfirmedAndAnnounced(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025, Label: "next-server"})
	m := f.monitor()
	tick(f, m)
	f.set(func(f *fake) { f.down[3025] = errRefused })
	tick(f, m)
	tick(f, m)
	h := state(t, m, 3025)
	if h.State != portsproto.HealthDown || h.LastError != errRefused.Error() || !h.Since.Equal(f.now) {
		t.Fatalf("after two failures = %+v", h)
	}
	notes := f.notifications()
	if len(notes) != 1 || notes[0] != "agentport: next-server (:3025) is down" {
		t.Fatalf("notes = %v", notes)
	}
	// Two minutes later the service answers again, twice.
	f.advance(2*time.Minute - 10*time.Second)
	f.set(func(f *fake) { delete(f.down, 3025) })
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthDown {
		t.Fatalf("one success brought it back: %+v", h)
	}
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthUp || h.LastError != "" {
		t.Fatalf("after two successes = %+v", h)
	}
	notes = f.notifications()
	if len(notes) != 2 || notes[1] != "agentport: next-server (:3025) is back up after 2 min" {
		t.Fatalf("notes = %v", notes)
	}
}

func TestAForwardOpenedBeforeItsServiceIsDownWithoutAnAlert(t *testing.T) {
	f := newFake(Target{Remote: 8080, Local: 8080})
	f.down[8080] = errRefused
	m := f.monitor()
	tick(f, m)
	if h := state(t, m, 8080); h.State != portsproto.HealthUnknown {
		t.Fatalf("one failure on a new forward = %+v", h)
	}
	tick(f, m)
	if h := state(t, m, 8080); h.State != portsproto.HealthDown {
		t.Fatalf("two failures on a new forward = %+v", h)
	}
	if notes := f.notifications(); len(notes) != 0 {
		t.Fatalf("notified %v", notes)
	}
	// It then starts: that is not a recovery the user waits for, but it is one.
	f.set(func(f *fake) { delete(f.down, 8080) })
	tick(f, m)
	tick(f, m)
	if notes := f.notifications(); len(notes) != 1 || !strings.Contains(notes[0], ":8080 is back up") {
		t.Fatalf("notes = %v", notes)
	}
}

func TestNoCheckRunsWhileTheTunnelIsDown(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025})
	m := f.monitor()
	tick(f, m)
	f.set(func(f *fake) {
		f.tunnelUp = false
		f.down[3025] = errRefused
		f.probes = 0
	})
	for range 5 {
		tick(f, m)
	}
	if f.probes != 0 {
		t.Fatalf("%d probes while the tunnel was down", f.probes)
	}
	if h := state(t, m, 3025); h.State != portsproto.HealthUp {
		t.Fatalf("state changed while the tunnel was down: %+v", h)
	}
	// The first round after the tunnel is back is skipped while forwards reopen.
	f.set(func(f *fake) { f.tunnelUp = true })
	tick(f, m)
	if f.probes != 0 {
		t.Fatalf("%d probes in the settling round", f.probes)
	}
	tick(f, m)
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthDown {
		t.Fatalf("state after the tunnel came back = %+v", h)
	}
}

func TestAFailureBeforeTheTunnelDropsDoesNotCountAfter(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025})
	m := f.monitor()
	tick(f, m)
	f.set(func(f *fake) { f.down[3025] = errRefused })
	tick(f, m) // one failure, not confirmed
	f.set(func(f *fake) { f.tunnelUp = false })
	tick(f, m)
	f.set(func(f *fake) { f.tunnelUp = true })
	tick(f, m) // settling
	tick(f, m) // one failure again
	if h := state(t, m, 3025); h.State != portsproto.HealthUp {
		t.Fatalf("the streak survived the tunnel drop: %+v", h)
	}
}

func TestNotificationsAreRateLimitedPerPort(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025}, Target{Remote: 5432, Local: 5432})
	m := f.monitor()
	tick(f, m)
	flap := func(down bool) {
		f.set(func(f *fake) {
			if down {
				f.down[3025] = errRefused
			} else {
				delete(f.down, 3025)
			}
		})
		f.advance(time.Second)
		m.Check(context.Background())
		f.advance(time.Second)
		m.Check(context.Background())
	}
	flap(true)  // down: notified
	flap(false) // up 2 s later: within the minute, silent
	flap(true)  // down again: silent
	if h := state(t, m, 3025); h.State != portsproto.HealthDown {
		t.Fatalf("state = %+v", h)
	}
	if notes := f.notifications(); len(notes) != 1 {
		t.Fatalf("notes = %v", notes)
	}
	// Another port is not held back by the first one.
	f.set(func(f *fake) { f.down[5432] = errRefused })
	tick(f, m)
	tick(f, m)
	if notes := f.notifications(); len(notes) != 2 || !strings.Contains(notes[1], ":5432") {
		t.Fatalf("notes = %v", notes)
	}
	// After a minute, the first port may notify again.
	f.advance(time.Minute)
	flap(false)
	if notes := f.notifications(); len(notes) != 3 || !strings.Contains(notes[2], ":3025 is back up") {
		t.Fatalf("notes = %v", notes)
	}
}

func TestAMutedPortChangesStateWithoutAnAlert(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025, Muted: true})
	m := f.monitor()
	tick(f, m)
	f.set(func(f *fake) { f.down[3025] = errRefused })
	tick(f, m)
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthDown {
		t.Fatalf("state = %+v", h)
	}
	if notes := f.notifications(); len(notes) != 0 {
		t.Fatalf("muted port notified %v", notes)
	}
	if len(f.published) != 2 {
		t.Fatalf("published = %+v, want up then down", f.published)
	}
}

func TestTheNotifySettingTurnsAlertsOff(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025})
	f.notifyOn = false
	m := f.monitor()
	tick(f, m)
	f.set(func(f *fake) { f.down[3025] = errRefused })
	tick(f, m)
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthDown {
		t.Fatalf("state = %+v", h)
	}
	if notes := f.notifications(); len(notes) != 0 {
		t.Fatalf("notified with the setting off: %v", notes)
	}
}

func TestANewErrorWhileDownIsPublishedAndAClosedForwardIsForgotten(t *testing.T) {
	f := newFake(Target{Remote: 3025, Local: 3025})
	f.down[3025] = errRefused
	m := f.monitor()
	tick(f, m)
	tick(f, m)
	f.set(func(f *fake) { f.down[3025] = errors.New("other") })
	tick(f, m)
	if h := state(t, m, 3025); h.LastError != "other" || len(f.published) != 2 {
		t.Fatalf("health = %+v, published = %+v", h, f.published)
	}
	// A forward moved to another local port starts over.
	f.set(func(f *fake) { f.targets = []Target{{Remote: 3025, Local: 3026}} })
	tick(f, m)
	if h := state(t, m, 3025); h.State != portsproto.HealthUp {
		t.Fatalf("moved forward = %+v", h)
	}
	f.set(func(f *fake) { f.targets = nil })
	tick(f, m)
	if _, ok := m.Health(3025); ok {
		t.Fatal("a closed forward is still tracked")
	}
}

func TestRunChecksUntilCancelled(t *testing.T) {
	var probes atomic.Int32
	m := New(Options{
		Targets:  func() []Target { return []Target{{Remote: 1, Local: 1}, {Remote: 2, Local: 2}} },
		Probe:    func(context.Context, int) error { probes.Add(1); return nil },
		Publish:  func(int, int, portsproto.ForwardHealth) {},
		Interval: time.Millisecond,
		Jitter:   time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for probes.Load() < 6 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	if probes.Load() < 6 {
		t.Fatalf("probes = %d", probes.Load())
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second:               "45 s",
		2*time.Minute + 10*time.Second: "2 min",
		65 * time.Minute:               "1 h 5 min",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%s) = %q, want %q", d, got, want)
		}
	}
}

// The probe tells a service that keeps the connection from a forward that
// closes it at once, which is what ssh does when the server cannot dial.
func TestProbeTellsAnOpenServiceFromAClosedOne(t *testing.T) {
	listen := func(handle func(net.Conn)) int {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { listener.Close() })
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				go handle(conn)
			}
		}()
		return listener.Addr().(*net.TCPAddr).Port
	}
	silent := listen(func(c net.Conn) { time.Sleep(time.Second); c.Close() })
	greeting := listen(func(c net.Conn) { _, _ = c.Write([]byte("hello\n")); time.Sleep(time.Second); c.Close() })
	closing := listen(func(c net.Conn) { c.Close() })

	ctx := context.Background()
	if err := Probe(ctx, silent, 200*time.Millisecond); err != nil {
		t.Errorf("silent service: %v", err)
	}
	if err := Probe(ctx, greeting, 200*time.Millisecond); err != nil {
		t.Errorf("greeting service: %v", err)
	}
	if err := Probe(ctx, closing, time.Second); !errors.Is(err, ErrClosed) {
		t.Errorf("closing forward: %v", err)
	}
	// A port nobody listens on: the forward itself is gone.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	if err := Probe(ctx, free, time.Second); err == nil || !strings.Contains(err.Error(), "nothing listens") {
		t.Errorf("free port: %v", err)
	}
}
