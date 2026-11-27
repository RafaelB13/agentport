package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/i18n"
	"github.com/rafaelb13/agentport/internal/ports"
	"github.com/rafaelb13/agentport/internal/portsproto"
)

const forwardUsage = "usage: agentport forward <remote-port>[:<local-port>] [more ports...] [--profile NAME] [--label TEXT] [--path /x] [--duration session|1h|pin] [--open] [--json]"

// forwardSpec is one port to open: the server's port and, optionally, the local
// port asked for (0 means the same number).
type forwardSpec struct {
	Remote int
	Local  int
}

type forwardOptions struct {
	Profile  string
	Label    string
	Path     string
	Duration string
	Open     bool
	JSON     bool
	Specs    []forwardSpec
}

// parsePortNumber reads a port, 1 to 65535.
func parsePortNumber(text string) (int, error) {
	n, err := strconv.Atoi(text)
	if err != nil || !portsproto.ValidPort(n) {
		return 0, errors.New(i18n.T("%q is not a port number; use 1 to 65535", text))
	}
	return n, nil
}

// parseForwardSpec reads "5173" or "5173:3000" (remote:local).
func parseForwardSpec(text string) (forwardSpec, error) {
	remote, local, hasLocal := strings.Cut(text, ":")
	r, err := parsePortNumber(remote)
	if err != nil {
		return forwardSpec{}, err
	}
	spec := forwardSpec{Remote: r}
	if hasLocal {
		l, err := parsePortNumber(local)
		if err != nil {
			return forwardSpec{}, err
		}
		spec.Local = l
	}
	return spec, nil
}

