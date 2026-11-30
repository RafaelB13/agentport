// Package connect finds the SSH servers this machine already knows and checks
// them, for the connect screen of the standalone panel (`agentport open`).
//
// Discovery only reads local files and the local process list; nothing is sent
// anywhere, and nothing under ~/.ssh is written. The parsers are pure functions
// over bytes, so they are tested with fixtures and never with the real home.
package connect

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// maxDestination bounds an SSH destination or alias.
const maxDestination = 255

// ValidAlias reports whether name can be passed to ssh as a Host alias: it
// cannot start with a dash, so ssh never reads it as an option, and it uses only
// the characters of a host name.
func ValidAlias(name string) bool {
	if name == "" || len(name) > maxDestination || strings.HasPrefix(name, "-") {
		return false
	}
	for _, character := range name {
		if !aliasCharacter(character) {
			return false
		}
	}
	return true
}

func aliasCharacter(character rune) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
		(character >= '0' && character <= '9') || character == '.' || character == '-' || character == '_'
}

// validUser reports whether user is a plain login name.
func validUser(user string) bool {
	if user == "" || len(user) > 64 || strings.HasPrefix(user, "-") {
		return false
	}
	for _, character := range user {
		if !aliasCharacter(character) {
			return false
		}
	}
	return true
}

// validHost reports whether host is a host name, an alias or an IP address
// (IPv6 without brackets).
func validHost(host string) bool {
	if host == "" || len(host) > maxDestination || strings.HasPrefix(host, "-") {
		return false
	}
	if ip := net.ParseIP(strings.SplitN(host, "%", 2)[0]); ip != nil {
		return true
	}
	return ValidAlias(host)
}

// ValidDestination reports whether destination is safe to pass to ssh as its
// destination argument: [user@]host or ssh://[user@]host[:port]. It never starts
// with a dash and contains no spaces, quotes or shell characters.
func ValidDestination(destination string) bool {
	_, ok := ParseDestination(destination)
	return ok
}

// Target is a parsed SSH destination.
type Target struct {
	User string
	Host string
	// Port is 0 when the destination does not name one.
	Port int
}

// ParseDestination reads [user@]host or ssh://[user@]host[:port], the forms ssh
// accepts as a destination.
func ParseDestination(destination string) (Target, bool) {
	if destination == "" || len(destination) > maxDestination || strings.HasPrefix(destination, "-") {
		return Target{}, false
	}
	if rest, found := strings.CutPrefix(destination, "ssh://"); found {
		return parseHostPort(rest, true)
	}
	return parseHostPort(destination, false)
}

// parseHostPort reads [user@]host, and with allowPort also [user@]host:port and
// [user@][ipv6]:port.
func parseHostPort(text string, allowPort bool) (Target, bool) {
	var target Target
	if index := strings.LastIndex(text, "@"); index >= 0 {
		target.User = text[:index]
		if !validUser(target.User) {
			return Target{}, false
		}
		text = text[index+1:]
	}
	if strings.HasPrefix(text, "[") {
		end := strings.Index(text, "]")
		if end < 0 {
			return Target{}, false
		}
		host, rest := text[1:end], text[end+1:]
		if net.ParseIP(strings.SplitN(host, "%", 2)[0]) == nil {
			return Target{}, false
		}
		target.Host = host
		if rest == "" {
			return target, true
		}
		if !allowPort || !strings.HasPrefix(rest, ":") {
			return Target{}, false
		}
		port, ok := parsePort(rest[1:])
		if !ok {
			return Target{}, false
		}
		target.Port = port
		return target, true
	}
	if allowPort && strings.Count(text, ":") == 1 {
		host, portText, _ := strings.Cut(text, ":")
		port, ok := parsePort(portText)
		if !ok {
			return Target{}, false
		}
		text, target.Port = host, port
	}
	if !validHost(text) {
		return Target{}, false
	}
	target.Host = text
	return target, true
}

func parsePort(text string) (int, bool) {
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != text {
		return 0, false
	}
	return port, true
}

// Destination writes the target as an ssh destination: user@host, or the URI
// form ssh://user@host:port when it has a port other than 22.
func (t Target) Destination() string {
	host := t.Host
	user := ""
	if t.User != "" {
		user = t.User + "@"
	}
	if t.Port == 0 || t.Port == 22 {
		return user + host
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "ssh://" + user + host + ":" + strconv.Itoa(t.Port)
}

// ParseTyped reads what a person typed in the connect screen: an alias,
// user@host, user@host:port, user@[ipv6]:port or ssh://user@host:port. It
// returns the destination to give ssh.
func ParseTyped(input string) (string, error) {
	text := strings.TrimSpace(input)
	text = strings.TrimPrefix(text, "ssh ")
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("type a server as user@host")
	}
	if strings.HasPrefix(text, "-") {
		return "", fmt.Errorf("an SSH destination must not start with a dash")
	}
	if strings.HasPrefix(text, "ssh://") {
		if _, ok := ParseDestination(text); !ok {
			return "", fmt.Errorf("%q is not a valid SSH destination", text)
		}
		return text, nil
	}
	target, ok := parseHostPort(text, true)
	if !ok {
		// An unbracketed IPv6 address has several colons and no port.
		target, ok = parseHostPort(text, false)
	}
	if !ok {
		return "", fmt.Errorf("%q is not a valid SSH destination; use user@host", text)
	}
	return target.Destination(), nil
}

