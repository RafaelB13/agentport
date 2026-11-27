package portscan

import (
	"context"
	"path/filepath"
	"strings"
)

// namer gives each listener a useful name: the container behind it (with its
// image and compose service), the project around its working directory and
// the framework its command line shows, and from those the DisplayName.
type namer struct {
	// containers lists the running containers; nil never asks an engine.
	containers *containerLookup
	// projects makes a fresh projectFinder for each scan.
	projects func() *projectFinder
}

// defaultNamer is used by Scan. Its container lookup keeps a short cache
// across scans of a long-lived process (the MCP server).
var defaultNamer = &namer{containers: newContainerLookup(), projects: newProjectFinder}

// name fills the naming fields of ls in place.
func (n *namer) name(ctx context.Context, ls []Listener) {
	if len(ls) == 0 {
		return
	}
	if n.containers != nil {
		if key := needsContainers(ls); key != "" {
			applyContainers(ls, n.containers.list(ctx, key))
		}
	}
	var finder *projectFinder
	if n.projects != nil {
		finder = n.projects()
	}
	for i := range ls {
		l := &ls[i]
		// The working directory of a container's process is a path inside the
		// container, so it says nothing about a project on this machine.
		if finder != nil && l.ContainerID == "" && l.Container == "" {
			if p := finder.find(l.Cwd); p.name != "" {
				l.Project, l.ProjectDir = p.name, p.dir
			}
		}
		process, cmdline := l.Process, l.Cmdline
		if isContainerProxy(l.Process, l.Cmdline) {
			process, cmdline = "", "" // they describe the proxy, not the service behind it
		}
		l.Framework = detectFramework(process, cmdline, l.Image)
		l.DisplayName = DisplayName(*l)
	}
}

// DisplayName is the name to show for a listener the user has not labelled,
// the first that applies of:
//
//  1. the compose service and project: "db (shop)";
//  2. the container name;
//  3. the project and the framework: "site · Next.js", or the project alone;
//  4. the framework: "PostgreSQL";
//  5. the process name;
//  6. the first word of the command line, without its folder.
//
// A user's label comes before all of these, in the panel.
func DisplayName(l Listener) string {
	switch {
	case l.ComposeService != "" && l.ComposeProject != "":
		return l.ComposeService + " (" + l.ComposeProject + ")"
	case l.ComposeService != "":
		return l.ComposeService
	case l.Container != "":
		return l.Container
	case l.Project != "" && l.Framework != "":
		return l.Project + " · " + l.Framework
	case l.Project != "":
		return l.Project
	case l.Framework != "":
		return l.Framework
	case l.Process != "":
		return l.Process
	}
	fields := strings.Fields(l.Cmdline)
	if len(fields) == 0 {
		return ""
	}
	first := filepath.Base(strings.ReplaceAll(fields[0], `\`, "/"))
	if r := []rune(first); len(r) > 32 {
		first = string(r[:32])
	}
	return first
}
