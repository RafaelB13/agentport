package ports

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rafaelb13/agentport/internal/portsproto"
)

// Preset limits.
const (
	MaxPresetNameLength = 40
	MaxPresetEntries    = 50
	// MaxPresets bounds how many presets one profile keeps.
	MaxPresets = 100
)

// Preset errors. Callers match them with errors.Is.
var (
	ErrPresetExists   = errors.New("a preset with this name already exists")
	ErrPresetNotFound = errors.New("preset not found")
	ErrPresetsFull    = fmt.Errorf("a profile keeps at most %d presets", MaxPresets)
)

// Preset is a saved, named group of ports that opens and closes together. The
// forwards it opens get its name as their group, so the panel shows them
// together and closing the preset closes that group.
type Preset struct {
	Name    string        `json:"name"`
	Entries []PresetEntry `json:"entries"`
	// Duration is how long the opened forwards stay: session (the default), 1h
	// or pin (kept until closed).
	Duration  string    `json:"duration,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PresetEntry is one port of a preset. LocalPort 0 means the same number.
type PresetEntry struct {
	RemotePort int    `json:"remote_port"`
	LocalPort  int    `json:"local_port,omitempty"`
	Label      string `json:"label,omitempty"`
	Path       string `json:"path,omitempty"`
}

// ValidPresetName reports whether name can name a preset: 1 to 40 characters,
// letters, digits, spaces, '-', '_' and '.', starting and ending with a letter
// or digit.
func ValidPresetName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > MaxPresetNameLength || !utf8.ValidString(name) {
		return false
	}
	runes := []rune(name)
	edge := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	if !edge(runes[0]) || !edge(runes[len(runes)-1]) {
		return false
	}
	for _, r := range runes {
		if !edge(r) && r != ' ' && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

// Validate checks a preset strictly: its name, 1 to 50 distinct valid ports,
// label and path sizes, and the duration.
func (p Preset) Validate() error {
	if !ValidPresetName(p.Name) {
		return fmt.Errorf("preset name must be 1 to %d letters, digits, spaces, '-', '_' or '.', starting and ending with a letter or digit", MaxPresetNameLength)
	}
	if len(p.Entries) == 0 {
		return errors.New("a preset needs at least one port")
	}
	if len(p.Entries) > MaxPresetEntries {
		return fmt.Errorf("a preset holds at most %d ports", MaxPresetEntries)
	}
	seen := map[int]bool{}
	for _, e := range p.Entries {
		if !portsproto.ValidPort(e.RemotePort) || (e.LocalPort != 0 && !portsproto.ValidPort(e.LocalPort)) {
			return errors.New("ports must be between 1 and 65535")
		}
		if seen[e.RemotePort] {
			return fmt.Errorf("port %d is in the preset more than once", e.RemotePort)
		}
		seen[e.RemotePort] = true
		if len(e.Label) > portsproto.MaxLabelLength {
			return fmt.Errorf("label must be at most %d characters", portsproto.MaxLabelLength)
		}
		if e.Path != "" && (!strings.HasPrefix(e.Path, "/") || len(e.Path) > portsproto.MaxPathLength) {
			return fmt.Errorf("path must start with / and be at most %d characters", portsproto.MaxPathLength)
		}
	}
	return checkDuration(p.Duration)
}

// samePresetName compares names the way uniqueness does: ignoring case.
func samePresetName(a, b string) bool { return strings.EqualFold(a, b) }

// PresetStore keeps the presets of one profile in a private JSON file, written
// atomically (temporary file, then rename) with mode 0600.
type PresetStore struct {
	mu      sync.Mutex
	path    string
	now     func() time.Time
	presets []Preset
}

// NewPresetStore reads the presets kept at path. A missing file is an empty
// list. A file that cannot be read as presets is moved aside to
// <path>.corrupt and the store starts empty; the error says so, and the caller
// only reports it.
func NewPresetStore(path string, now func() time.Time) (*PresetStore, error) {
	if now == nil {
		now = time.Now
	}
	s := &PresetStore{path: path, now: now, presets: []Preset{}}
	payload, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("read presets: %w", err)
	}
	var stored []Preset
	if err := json.Unmarshal(payload, &stored); err != nil {
		aside := path + ".corrupt"
		if renameErr := os.Rename(path, aside); renameErr != nil {
			return s, fmt.Errorf("presets file is not valid JSON (%v) and could not be moved aside: %w", err, renameErr)
		}
		return s, fmt.Errorf("presets file was not valid JSON and was moved to %s: %w", aside, err)
	}
	var skipped int
	for _, p := range stored {
		if p.Validate() != nil || s.indexLocked(p.Name) >= 0 {
			skipped++
			continue
		}
		s.presets = append(s.presets, p)
	}
	s.sortLocked()
	if skipped > 0 {
		return s, fmt.Errorf("ignored %d invalid preset(s) in %s", skipped, path)
	}
	return s, nil
}

// List returns the presets in name order.
func (s *PresetStore) List() []Preset {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Preset, 0, len(s.presets))
	for _, p := range s.presets {
		out = append(out, clonePreset(p))
	}
	return out
}

// Get returns the preset named name (case-insensitive).
func (s *PresetStore) Get(name string) (Preset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(name)
	if i < 0 {
		return Preset{}, ErrPresetNotFound
	}
	return clonePreset(s.presets[i]), nil
}

// Create adds a preset. With replace, a preset of the same name is replaced
// (keeping its creation time); without it, the name must be free.
func (s *PresetStore) Create(p Preset, replace bool) (Preset, error) {
	p.Name = strings.TrimSpace(p.Name)
	if err := p.Validate(); err != nil {
		return Preset{}, &InvalidError{err}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	p.UpdatedAt = now
	i := s.indexLocked(p.Name)
	next := append([]Preset(nil), s.presets...)
	switch {
	case i >= 0 && !replace:
		return Preset{}, ErrPresetExists
	case i >= 0:
		p.CreatedAt = next[i].CreatedAt
		next[i] = clonePreset(p)
	default:
		if len(next) >= MaxPresets {
			return Preset{}, ErrPresetsFull
		}
		p.CreatedAt = now
		next = append(next, clonePreset(p))
	}
	if err := s.commitLocked(next); err != nil {
		return Preset{}, err
	}
	return clonePreset(p), nil
}

// Update replaces the preset named name with p, which may carry a new name.
func (s *PresetStore) Update(name string, p Preset) (Preset, error) {
	p.Name = strings.TrimSpace(p.Name)
	if err := p.Validate(); err != nil {
		return Preset{}, &InvalidError{err}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(name)
	if i < 0 {
		return Preset{}, ErrPresetNotFound
	}
	if j := s.indexLocked(p.Name); j >= 0 && j != i {
		return Preset{}, ErrPresetExists
	}
	next := append([]Preset(nil), s.presets...)
	p.CreatedAt = next[i].CreatedAt
	p.UpdatedAt = s.now().UTC()
	next[i] = clonePreset(p)
	if err := s.commitLocked(next); err != nil {
		return Preset{}, err
	}
	return clonePreset(p), nil
}

// Delete removes the preset named name.
func (s *PresetStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(name)
	if i < 0 {
		return ErrPresetNotFound
	}
	next := append(append([]Preset(nil), s.presets[:i]...), s.presets[i+1:]...)
	return s.commitLocked(next)
}

// commitLocked writes next to disk and only then makes it the current list, so
// a failed write leaves memory and file in agreement.
func (s *PresetStore) commitLocked(next []Preset) error {
	sort.Slice(next, func(i, j int) bool { return strings.ToLower(next[i].Name) < strings.ToLower(next[j].Name) })
	if err := writePrivateFile(s.path, next); err != nil {
		return fmt.Errorf("save presets: %w", err)
	}
	s.presets = next
	return nil
}

func (s *PresetStore) indexLocked(name string) int {
	for i, p := range s.presets {
		if samePresetName(p.Name, name) {
			return i
		}
	}
	return -1
}

func (s *PresetStore) sortLocked() {
	sort.Slice(s.presets, func(i, j int) bool {
		return strings.ToLower(s.presets[i].Name) < strings.ToLower(s.presets[j].Name)
	})
}

func clonePreset(p Preset) Preset {
	p.Entries = append([]PresetEntry{}, p.Entries...)
	return p
}

// writePrivateFile writes value as JSON to path through a temporary file in the
// same directory, with mode 0600 in a 0700 directory, then renames it in place.
func writePrivateFile(path string, value any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	err = temporary.Chmod(0o600)
	if err == nil {
		_, err = temporary.Write(payload)
	}
	if err == nil {
		err = temporary.Sync()
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}
