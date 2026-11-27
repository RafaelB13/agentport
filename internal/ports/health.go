package ports

import (
	"fmt"

	"github.com/rafaelb13/agentport/internal/portsproto"
)

// SetHealth records the monitor's verdict on the forward remote -> local. It
// is ignored when that forward is gone or now uses another local port, so a
// late check never lands on a forward it did not test. A change marks the
// state changed, which the panel's event stream picks up; health is not
// persisted.
func (s *Store) SetHealth(remote, local int, health portsproto.ForwardHealth) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.forwards[remote]
	if f == nil || f.local != local {
		return false
	}
	if f.health != nil && *f.health == health {
		return true
	}
	f.health = &health
	s.version++
	return true
}

// SetMuted turns the down/up notifications of an open forward off or back on.
func (s *Store) SetMuted(remote int, muted bool) (portsproto.ForwardInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.forwards[remote]
	if f == nil {
		return portsproto.ForwardInfo{}, ErrNotFound
	}
	if f.muted != muted {
		f.muted = muted
		verb := "Unmuted"
		if muted {
			verb = "Muted"
		}
		s.logLocked(ActivityInfo, fmt.Sprintf("%s alerts for :%d", verb, remote))
		s.saveLocked()
	}
	return s.infoLocked(f, UserOwner), nil
}
