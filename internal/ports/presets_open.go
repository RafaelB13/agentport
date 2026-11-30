package ports

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/rafaelb13/agentport/internal/portsproto"
)

// Preset open outcomes, per port.
const (
	PresetOpened      = "opened"
	PresetAlreadyOpen = "already_open"
	PresetError       = "error"
)

// PresetPortResult is what opening a preset did to one of its ports.
type PresetPortResult struct {
	RemotePort         int    `json:"remote_port"`
	RequestedLocalPort int    `json:"requested_local_port"`
	LocalPort          int    `json:"local_port,omitempty"`
	URL                string `json:"url,omitempty"`
	Group              string `json:"group,omitempty"`
	State              string `json:"state"`
	Message            string `json:"message,omitempty"`
}

// PresetOpenResult is the answer to opening a preset.
type PresetOpenResult struct {
	Preset  string             `json:"preset"`
	Results []PresetPortResult `json:"results"`
}

// PresetCloseResult is the answer to closing a preset.
type PresetCloseResult struct {
	Preset string `json:"preset"`
	Closed []int  `json:"closed"`
}

// PresetStatus is a preset with what is open of it now: the ports open in its
// group, and State all (every port), some, or none.
type PresetStatus struct {
	Preset
	OpenPorts []int  `json:"open_ports"`
	State     string `json:"state"`
}

// Preset states, from the forwards open in the preset's group.
const (
	PresetStateOpen    = "open"
	PresetStatePartial = "partial"
	PresetStateClosed  = "closed"
)

// OpenPreset opens every port of p as a manual forward owned by the user, the
// same way OpenByUser does. Ports that are open already are skipped and left as
// they are. A busy local port gets the next free one, and the result says so.
// The forwards opened get the preset's name as their group, and its label,
// path and duration.
func (s *Store) OpenPreset(ctx context.Context, p Preset) PresetOpenResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opts.Now()
	s.sweepLocked(now)
	out := PresetOpenResult{Preset: p.Name, Results: []PresetPortResult{}}
	opened := 0
	for _, e := range p.Entries {
		want := e.LocalPort
		if want == 0 {
			want = e.RemotePort
		}
		res := PresetPortResult{RemotePort: e.RemotePort, RequestedLocalPort: want}
		if f := s.forwards[e.RemotePort]; f != nil {
			res.State, res.LocalPort, res.URL, res.Group = PresetAlreadyOpen, f.local, portsproto.URL(f.local, f.path), f.group
			out.Results = append(out.Results, res)
			continue
		}
		if s.blocked[e.RemotePort] {
			res.State, res.Message = PresetError, ErrBlockedPort.Error()
			out.Results = append(out.Results, res)
			continue
		}
		if s.activeCountLocked() >= s.opts.MaxForwards {
			res.State, res.Message = PresetError, ErrLimitReached.Error()
			out.Results = append(out.Results, res)
			continue
		}
		f, msg, err := s.openLocked(ctx, e.RemotePort, e.LocalPort)
		if err != nil {
			res.State, res.Message = PresetError, err.Error()
			out.Results = append(out.Results, res)
			continue
		}
		f.origin = OriginManual
		f.owners[UserOwner] = true
		f.createdAt = now
		f.label, f.path, f.group = e.Label, e.Path, p.Name
		_ = s.applyDurationLocked(f, p.Duration, now)
		res.State, res.LocalPort, res.URL, res.Group, res.Message = PresetOpened, f.local, portsproto.URL(f.local, f.path), f.group, msg
		out.Results = append(out.Results, res)
		opened++
	}
	if opened > 0 {
		s.logLocked(ActivityOK, fmt.Sprintf("Opened preset %s: %d port(s)", p.Name, opened))
	}
	s.saveLocked()
	return out
}

// ClosePreset closes the open forwards whose group is the preset's name, and
// nothing else.
func (s *Store) ClosePreset(name string) (PresetCloseResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opts.Now()
	remotes := []int{}
	for remote, f := range s.forwards {
		if f.group != "" && samePresetName(f.group, name) {
			remotes = append(remotes, remote)
		}
	}
	sort.Ints(remotes)
	out := PresetCloseResult{Preset: name, Closed: []int{}}
	var firstErr error
	for _, remote := range remotes {
		if err := s.closeLocked(s.forwards[remote], ReasonUser, now); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out.Closed = append(out.Closed, remote)
	}
	if len(out.Closed) > 0 {
		s.logLocked(ActivityInfo, fmt.Sprintf("Closed preset %s: %d port(s)", name, len(out.Closed)))
	}
	s.saveLocked()
	return out, firstErr
}

// GroupEntries returns the open forwards of a group as preset entries, in port
// order, to save that group as a preset. The group "" matches forwards with no
// group.
func (s *Store) GroupEntries(group string) []PresetEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PresetEntry{}
	for _, f := range s.forwards {
		if f.group != group {
			continue
		}
		e := PresetEntry{RemotePort: f.remote, Label: f.label, Path: f.path}
		if f.local != f.remote {
			e.LocalPort = f.local
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RemotePort < out[j].RemotePort })
	return out
}

// PresetStatuses adds to every preset the ports open in its group now.
func (s *Store) PresetStatuses(presets []Preset) []PresetStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PresetStatus, 0, len(presets))
	for _, p := range presets {
		st := PresetStatus{Preset: p, OpenPorts: []int{}}
		for _, e := range p.Entries {
			if f := s.forwards[e.RemotePort]; f != nil && strings.EqualFold(f.group, p.Name) {
				st.OpenPorts = append(st.OpenPorts, e.RemotePort)
			}
		}
		switch len(st.OpenPorts) {
		case 0:
			st.State = PresetStateClosed
		case len(p.Entries):
			st.State = PresetStateOpen
		default:
			st.State = PresetStatePartial
		}
		out = append(out, st)
	}
	return out
}

// Touch marks the state changed, so open panels refresh (after a preset changed).
func (s *Store) Touch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version++
}
