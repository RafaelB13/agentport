package companion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rafaelb13/agentport/internal/namedurl"
	"github.com/rafaelb13/agentport/internal/ports"
)

// RoutesClient reaches the bridge's named-address routes (control.Routes).
type RoutesClient interface {
	SetRoutes(table namedurl.Table) (namedurl.Status, error)
	RemoveRoutes(profile string) error
}

// NamedStatus is what the panel shows about named addresses for this profile.
type NamedStatus struct {
	Enabled bool `json:"enabled"`
	// Running is true when the proxy serves this profile's names.
	Running        bool     `json:"running"`
	Port           int      `json:"port,omitempty"`
	Domain         string   `json:"domain"`
	Addresses      []string `json:"addresses,omitempty"`
	PreferredPort  int      `json:"preferred_port,omitempty"`
	FallbackPort   int      `json:"fallback_port,omitempty"`
	PreferredError string   `json:"preferred_error,omitempty"`
	Error          string   `json:"error,omitempty"`
	RewriteHost    bool     `json:"rewrite_host"`
	// Hosts are this profile's hostnames, for the optional /etc/hosts lines.
	Hosts []string `json:"hosts,omitempty"`
}

// Defaults of NamedAddresses: how often Run checks for changes, and how often it
// sends the table again with no change, which keeps the routes alive in the
// bridge (they expire after 90 s) and restores them after a bridge restart.
const (
	namedPoll    = 500 * time.Millisecond
	namedRefresh = 15 * time.Second
)

// NamedAddresses keeps the bridge proxy's routes of one profile in step with its
// forwards, and builds the named URLs the Store reports (URL is the Store's
// NamedURL hook).
//
// Lock order: the Store calls URL while it holds its own lock, so NamedAddresses
// never calls the Store while it holds mu.
type NamedAddresses struct {
	Profile  string
	Store    *ports.Store
	Client   RoutesClient
	Settings func() PanelSettings
	Poll     time.Duration
	Refresh  time.Duration
	OnError  func(error)

	mu       sync.Mutex
	synced   bool
	enabled  bool
	rewrite  bool
	status   namedurl.Status
	err      string
	hosts    []string
	version  uint64
	lastSync time.Time

	kickOnce sync.Once
	kick     chan struct{}
}

// URL is the named address of a forward, or "" when named addresses are off or
// the proxy does not serve this profile.
func (n *NamedAddresses) URL(name, path string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.servingLocked() {
		return ""
	}
	return namedurl.URL(name, n.Profile, n.status.Port, path)
}

func (n *NamedAddresses) servingLocked() bool {
	return n.enabled && n.err == "" && n.status.Running && n.status.Port > 0
}

// urlKeyLocked changes whenever the named URLs would change.
func (n *NamedAddresses) urlKeyLocked() string {
	if !n.servingLocked() {
		return ""
	}
	return fmt.Sprint(n.status.Port)
}

// Status reports named addresses for the panel.
func (n *NamedAddresses) Status() NamedStatus {
	n.mu.Lock()
	defer n.mu.Unlock()
	status := NamedStatus{
		Enabled: n.enabled, Running: n.servingLocked(), Domain: namedurl.ProfileLabel(n.Profile) + "." + namedurl.Suffix,
		PreferredPort: n.status.Preferred, FallbackPort: n.status.Fallback, PreferredError: n.status.PreferredError,
		RewriteHost: n.rewrite, Hosts: append([]string(nil), n.hosts...),
	}
	if status.Running {
		status.Port = n.status.Port
		status.Addresses = append([]string(nil), n.status.Addresses...)
	}
	switch {
	case n.err != "":
		status.Error = n.err
	case n.enabled && !n.status.Running:
		status.Error = n.status.Error
	}
	return status
}

// Kick asks Run to sync now, as after the settings changed.
func (n *NamedAddresses) Kick() {
	select {
	case n.kickChannel() <- struct{}{}:
	default:
	}
}

func (n *NamedAddresses) kickChannel() chan struct{} {
	n.kickOnce.Do(func() { n.kick = make(chan struct{}, 1) })
	return n.kick
}

