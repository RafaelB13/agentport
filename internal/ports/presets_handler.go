package ports

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/rafaelb13/agentport/internal/portsproto"
)

// presetBody creates or changes a preset. FromGroup, on create only, takes the
// entries from the forwards open in that group instead of Entries.
type presetBody struct {
	Name      string        `json:"name"`
	Entries   []PresetEntry `json:"entries"`
	Duration  string        `json:"duration,omitempty"`
	FromGroup *string       `json:"from_group,omitempty"`
	Replace   bool          `json:"replace,omitempty"`
}

// decodeStrict reads a JSON body that must not carry unknown fields or trailing data.
func decodeStrict(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		writeError(w, http.StatusBadRequest, portsproto.CodeInvalidRequest, "invalid json")
		return false
	}
	if decoder.More() {
		writeError(w, http.StatusBadRequest, portsproto.CodeInvalidRequest, "invalid json")
		return false
	}
	return true
}

// presetsReady answers 404 when this handler has no preset store.
func (h *handler) presetsReady(w http.ResponseWriter) bool {
	if h.presets == nil {
		writeError(w, http.StatusNotFound, portsproto.CodeNotFound, "presets are not available")
		return false
	}
	return true
}

// presetName reads the {name} path value, answering 400 when it cannot name a preset.
func presetName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if !ValidPresetName(name) {
		fail(w, &InvalidError{errors.New("invalid preset name")})
		return "", false
	}
	return name, true
}

func (h *handler) listPresets(w http.ResponseWriter, _ *http.Request) {
	if !h.presetsReady(w) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"presets": h.store.PresetStatuses(h.presets.List())})
}

func (h *handler) createPreset(w http.ResponseWriter, r *http.Request) {
	if !h.presetsReady(w) {
		return
	}
	var body presetBody
	if !decodeStrict(w, r, &body) {
		return
	}
	entries := body.Entries
	if body.FromGroup != nil {
		if len(body.Entries) > 0 {
			fail(w, &InvalidError{errors.New("give either entries or from_group, not both")})
			return
		}
		entries = h.store.GroupEntries(*body.FromGroup)
		if len(entries) == 0 {
			fail(w, &InvalidError{fmt.Errorf("no open port is in the group %q", *body.FromGroup)})
			return
		}
	}
	p, err := h.presets.Create(Preset{Name: body.Name, Entries: entries, Duration: body.Duration}, body.Replace)
	if err != nil {
		fail(w, err)
		return
	}
	h.store.Touch()
	writeJSON(w, http.StatusCreated, h.store.PresetStatuses([]Preset{p})[0])
}

func (h *handler) updatePreset(w http.ResponseWriter, r *http.Request) {
	if !h.presetsReady(w) {
		return
	}
	name, ok := presetName(w, r)
	if !ok {
		return
	}
	var body presetBody
	if !decodeStrict(w, r, &body) {
		return
	}
	if body.FromGroup != nil || body.Replace {
		fail(w, &InvalidError{errors.New("from_group and replace are only for a new preset")})
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		body.Name = name
	}
	p, err := h.presets.Update(name, Preset{Name: body.Name, Entries: body.Entries, Duration: body.Duration})
	if err != nil {
		fail(w, err)
		return
	}
	h.store.Touch()
	writeJSON(w, http.StatusOK, h.store.PresetStatuses([]Preset{p})[0])
}

func (h *handler) deletePreset(w http.ResponseWriter, r *http.Request) {
	if !h.presetsReady(w) {
		return
	}
	name, ok := presetName(w, r)
	if !ok {
		return
	}
	if err := h.presets.Delete(name); err != nil {
		fail(w, err)
		return
	}
	h.store.Touch()
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (h *handler) openPreset(w http.ResponseWriter, r *http.Request) {
	if !h.presetsReady(w) {
		return
	}
	name, ok := presetName(w, r)
	if !ok {
		return
	}
	p, err := h.presets.Get(name)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.store.OpenPreset(r.Context(), p))
}

func (h *handler) closePreset(w http.ResponseWriter, r *http.Request) {
	if !h.presetsReady(w) {
		return
	}
	name, ok := presetName(w, r)
	if !ok {
		return
	}
	p, err := h.presets.Get(name)
	if err != nil {
		fail(w, err)
		return
	}
	out, err := h.store.ClosePreset(p.Name)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
