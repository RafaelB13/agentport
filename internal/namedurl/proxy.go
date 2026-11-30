package namedurl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxHeaderBytes caps the request headers the proxy reads (431 above it).
const MaxHeaderBytes = 32 << 10

// MaxRoutes bounds the routes of one profile.
const MaxRoutes = 256

// maxGone bounds how many closed names a profile remembers for its 502 page.
const maxGone = 64

// ErrLabelInUse is returned when another running profile has the same address
// label (profile names that differ only in case or underscores).
var ErrLabelInUse = errors.New("another profile already uses this address")

// Route sends <Name>.<profile>.localhost and <Remote>.<profile>.localhost to
// 127.0.0.1:<Local>, the local end of a forward.
type Route struct {
	Name   string `json:"name"`
	Remote int    `json:"remote_port"`
	Local  int    `json:"local_port"`
}

// Table is the complete set of routes of one profile. Each update replaces the
// previous one, so a Companion sends its whole table every time.
type Table struct {
	Profile string  `json:"profile"`
	Routes  []Route `json:"routes"`
	// RewriteHost sends Host: localhost:<local> to the backend instead of the
	// original Host, for dev servers that only accept localhost.
	RewriteHost bool `json:"rewrite_host,omitempty"`
}

// Options configures a Proxy. Zero fields get defaults: no preferred or
// fallback port means none is tried, no TTL means routes never expire.
type Options struct {
	Preferred int
	Fallback  int
	// TTL drops a profile's routes when its Companion has not refreshed them in
	// that long, so a Companion that died does not leave stale names behind.
	TTL time.Duration
	Now func() time.Time
	// Blocked lists local ports the proxy must never reach, such as the bridge
	// and the Companions' control APIs. The proxy's own port is always blocked.
	Blocked func(port int) bool
}

