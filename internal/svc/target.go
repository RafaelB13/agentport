package svc

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Version is the version of the JSON answer of `agentport svc --json`. The
// Companion uses it to tell an answer from other output.
const Version = 1

// Tail bounds: the default number of lines and the most a caller may ask for.
const (
	DefaultTail = 200
	MaxTail     = 5000
)

// maxPID is the largest pid Linux hands out (pid_max is at most 2^22).
const maxPID = 1 << 22

// maxSince bounds a --since unix time, well past any real clock.
const maxSince = int64(1) << 40

// Kind is what serves a port.
type Kind string

const (
	KindContainer Kind = "container" // a docker or podman container
	KindUnit      Kind = "systemd"   // a process in a systemd service unit
	KindProcess   Kind = "process"   // any other process, or one this user cannot see
)

// Reasons say why an answer is not OK. The panel words them in its language.
const (
	ReasonInvalid      = "invalid"            // a flag or a value is wrong
	ReasonNotListening = "not_listening"      // nothing listens on the port
	ReasonPlainProcess = "plain_process"      // a process outside any container or service unit
	ReasonUnknownOwner = "unknown_owner"      // the owner belongs to another user and cannot be seen
	ReasonOwnerChanged = "owner_changed"      // the port is now served by another container or process
	ReasonSystemUnit   = "system_unit"        // a system unit: restart it with sudo (see Command)
	ReasonOtherUser    = "other_user_unit"    // a user unit of another user's manager
	ReasonEngine       = "unsupported_engine" // a container engine other than docker or podman
	ReasonToolMissing  = "tool_missing"       // docker, podman, journalctl or systemctl is not installed
	ReasonFailed       = "failed"             // the command ran and failed; Message has its error
)

// Target is what serves a port, as far as logs and restarts need.
type Target struct {
	Kind        Kind   `json:"kind"`
	Port        int    `json:"port,omitempty"`
	PID         int    `json:"pid,omitempty"`
	Process     string `json:"process,omitempty"`
	ContainerID string `json:"container_id,omitempty"`
	Container   string `json:"container,omitempty"`
	Image       string `json:"image,omitempty"`
	Engine      string `json:"engine,omitempty"`
	Unit        string `json:"unit,omitempty"`
	// UserUnit is set for a unit of a user's own systemd manager (user@UID.service).
	UserUnit bool `json:"user_unit,omitempty"`
	// OtherUser is set when that manager belongs to another user than this one.
	OtherUser bool `json:"other_user,omitempty"`
}

// Name is how a target is named in messages: the container, the unit, or the process.
func (t Target) Name() string {
	switch {
	case t.Container != "":
		return t.Container
	case t.ContainerID != "":
		return t.ContainerID
	case t.Unit != "":
		return t.Unit
	case t.Process != "":
		return t.Process
	case t.PID != 0:
		return "pid " + strconv.Itoa(t.PID)
	}
	return ""
}

// Error is a resolution or validation failure with its reason.
type Error struct {
	Reason  string
	Message string
}

func (e *Error) Error() string { return e.Message }

func failure(reason, format string, args ...any) *Error {
	return &Error{Reason: reason, Message: fmt.Sprintf(format, args...)}
}

// ValidPort reports whether port is a TCP port number.
func ValidPort(port int) bool { return port >= 1 && port <= 65535 }

// ValidPID reports whether pid can be a process id.
func ValidPID(pid int) bool { return pid >= 1 && pid <= maxPID }

// ValidSince reports whether since is a usable unix time in seconds.
func ValidSince(since int64) bool { return since >= 1 && since <= maxSince }

// ValidContainerID reports whether id is a container id as docker and podman
// print them: 12 to 64 lowercase hex digits.
func ValidContainerID(id string) bool {
	if len(id) < 12 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ClampTail keeps a requested line count within 1..MaxTail; zero or less means
// the default.
func ClampTail(tail int) int {
	switch {
	case tail <= 0:
		return DefaultTail
	case tail > MaxTail:
		return MaxTail
	}
	return tail
}

// sameContainer reports whether two container ids, short or full, name the
// same container: they agree on the first 12 digits.
func sameContainer(a, b string) bool {
	return len(a) >= 12 && len(b) >= 12 && a[:12] == b[:12]
}

// unitName matches a plain systemd service name: letters, digits and :_.@\-,
// not starting with a dash, ending in .service. Escaped characters (\x2d)
// are kept as systemd writes them.
var unitName = regexp.MustCompile(`^[A-Za-z0-9:_.@\\][A-Za-z0-9:_.@\\-]*\.service$`)

// ValidUnit reports whether unit is a service unit name safe to pass as an argument.
func ValidUnit(unit string) bool { return len(unit) <= 255 && unitName.MatchString(unit) }

// userManager matches the cgroup of a user's systemd manager, user@1000.service.
var userManager = regexp.MustCompile(`^user@([0-9]+)\.service$`)

// cgroupUnit is the service unit a process runs in.
type cgroupUnit struct {
	unit string
	user bool // a unit of a user manager
	uid  int  // the uid of that manager
}

// parseCgroupUnit finds the systemd service unit in the content of
// /proc/<pid>/cgroup. It reads the unified hierarchy ("0::/system.slice/x.service")
// first, then the name=systemd hierarchy of cgroup v1, then any other line,
// and takes the deepest *.service in the path. A unit under user@UID.service
// is a user unit of that uid. A process in no service (a login session, a
// terminal's scope, a container) gives ok false.
func parseCgroupUnit(content string) (cgroupUnit, bool) {
	var unified, named, other []string
	for _, line := range strings.Split(content, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 {
			continue
		}
		switch {
		case parts[0] == "0" && parts[1] == "":
			unified = append(unified, parts[2])
		case parts[1] == "name=systemd":
			named = append(named, parts[2])
		default:
			other = append(other, parts[2])
		}
	}
	for _, paths := range [][]string{unified, named, other} {
		for _, path := range paths {
			if unit, ok := unitInPath(path); ok {
				return unit, true
			}
		}
	}
	return cgroupUnit{}, false
}

func unitInPath(path string) (cgroupUnit, bool) {
	elems := strings.Split(strings.Trim(path, "/"), "/")
	for i := len(elems) - 1; i >= 0; i-- {
		if !strings.HasSuffix(elems[i], ".service") {
			continue
		}
		// A process right under a user's manager (its own init.scope, or the
		// scope of an app or a terminal the user started) is in no service.
		if !ValidUnit(elems[i]) || userManager.MatchString(elems[i]) {
			return cgroupUnit{}, false
		}
		found := cgroupUnit{unit: elems[i]}
		for j := i - 1; j >= 0; j-- {
			if m := userManager.FindStringSubmatch(elems[j]); m != nil {
				uid, err := strconv.Atoi(m[1])
				if err != nil {
					return cgroupUnit{}, false
				}
				found.user, found.uid = true, uid
				break
			}
		}
		return found, true
	}
	return cgroupUnit{}, false
}
