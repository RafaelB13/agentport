package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/rafaelb13/agentport/internal/i18n"
	"github.com/rafaelb13/agentport/internal/ports"
)

const presetUsage = `usage: agentport preset list [--profile NAME] [--json]
       agentport preset open|close|delete <name> [--profile NAME] [--json]
       agentport preset save <name> <remote-port>[:<local-port>]... [--duration session|1h|pin] [--profile NAME] [--json]
       agentport preset save <name> --from-group <group> [--duration session|1h|pin] [--profile NAME] [--json]`

// presetOptions are the parsed arguments of `agentport preset`.
type presetOptions struct {
	Action    string
	Name      string
	Profile   string
	Duration  string
	FromGroup string
	HasGroup  bool
	JSON      bool
	Specs     []forwardSpec
}

// parsePresetArgs reads `agentport preset <action> ...`. Flags may come anywhere.
func parsePresetArgs(args []string) (presetOptions, error) {
	flags, positional := splitArgs(args)
	fs := flag.NewFlagSet("preset", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opts presetOptions
	fs.StringVar(&opts.Profile, "profile", "", i18n.T("server profile"))
	fs.StringVar(&opts.Duration, "duration", "", i18n.T("session, 1h or pin"))
	fs.StringVar(&opts.FromGroup, "from-group", "", i18n.T("save the ports open in this group"))
	fs.BoolVar(&opts.JSON, "json", false, i18n.T("print JSON"))
	if err := fs.Parse(flags); err != nil {
		return presetOptions{}, fmt.Errorf("%w\n%s", err, presetUsage)
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "from-group" {
			opts.HasGroup = true
		}
	})
	if len(positional) == 0 {
		return presetOptions{}, errors.New(presetUsage)
	}
	opts.Action, positional = positional[0], positional[1:]
	switch opts.Action {
	case "list":
		if len(positional) != 0 {
			return presetOptions{}, errors.New(presetUsage)
		}
	case "open", "close", "delete":
		if len(positional) != 1 {
			return presetOptions{}, errors.New(presetUsage)
		}
		opts.Name = positional[0]
	case "save":
		if len(positional) == 0 {
			return presetOptions{}, errors.New(presetUsage)
		}
		opts.Name = positional[0]
		if opts.HasGroup == (len(positional) > 1) {
			return presetOptions{}, errors.New(i18n.T("give the ports or --from-group, one of them"))
		}
		if len(positional)-1 > ports.MaxPresetEntries {
			return presetOptions{}, errors.New(i18n.T("a preset holds at most %d ports", ports.MaxPresetEntries))
		}
		seen := map[int]bool{}
		for _, p := range positional[1:] {
			spec, err := parseForwardSpec(p)
			if err != nil {
				return presetOptions{}, err
			}
			if seen[spec.Remote] {
				return presetOptions{}, errors.New(i18n.T("port %d is given more than once", spec.Remote))
			}
			seen[spec.Remote] = true
			opts.Specs = append(opts.Specs, spec)
		}
	default:
		return presetOptions{}, usageError{i18n.T("unknown preset action %q; use list, open, close, save or delete", opts.Action)}
	}
	if opts.Name != "" && !ports.ValidPresetName(opts.Name) {
		return presetOptions{}, errors.New(i18n.T("%q is not a valid preset name: use 1 to %d letters, digits, spaces, '-', '_' or '.'", opts.Name, ports.MaxPresetNameLength))
	}
	if opts.Duration != "" && opts.Action != "save" {
		return presetOptions{}, errors.New(i18n.T("--duration is only for save"))
	}
	if opts.HasGroup && opts.Action != "save" {
		return presetOptions{}, errors.New(i18n.T("--from-group is only for save"))
	}
	switch opts.Duration {
	case "", ports.DurationSession, ports.DurationHour, ports.DurationPin:
	default:
		return presetOptions{}, errors.New(i18n.T("--duration must be session, 1h or pin"))
	}
	return opts, nil
}

func runPreset(args []string) error {
	return presetCommand(args, os.Stdout, os.Stderr)
}