// Status is what the proxy reports about itself.
type Status struct {
	Running   bool     `json:"running"`
	Port      int      `json:"port,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
	Preferred int      `json:"preferred_port"`
	Fallback  int      `json:"fallback_port"`
	// PreferredError says why the preferred port was not used.
	PreferredError string `json:"preferred_error,omitempty"`
	Error          string `json:"error,omitempty"`
}

type profileRoutes struct {
	profile     string
	label       string
	byName      map[string]Route
	byPort      map[int]Route
	gone        map[string]Route
	gonePorts   map[int]Route
	rewriteHost bool
	updated     time.Time
}

// Proxy is the machine's named-address reverse proxy. It is safe for
// concurrent use.
type Proxy struct {
	opts    Options
	reverse *httputil.ReverseProxy

	mu       sync.RWMutex
	profiles map[string]*profileRoutes // by label
	status   Status

	// lifecycle serializes Start, Rebind and Close.
	lifecycle sync.Mutex
	server    *http.Server
	listeners []net.Listener
}

// New builds a Proxy. Start binds it.
func New(options Options) *Proxy {
	if options.Now == nil {
		options.Now = time.Now
	}
	p := &Proxy{
		opts:     options,
		profiles: map[string]*profileRoutes{},
		status:   Status{Preferred: options.Preferred, Fallback: options.Fallback},
	}
	p.reverse = &httputil.ReverseProxy{
		Rewrite:      p.rewrite,
		Transport:    newTransport(),
		ErrorHandler: p.backendError,
		ErrorLog:     log.New(io.Discard, "", 0),
	}
	return p
}

// newTransport talks only to loopback backends: no environment proxy, no
// transparent compression, HTTP/1.1 so that upgrades work.
func newTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
	}
}

// Start binds the proxy (see Listen) and serves it in the background. A failure
// is also kept in Status.
func (p *Proxy) Start() error {
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()
	return p.startLocked()
}

func (p *Proxy) startLocked() error {
	status := Status{Preferred: p.opts.Preferred, Fallback: p.opts.Fallback}
	listeners, port, preferredErr, err := Listen(p.opts.Preferred, p.opts.Fallback)
	if preferredErr != nil {
		status.PreferredError = preferredErr.Error()
	}
	if err != nil {
		status.Error = err.Error()
		p.setStatus(status)
		return err
	}
	server := &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    MaxHeaderBytes,
		ErrorLog:          log.New(io.Discard, "", 0),
		// OPTIONS * reaches ServeHTTP, which refuses it like any non-/path target.
		DisableGeneralOptionsHandler: true,
	}
	for _, l := range listeners {
		status.Addresses = append(status.Addresses, l.Addr().String())
		go func(l net.Listener) { _ = server.Serve(l) }(l)
	}
	status.Running, status.Port = true, port
	p.server, p.listeners = server, listeners
	p.setStatus(status)
	return nil
}

// Rebind moves the proxy to new ports: it stops serving and binds again.
func (p *Proxy) Rebind(preferred, fallback int) error {
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()
	p.stopLocked()
	p.opts.Preferred, p.opts.Fallback = preferred, fallback
	return p.startLocked()
}

// Close stops serving. Upgraded connections (WebSockets) end with the process.
func (p *Proxy) Close() error {
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()
	err := p.stopLocked()
	p.mu.Lock()
	p.status.Running, p.status.Port, p.status.Addresses = false, 0, nil
	p.mu.Unlock()
	return err
}

func (p *Proxy) stopLocked() error {
	if p.server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := p.server.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = p.server.Close()
	}
	p.server, p.listeners = nil, nil
	return err
}

func (p *Proxy) setStatus(status Status) {
	p.mu.Lock()
	p.status = status
	p.mu.Unlock()
}

// Status reports whether the proxy runs, on which port and addresses.
func (p *Proxy) Status() Status {
	p.mu.RLock()
	defer p.mu.RUnlock()
	status := p.status
	status.Addresses = append([]string(nil), p.status.Addresses...)
	return status
}

// SetRoutes replaces the routes of one profile.
func (p *Proxy) SetRoutes(table Table) error {
	if !validProfile(table.Profile) {
		return errors.New("invalid profile name")
	}
	if len(table.Routes) > MaxRoutes {
		return fmt.Errorf("at most %d routes per profile", MaxRoutes)
	}
	byName := make(map[string]Route, len(table.Routes))
	byPort := make(map[int]Route, len(table.Routes))
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, route := range table.Routes {
		if err := ValidateName(route.Name); err != nil {
			return fmt.Errorf("route %q: %w", route.Name, err)
		}
		if !validPort(route.Remote) || !validPort(route.Local) {
			return fmt.Errorf("route %q: ports must be between 1 and 65535", route.Name)
		}
		if _, dup := byName[route.Name]; dup {
			return fmt.Errorf("route name %q is listed twice", route.Name)
		}
		if _, dup := byPort[route.Remote]; dup {
			return fmt.Errorf("remote port %d is listed twice", route.Remote)
		}
		if p.blockedLocked(route.Local) {
			return fmt.Errorf("route %q: local port %d cannot be proxied", route.Name, route.Local)
		}
		byName[route.Name] = route
		byPort[route.Remote] = route
	}
	now := p.opts.Now()
	label := ProfileLabel(table.Profile)
	previous := p.profiles[label]
	if previous != nil && previous.profile != table.Profile && !p.expiredLocked(previous, now) {
		return ErrLabelInUse
	}
	next := &profileRoutes{
		profile: table.Profile, label: label, byName: byName, byPort: byPort,
		gone: map[string]Route{}, gonePorts: map[int]Route{}, rewriteHost: table.RewriteHost, updated: now,
	}
	if previous != nil && previous.profile == table.Profile {
		remember := func(route Route) {
			if _, back := byName[route.Name]; !back {
				next.gone[route.Name] = route
			}
			if _, back := byPort[route.Remote]; !back {
				next.gonePorts[route.Remote] = route
			}
		}
		for _, route := range previous.gone {
			remember(route)
		}
		for _, route := range previous.byName {
			remember(route)
		}
		if len(next.gone) > maxGone || len(next.gonePorts) > maxGone {
			next.gone, next.gonePorts = map[string]Route{}, map[int]Route{}
			for _, route := range previous.byName {
				remember(route)
			}
		}
	}
	p.profiles[label] = next
	return nil
}

// RemoveRoutes forgets every route of profile, as when its Companion stops.
func (p *Proxy) RemoveRoutes(profile string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	label := ProfileLabel(profile)
	if current := p.profiles[label]; current != nil && current.profile == profile {
		delete(p.profiles, label)
	}
}

// Hostnames lists the named addresses of every live profile, by profile label
// and then by name. `agentport hosts` prints /etc/hosts lines from it.
func (p *Proxy) Hostnames() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := p.opts.Now()
	labels := make([]string, 0, len(p.profiles))
	for label, routes := range p.profiles {
		if !p.expiredLocked(routes, now) {
			labels = append(labels, label)
		}
	}
	sort.Strings(labels)
	out := []string{}
	for _, label := range labels {
		names := make([]string, 0, len(p.profiles[label].byName))
		for name := range p.profiles[label].byName {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			out = append(out, name+"."+label+"."+Suffix)
		}
	}
	return out
}

func (p *Proxy) expiredLocked(routes *profileRoutes, now time.Time) bool {
	return p.opts.TTL > 0 && now.Sub(routes.updated) > p.opts.TTL
}

// blockedLocked reports whether a local port must never be proxied.
func (p *Proxy) blockedLocked(port int) bool {
	if p.status.Port != 0 && port == p.status.Port {
		return true
	}
	return p.opts.Blocked != nil && p.opts.Blocked(port)
}

// lookup returns a copy of the live routes of a profile label, or nil.
func (p *Proxy) lookup(label string) *profileRoutes {
	p.mu.RLock()
	defer p.mu.RUnlock()
	routes := p.profiles[label]
	if routes == nil || p.expiredLocked(routes, p.opts.Now()) {
		return nil
	}
	return routes
}

type routeKey struct{}

type routed struct {
	route       Route
	rewriteHost bool
}

// ServeHTTP routes one request by its Host header.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		plainError(w, http.StatusMethodNotAllowed, "CONNECT is not supported")
		return
	}
	// Only origin-form targets (/path): an absolute URI or * would make this an
	// open proxy, or let the URI pick a host other than the Host header.
	if !strings.HasPrefix(r.RequestURI, "/") || r.URL.IsAbs() {
		plainError(w, http.StatusBadRequest, "only /path request targets are accepted")
		return
	}
	target, err := ParseHost(r.Host)
	if err != nil {
		plainError(w, http.StatusBadRequest, "this address only answers *.localhost names")
		return
	}
	lang := pageLanguage(r)
	port := hostPort(r.Host)
	if target.Deep {
		p.renderIndex(w, lang, port, "")
		return
	}
	if target.Profile == "" {
		p.renderIndex(w, lang, port, "")
		return
	}
	routes := p.lookup(target.Profile)
	if routes == nil {
		p.renderIndex(w, lang, port, target.Profile)
		return
	}
	route, ok := routes.byName[target.Name]
	if !ok && target.RemotePort != 0 {
		route, ok = routes.byPort[target.RemotePort]
	}
	if !ok {
		gone, wasThere := routes.gone[target.Name]
		if !wasThere && target.RemotePort != 0 {
			gone, wasThere = routes.gonePorts[target.RemotePort]
		}
		if wasThere && target.Name != "" {
			renderClosed(w, lang, gone)
			return
		}
		renderProfile(w, lang, port, routes, target.Name)
		return
	}
	p.mu.RLock()
	blocked := p.blockedLocked(route.Local)
	p.mu.RUnlock()
	if blocked {
		plainError(w, http.StatusForbidden, "this port cannot be reached through the proxy")
		return
	}
	ctx := context.WithValue(r.Context(), routeKey{}, routed{route: route, rewriteHost: routes.rewriteHost})
	p.reverse.ServeHTTP(w, r.WithContext(ctx))
}

// rewrite points the outgoing request at the route's local port. Method, path,
// query, body and headers stay as they are; X-Forwarded-* are set from this
// request only (Rewrite drops any the client sent).
func (p *Proxy) rewrite(pr *httputil.ProxyRequest) {
	info := pr.In.Context().Value(routeKey{}).(routed)
	local := strconv.Itoa(info.route.Local)
	pr.SetURL(&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", local)})
	pr.SetXForwarded()
	if info.rewriteHost {
		pr.Out.Host = "localhost:" + local
	} else {
		pr.Out.Host = pr.In.Host
	}
}

// backendError answers when the local end of a forward does not accept the
// connection or fails mid-request.
func (p *Proxy) backendError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	info, _ := r.Context().Value(routeKey{}).(routed)
	renderClosed(w, pageLanguage(r), info.route)
}

// hostPort returns the port of a Host header, or 0.
func hostPort(host string) int {
	cut := strings.LastIndexByte(host, ':')
	if cut < 0 {
		return 0
	}
	port, err := strconv.Atoi(host[cut+1:])
	if err != nil {
		return 0
	}
	return port
}

func validPort(port int) bool { return port >= 1 && port <= 65535 }

// validProfile matches the Companion's profile names: letters, digits, hyphens
// and underscores, at most 64 characters.
func validProfile(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