// sshFlags take no value; sshValueOptions take one, glued (-p22) or as the
// next argument (-p 22). This is the option set of OpenSSH's ssh(1).
const (
	sshFlags        = "46AaCfGgKkMNnqsTtVvXxYy"
	sshValueOptions = "BbcDEeFIiJLlmOopQRSWw"
)

// sshInvocation is what an `ssh ...` command line asks for.
type sshInvocation struct {
	Target Target
	// Destination is the destination argument as written.
	Destination string
	ConfigFile  string
	Jump        string
	// Session is false for invocations that open no login session: -G (print
	// the configuration), -V, -Q, -O (control a master), -W (stdio forward for a
	// jump host).
	Session bool
}

// parseSSHArguments reads the arguments that follow `ssh`. As OpenSSH does, it
// reads options before and right after the destination; the first other word
// after the destination starts the remote command. It returns false for a
// command line it cannot read, such as an unknown option.
func parseSSHArguments(arguments []string) (sshInvocation, bool) {
	options := sshOptions{invocation: sshInvocation{Session: true}}
	index, ok := options.parse(arguments, 0)
	if !ok || index >= len(arguments) {
		return sshInvocation{}, false
	}
	destination := arguments[index]
	if !options.terminated {
		if _, ok := options.parse(arguments, index+1); !ok {
			return sshInvocation{}, false
		}
	}
	invocation := options.invocation
	invocation.Destination = destination
	target, ok := ParseDestination(destination)
	if !ok {
		return sshInvocation{}, false
	}
	if target.User == "" && options.user != "" {
		if !validUser(options.user) {
			return sshInvocation{}, false
		}
		target.User = options.user
	}
	if target.Port == 0 {
		target.Port = options.port
	}
	invocation.Target = target
	return invocation, true
}

// sshOptions collects the options of an ssh command line.
type sshOptions struct {
	invocation sshInvocation
	user       string
	port       int
	// terminated is set by "--": what follows is no option.
	terminated bool
}

// parse reads option words from index on and returns the index of the first
// word that is not an option.
func (o *sshOptions) parse(arguments []string, index int) (int, bool) {
	for ; index < len(arguments); index++ {
		argument := arguments[index]
		if argument == "--" {
			o.terminated = true
			return index + 1, true
		}
		if !strings.HasPrefix(argument, "-") || argument == "-" {
			return index, true
		}
		for position := 1; position < len(argument); position++ {
			option := argument[position]
			if strings.IndexByte(sshFlags, option) >= 0 {
				if option == 'G' || option == 'V' {
					o.invocation.Session = false
				}
				continue
			}
			if strings.IndexByte(sshValueOptions, option) < 0 {
				return index, false
			}
			value := argument[position+1:]
			if value == "" {
				index++
				if index >= len(arguments) {
					return index, false
				}
				value = arguments[index]
			}
			if !o.value(option, value) {
				return index, false
			}
			break
		}
	}
	return index, true
}

// value records the value of one option.
func (o *sshOptions) value(option byte, value string) bool {
	switch option {
	case 'l':
		o.user = value
	case 'p':
		port, ok := parsePort(value)
		if !ok {
			return false
		}
		o.port = port
	case 'F':
		o.invocation.ConfigFile = value
	case 'J':
		o.invocation.Jump = value
	case 'o':
		key, optionValue := splitOption(value)
		switch key {
		case "user":
			o.user = optionValue
		case "port":
			if port, ok := parsePort(optionValue); ok {
				o.port = port
			}
		case "proxyjump":
			o.invocation.Jump = optionValue
		}
	case 'O', 'Q', 'W':
		o.invocation.Session = false
	}
	return true
}

// splitOption reads an -o argument: Key=Value or Key Value, the key lowercased.
func splitOption(text string) (string, string) {
	key, value, found := strings.Cut(text, "=")
	if !found {
		key, value, _ = strings.Cut(text, " ")
	}
	return strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
}

// ValidProfileName reports whether name is a valid Companion profile name.
func ValidProfileName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, character := range name {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') &&
			(character < '0' || character > '9') && character != '-' && character != '_' {
			return false
		}
	}
	return true
}