// parseForwardArgs reads the arguments of `agentport forward`. Flags may come
// before or after the ports.
func parseForwardArgs(args []string) (forwardOptions, error) {
	flags, positional := splitArgs(args)
	fs := flag.NewFlagSet("forward", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opts forwardOptions
	fs.StringVar(&opts.Profile, "profile", "", i18n.T("server profile"))
	fs.StringVar(&opts.Label, "label", "", i18n.T("name shown for the port"))
	fs.StringVar(&opts.Path, "path", "", i18n.T("path added to the URL"))
	fs.StringVar(&opts.Duration, "duration", "", i18n.T("session, 1h or pin"))
	fs.BoolVar(&opts.Open, "open", false, i18n.T("open the URL in the browser"))
	fs.BoolVar(&opts.JSON, "json", false, i18n.T("print JSON"))
	if err := fs.Parse(flags); err != nil {
		return forwardOptions{}, fmt.Errorf("%w\n%s", err, forwardUsage)
	}
	if len(positional) == 0 {
		return forwardOptions{}, errors.New(forwardUsage)
	}
	seen := map[int]bool{}
	for _, p := range positional {
		spec, err := parseForwardSpec(p)
		if err != nil {
			return forwardOptions{}, err
		}
		if seen[spec.Remote] {
			return forwardOptions{}, errors.New(i18n.T("port %d is given more than once", spec.Remote))
		}
		seen[spec.Remote] = true
		opts.Specs = append(opts.Specs, spec)
	}
	switch opts.Duration {
	case "", ports.DurationSession, ports.DurationHour, ports.DurationPin:
	default:
		return forwardOptions{}, errors.New(i18n.T("--duration must be session, 1h or pin"))
	}
	if opts.Path != "" && (!strings.HasPrefix(opts.Path, "/") || len(opts.Path) > portsproto.MaxPathLength) {
		return forwardOptions{}, errors.New(i18n.T("--path must start with / and be at most %d characters", portsproto.MaxPathLength))
	}
	if len(opts.Label) > portsproto.MaxLabelLength {
		return forwardOptions{}, errors.New(i18n.T("--label must be at most %d characters", portsproto.MaxLabelLength))
	}
	return opts, nil
}

// openedForward is the Companion's answer about a forward. NamedURL is the
// *.localhost address, when the Companion gives one.
type openedForward struct {
	portsproto.ForwardInfo
	NamedURL string `json:"named_url,omitempty"`
}

// forwardResult is one port of `agentport forward --json`.
type forwardResult struct {
	openedForward
	RequestedLocalPort int  `json:"requested_local_port"`
	AlreadyOpen        bool `json:"already_open,omitempty"`
}

type forwardFailure struct {
	RemotePort int    `json:"remote_port"`
	Error      string `json:"error"`
}

// openBrowser opens a URL in the default browser; tests replace it.
var openBrowser = companion.OpenURL

func runForward(args []string) error {
	return forwardCommand(args, os.Stdout, os.Stderr)
}

// forwardCommand opens ports from the user's side, as the panel's "Open port"
// does: the same Companion endpoint, so the forwards are manual ones owned by you.
func forwardCommand(args []string, stdout, stderr io.Writer) error {
	opts, err := parseForwardArgs(args)
	if err != nil {
		return err
	}
	profile, err := portProfile(opts.Profile)
	if err != nil {
		return err
	}
	state, err := companionFor(profile)
	if err != nil {
		return err
	}
	// What is already open, to tell a port that was open before from a busy local port.
	before := map[int]bool{}
	if st, err := fetchState(state); err == nil {
		for _, f := range st.Forwards {
			before[f.RemotePort] = true
		}
	}
	results := []forwardResult{}
	failures := []forwardFailure{}
	for _, spec := range opts.Specs {
		result, err := openForward(state, spec, opts)
		if err != nil {
			failures = append(failures, forwardFailure{RemotePort: spec.Remote, Error: err.Error()})
			if !opts.JSON {
				fmt.Fprintln(stderr, i18n.T("Port %d could not be opened: %v", spec.Remote, err))
			}
			continue
		}
		result.AlreadyOpen = before[spec.Remote]
		results = append(results, result)
		if !opts.JSON {
			printForward(stdout, result)
		}
		if opts.Open && result.URL != "" {
			if err := openBrowser(result.URL); err != nil {
				fmt.Fprintln(stderr, i18n.T("Could not open %s in the browser: %v", result.URL, err))
			}
		}
	}
	if opts.JSON {
		if err := writeJSONTo(stdout, map[string]any{"forwards": results, "errors": failures}); err != nil {
			return err
		}
	}
	if len(failures) > 0 {
		return errors.New(i18n.T("%d of %d ports could not be opened", len(failures), len(opts.Specs)))
	}
	return nil
}

// openForward opens one port through POST /v1/ports/forwards/open, then sets its
// label, path and duration with the edit endpoint the panel uses.
func openForward(state companion.RuntimeState, spec forwardSpec, opts forwardOptions) (forwardResult, error) {
	var info openedForward
	body := map[string]int{"remote_port": spec.Remote}
	if spec.Local != 0 {
		body["local_port"] = spec.Local
	}
	if err := portsAPI(state, http.MethodPost, "/v1/ports/forwards/open", body, &info); err != nil {
		return forwardResult{}, err
	}
	edit := map[string]string{}
	if opts.Label != "" {
		edit["label"] = opts.Label
	}
	if opts.Path != "" {
		edit["path"] = opts.Path
	}
	if opts.Duration != "" {
		edit["duration"] = opts.Duration
	}
	if len(edit) > 0 {
		var edited openedForward
		if err := portsAPI(state, http.MethodPost, "/v1/ports/forwards/"+strconv.Itoa(spec.Remote)+"/edit", edit, &edited); err != nil {
			return forwardResult{}, err
		}
		info = edited
	}
	want := spec.Local
	if want == 0 {
		want = spec.Remote
	}
	return forwardResult{openedForward: info, RequestedLocalPort: want}, nil
}

func printForward(w io.Writer, r forwardResult) {
	switch {
	case r.AlreadyOpen:
		fmt.Fprintln(w, i18n.T("Port %d was already forwarded: %s", r.RemotePort, r.URL))
	case r.LocalPort != r.RequestedLocalPort:
		fmt.Fprintln(w, i18n.T("Opened port %d: %s (local port %d is busy; using %d)", r.RemotePort, r.URL, r.RequestedLocalPort, r.LocalPort))
	default:
		fmt.Fprintln(w, i18n.T("Opened port %d: %s", r.RemotePort, r.URL))
	}
	if r.NamedURL != "" {
		fmt.Fprintf(w, "  %s\n", r.NamedURL)
	}
}
