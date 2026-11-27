package namedurl

import (
	"errors"
	"strconv"
	"strings"
)

// Target is what a Host header asks for. An empty Profile is the index of all
// profiles (bare localhost); an empty Name is the index of one profile.
type Target struct {
	Name    string
	Profile string
	// RemotePort is set when Name is a port number: <remote_port>.<profile>.localhost.
	RemotePort int
	// Deep marks a name with more labels than <name>.<profile>.localhost.
	Deep bool
}

// errForeignHost is returned for any Host that is not localhost or *.localhost.
var errForeignHost = errors.New("host is not a .localhost name")

// ParseHost reads a Host header value. Only localhost and its subdomains are
// accepted, with an optional port; case and one trailing dot are ignored. IP
// literals and every other name are refused, which is what protects the proxy
// from DNS rebinding: a page on another site cannot make the browser send it a
// localhost Host.
func ParseHost(value string) (Target, error) {
	host := value
	if strings.HasPrefix(host, "[") {
		return Target{}, errForeignHost
	}
	if cut := strings.IndexByte(host, ':'); cut >= 0 {
		port := host[cut+1:]
		host = host[:cut]
		if !validPortText(port) {
			return Target{}, errors.New("host has an invalid port")
		}
	}
	host = strings.ToLower(host)
	host = strings.TrimSuffix(host, ".")
	if host != Suffix && !strings.HasSuffix(host, "."+Suffix) {
		return Target{}, errForeignHost
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !validLabel(label) {
			return Target{}, errors.New("host has an invalid label")
		}
	}
	labels = labels[:len(labels)-1]
	switch len(labels) {
	case 0:
		return Target{}, nil
	case 1:
		return Target{Profile: labels[0]}, nil
	case 2:
		target := Target{Name: labels[0], Profile: labels[1]}
		if port, err := strconv.Atoi(target.Name); err == nil && allDigits(target.Name) && target.Name[0] != '0' && port >= 1 && port <= 65535 {
			target.RemotePort = port
		}
		return target, nil
	default:
		return Target{Deep: true}, nil
	}
}

// validPortText reports whether s is a decimal TCP port 1-65535.
func validPortText(s string) bool {
	if !allDigits(s) || len(s) > 5 {
		return false
	}
	port, err := strconv.Atoi(s)
	return err == nil && port >= 1 && port <= 65535
}
