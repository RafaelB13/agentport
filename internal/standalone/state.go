// Package standalone serves the panel without a profile: the connect screen of
// `agentport open`. It finds the servers this machine knows (internal/connect),
// tests them and runs the same setup as `agentport setup`, then hands over to
// the new profile's panel.
//
// It is protected like a Companion's panel: it listens on 127.0.0.1 only, the
// page and its API are reached through an unguessable view token in the URL,
// the page has the panel's Content-Security-Policy, and changing requests must
// be same-site JSON.
package standalone

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/rafaelb13/agentport/internal/paths"
)

// State locates a running connect screen. ControlToken and ViewToken are local
// capabilities: the file is private to the user.
type State struct {
	Address      string    `json:"address"`
	ControlToken string    `json:"control_token"`
	ViewToken    string    `json:"view_token"`
	PID          int       `json:"pid"`
	StartedAt    time.Time `json:"started_at"`
}

func statePath() (string, error) { return paths.Dir("standalone.json") }

// LoadState reads the state of the running connect screen.
func LoadState() (State, error) {
	path, err := statePath()
	if err != nil {
		return State{}, err
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(payload, &state); err != nil {
		return State{}, fmt.Errorf("decode connect screen state: %w", err)
	}
	if !loopback(state.Address) || state.ControlToken == "" || state.ViewToken == "" {
		return State{}, errors.New("invalid connect screen state")
	}
	return state, nil
}

func saveState(state State) error {
	path, err := statePath()
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, "standalone.json.tmp-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	err = temporary.Chmod(0o600)
	if err == nil {
		_, err = temporary.Write(payload)
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, path)
}

// removeState deletes the state file when it still describes this server.
func removeState(state State) {
	current, err := LoadState()
	if err != nil || current.PID != state.PID || current.ControlToken != state.ControlToken {
		return
	}
	if path, err := statePath(); err == nil {
		_ = os.Remove(path)
	}
}

// ViewURL is the address of the connect screen, with its view token.
func ViewURL(state State) string {
	return "http://" + state.Address + "/connect/" + state.ViewToken + "/"
}

// Healthy reports whether the connect screen of state answers.
func Healthy(state State) bool {
	request, err := http.NewRequest(http.MethodGet, "http://"+state.Address+"/v1/healthz", nil)
	if err != nil {
		return false
	}
	request.Header.Set("Authorization", "Bearer "+state.ControlToken)
	response, err := (&http.Client{Timeout: time.Second}).Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}

// Stop asks the connect screen of state to stop.
func Stop(state State) error {
	request, err := http.NewRequest(http.MethodPost, "http://"+state.Address+"/v1/control/stop", nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+state.ControlToken)
	response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("stop connect screen returned HTTP %d", response.StatusCode)
	}
	return nil
}

func loopback(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return false
	}
	value, err := net.LookupPort("tcp", port)
	return err == nil && value > 0 && value <= 65535
}
