package portscan

import "strings"

// cgroupScopes are the prefixes container engines give the cgroup of a
// container, with the engine each one means. "libpod-conmon-" is podman's
// monitor process, not the container, so it is matched first and ignored.
var cgroupScopes = []struct{ prefix, engine string }{
	{"libpod-conmon-", ""},
	{"docker-", "docker"},
	{"libpod-", "podman"},
	{"cri-containerd-", "containerd"},
	{"nerdctl-", "containerd"},
	{"crio-", "cri-o"},
}

// cgroupParents are the parent folders under which cgroupfs drivers put a
// container's cgroup, named by its bare id.
var cgroupParents = map[string]string{
	"docker":     "docker",
	"libpod":     "podman",
	"containerd": "containerd",
	"default":    "containerd", // the containerd namespace nerdctl uses
	"kubepods":   "containerd",
	"moby":       "docker",
}

// parseCgroupContainer finds the container id in the content of
// /proc/<pid>/cgroup and names the engine that runs it. It understands cgroup
// v1 lines ("12:pids:/docker/<id>") and v2 ones ("0::/system.slice/docker-<id>.scope"),
// for docker, podman (libpod), containerd, nerdctl and CRI-O, and the
// kubepods hierarchy. A process outside any container gives "", "".
func parseCgroupContainer(content string) (id, engine string) {
	for _, line := range strings.Split(content, "\n") {
		// hierarchy-ID:controller-list:cgroup-path
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 {
			continue
		}
		if id, engine := containerInPath(parts[2]); id != "" {
			return id, engine
		}
	}
	return "", ""
}

// containerInPath looks at each element of a cgroup path, from the deepest
// one, for a 64-hex container id.
func containerInPath(path string) (string, string) {
	elems := strings.Split(strings.Trim(path, "/"), "/")
	for i := len(elems) - 1; i >= 0; i-- {
		elem := strings.TrimSuffix(elems[i], ".scope")
		for _, s := range cgroupScopes {
			if rest, ok := strings.CutPrefix(elem, s.prefix); ok {
				if s.engine == "" {
					return "", "" // the conmon of a podman container
				}
				if isContainerID(rest) {
					return rest, s.engine
				}
				break
			}
		}
		if !isContainerID(elem) {
			continue
		}
		engine := "docker"
		for j := i - 1; j >= 0; j-- {
			if e, ok := cgroupParents[elems[j]]; ok {
				engine = e
				break
			}
		}
		return elem, engine
	}
	return "", ""
}

// isContainerID reports whether s is a full container id: 64 lowercase hex digits.
func isContainerID(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// shortID is the 12-digit form of a container id that docker ps prints.
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