// presetCommand runs `agentport preset` against the profile's Companion.
func presetCommand(args []string, stdout, stderr io.Writer) error {
	opts, err := parsePresetArgs(args)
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
	path := "/v1/ports/presets"
	if opts.Name != "" && opts.Action != "save" {
		path += "/" + url.PathEscape(opts.Name)
	}
	switch opts.Action {
	case "list":
		var out struct {
			Presets []ports.PresetStatus `json:"presets"`
		}
		if err := portsAPI(state, http.MethodGet, path, nil, &out); err != nil {
			return err
		}
		if out.Presets == nil {
			out.Presets = []ports.PresetStatus{}
		}
		if opts.JSON {
			return writeJSONTo(stdout, out)
		}
		return printPresets(stdout, out.Presets)
	case "save":
		body := map[string]any{"name": opts.Name, "replace": true}
		if opts.Duration != "" {
			body["duration"] = opts.Duration
		}
		if opts.HasGroup {
			body["from_group"] = opts.FromGroup
		} else {
			entries := []ports.PresetEntry{}
			for _, s := range opts.Specs {
				entries = append(entries, ports.PresetEntry{RemotePort: s.Remote, LocalPort: s.Local})
			}
			body["entries"] = entries
		}
		var saved ports.PresetStatus
		if err := portsAPI(state, http.MethodPost, path, body, &saved); err != nil {
			return err
		}
		if opts.JSON {
			return writeJSONTo(stdout, saved)
		}
		fmt.Fprintln(stdout, i18n.T("Saved preset %q: %s", saved.Name, presetPorts(saved.Entries)))
		return nil
	case "delete":
		if err := portsAPI(state, http.MethodDelete, path, nil, nil); err != nil {
			return err
		}
		if opts.JSON {
			return writeJSONTo(stdout, map[string]any{"deleted": opts.Name})
		}
		fmt.Fprintln(stdout, i18n.T("Deleted preset %q.", opts.Name))
		return nil
	case "close":
		var out ports.PresetCloseResult
		if err := portsAPI(state, http.MethodPost, path+"/close", map[string]any{}, &out); err != nil {
			return err
		}
		if opts.JSON {
			return writeJSONTo(stdout, out)
		}
		if len(out.Closed) == 0 {
			fmt.Fprintln(stdout, i18n.T("No port of preset %q was open.", opts.Name))
		}
		for _, p := range out.Closed {
			fmt.Fprintln(stdout, i18n.T("Closed port %d.", p))
		}
		return nil
	}
	// open
	var out ports.PresetOpenResult
	if err := portsAPI(state, http.MethodPost, path+"/open", map[string]any{}, &out); err != nil {
		return err
	}
	failed := 0
	for _, r := range out.Results {
		if r.State == ports.PresetError {
			failed++
		}
	}
	if opts.JSON {
		if err := writeJSONTo(stdout, out); err != nil {
			return err
		}
	} else {
		for _, r := range out.Results {
			switch {
			case r.State == ports.PresetError:
				fmt.Fprintln(stderr, i18n.T("Port %d could not be opened: %v", r.RemotePort, r.Message))
			case r.State == ports.PresetAlreadyOpen:
				fmt.Fprintln(stdout, i18n.T("Port %d was already forwarded: %s", r.RemotePort, r.URL))
			case r.LocalPort != r.RequestedLocalPort:
				fmt.Fprintln(stdout, i18n.T("Opened port %d: %s (local port %d is busy; using %d)", r.RemotePort, r.URL, r.RequestedLocalPort, r.LocalPort))
			default:
				fmt.Fprintln(stdout, i18n.T("Opened port %d: %s", r.RemotePort, r.URL))
			}
			if r.State != ports.PresetError && r.NamedURL != "" {
				fmt.Fprintf(stdout, "  %s\n", r.NamedURL)
			}
		}
	}
	if failed > 0 {
		return errors.New(i18n.T("%d of %d ports could not be opened", failed, len(out.Results)))
	}
	return nil
}

// presetPorts writes the ports of a preset the way `save` takes them: 3002, 5432:15432.
func presetPorts(entries []ports.PresetEntry) string {
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		part := strconv.Itoa(e.RemotePort)
		if e.LocalPort != 0 && e.LocalPort != e.RemotePort {
			part += ":" + strconv.Itoa(e.LocalPort)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

func printPresets(w io.Writer, presets []ports.PresetStatus) error {
	if len(presets) == 0 {
		fmt.Fprintln(w, i18n.T("No presets. Save one with `agentport preset save NAME PORT...`."))
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tOPEN\tDURATION\tPORTS")
	for _, p := range presets {
		duration := p.Duration
		if duration == "" {
			duration = ports.DurationSession
		}
		fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%s\t%s\n", p.Name, p.State, len(p.OpenPorts), len(p.Entries), duration, presetPorts(p.Entries))
	}
	return tw.Flush()
}