// Sync sends the current routes to the bridge (or removes them when named
// addresses are off) and records the proxy's answer.
func (n *NamedAddresses) Sync() {
	settings := n.Settings()
	forwards := n.Store.Forwards("")
	table := namedurl.Table{Profile: n.Profile, RewriteHost: settings.RewriteHost, Routes: []namedurl.Route{}}
	hosts := []string{}
	for _, f := range forwards {
		if f.Name == "" {
			continue
		}
		table.Routes = append(table.Routes, namedurl.Route{Name: f.Name, Remote: f.RemotePort, Local: f.LocalPort})
		hosts = append(hosts, f.Name+"."+namedurl.ProfileLabel(n.Profile)+"."+namedurl.Suffix)
	}
	n.mu.Lock()
	wasEnabled, firstSync, previousErr := n.enabled, !n.synced, n.err
	n.mu.Unlock()

	var status namedurl.Status
	var err error
	switch {
	case settings.NamedAddresses:
		status, err = n.Client.SetRoutes(table)
	case wasEnabled || firstSync:
		err = n.Client.RemoveRoutes(n.Profile)
	}

	n.mu.Lock()
	before := n.urlKeyLocked()
	n.synced, n.enabled, n.rewrite, n.lastSync = true, settings.NamedAddresses, settings.RewriteHost, time.Now()
	switch {
	case !settings.NamedAddresses:
		n.err, n.hosts = "", nil
	case err != nil:
		n.status, n.err, n.hosts = namedurl.Status{}, err.Error(), nil
	default:
		n.status, n.err, n.hosts = status, "", hosts
	}
	after := n.urlKeyLocked()
	n.mu.Unlock()

	if err != nil && err.Error() != previousErr && n.OnError != nil {
		n.OnError(fmt.Errorf("named addresses: %w", err))
	}
	if before != after {
		n.Store.Touch()
	}
	version := n.Store.Version()
	n.mu.Lock()
	n.version = version
	n.mu.Unlock()
}

// Run syncs at once, then whenever the forwards change, when Kick is called and
// every Refresh. When ctx ends it removes the profile's routes.
func (n *NamedAddresses) Run(ctx context.Context) {
	poll, refresh := n.Poll, n.Refresh
	if poll <= 0 {
		poll = namedPoll
	}
	if refresh <= 0 {
		refresh = namedRefresh
	}
	n.Sync()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			n.mu.Lock()
			enabled := n.enabled
			n.mu.Unlock()
			if enabled {
				_ = n.Client.RemoveRoutes(n.Profile)
			}
			return
		case <-n.kickChannel():
			n.Sync()
		case <-ticker.C:
			version := n.Store.Version()
			n.mu.Lock()
			due := version != n.version || time.Since(n.lastSync) >= refresh
			n.mu.Unlock()
			if due {
				n.Sync()
			}
		}
	}
}

// ProxySettings are the machine-wide settings of the named-address proxy,
// shared by every profile.
type ProxySettings struct {
	// FallbackPort is used when port 80 cannot be bound on loopback.
	FallbackPort int `json:"fallback_port"`
}

// DefaultProxySettings is what the proxy uses before anyone changes it.
func DefaultProxySettings() ProxySettings {
	return ProxySettings{FallbackPort: namedurl.DefaultFallbackPort}
}

// ValidFallbackPort reports whether port can be the proxy's fallback: an
// unprivileged port, since the preferred port 80 is tried first anyway.
func ValidFallbackPort(port int) bool { return port >= 1024 && port <= 65535 }

func proxySettingsPath() (string, error) {
	dir, err := agentPortConfigDir()
	if err != nil {
		return "", fmt.Errorf("find agentport config directory: %w", err)
	}
	return filepath.Join(dir, "agentport", "proxy.json"), nil
}

// LoadProxySettings reads the proxy settings. A missing or invalid value means
// the default.
func LoadProxySettings() (ProxySettings, error) {
	path, err := proxySettingsPath()
	if err != nil {
		return ProxySettings{}, err
	}
	payload, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultProxySettings(), nil
	}
	if err != nil {
		return ProxySettings{}, err
	}
	settings := DefaultProxySettings()
	if err := json.Unmarshal(payload, &settings); err != nil {
		return ProxySettings{}, fmt.Errorf("read proxy settings: %w", err)
	}
	if !ValidFallbackPort(settings.FallbackPort) {
		settings.FallbackPort = namedurl.DefaultFallbackPort
	}
	return settings, nil
}

// SaveProxySettings stores the proxy settings privately.
func SaveProxySettings(settings ProxySettings) error {
	if !ValidFallbackPort(settings.FallbackPort) {
		return errors.New("the fallback port must be between 1024 and 65535")
	}
	path, err := proxySettingsPath()
	if err != nil {
		return err
	}
	return writePrivateJSON(path, "proxy.json.tmp-", settings)
}
