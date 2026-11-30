package connect

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Resolved is what `ssh -G <alias>` says ssh would use for an alias.
type Resolved struct {
	User          string
	HostName      string
	Port          int
	IdentityFiles []string
	ProxyJump     string
	ProxyCommand  string
}

// ParseSSHG reads the output of `ssh -G <alias>`: one "keyword value" per line,
// keywords lowercased by ssh.
func ParseSSHG(output []byte) Resolved {
	var resolved Resolved
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 1024), maxConfigLineLen)
	for scanner.Scan() {
		keyword, value, found := strings.Cut(strings.TrimSpace(scanner.Text()), " ")
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(keyword) {
		case "user":
			resolved.User = value
		case "hostname":
			resolved.HostName = value
		case "port":
			if port, ok := parsePort(value); ok {
				resolved.Port = port
			}
		case "identityfile":
			resolved.IdentityFiles = append(resolved.IdentityFiles, value)
		case "proxyjump":
			if !strings.EqualFold(value, "none") {
				resolved.ProxyJump = value
			}
		case "proxycommand":
			if !strings.EqualFold(value, "none") {
				resolved.ProxyCommand = value
			}
		}
	}
	return resolved
}

// VSCodeSettings is what the connect screen reads from VS Code's settings.json.
type VSCodeSettings struct {
	// ConfigFile is remote.SSH.configFile, empty when VS Code uses ~/.ssh/config.
	ConfigFile string
	// Hosts are the keys of remote.SSH.remotePlatform: the hosts VS Code
	// connected to (aliases or user@host).
	Hosts []string
}

// ParseVSCodeSettings reads a VS Code settings.json, which is JSON with
// comments and trailing commas.
func ParseVSCodeSettings(payload []byte) (VSCodeSettings, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(stripJSONC(payload), &raw); err != nil {
		return VSCodeSettings{}, err
	}
	var settings VSCodeSettings
	if value, ok := raw["remote.SSH.configFile"]; ok {
		_ = json.Unmarshal(value, &settings.ConfigFile)
		settings.ConfigFile = strings.TrimSpace(settings.ConfigFile)
	}
	if value, ok := raw["remote.SSH.remotePlatform"]; ok {
		var platforms map[string]json.RawMessage
		if json.Unmarshal(value, &platforms) == nil {
			for host := range platforms {
				settings.Hosts = append(settings.Hosts, host)
			}
			sortStrings(settings.Hosts)
		}
	}
	return settings, nil
}

// stripJSONC removes // and /* */ comments outside strings, then the trailing
// commas before } and ], leaving plain JSON.
func stripJSONC(payload []byte) []byte {
	return removeTrailingCommas(removeJSONComments(payload))
}

// scanJSON calls visit for each byte outside a string; inside a string bytes
// are copied as they are.
func scanJSON(payload []byte, visit func(index int, out *bytes.Buffer) int) []byte {
	var out bytes.Buffer
	inString, escaped := false, false
	for index := 0; index < len(payload); index++ {
		character := payload[index]
		if inString {
			out.WriteByte(character)
			switch {
			case escaped:
				escaped = false
			case character == '\\':
				escaped = true
			case character == '"':
				inString = false
			}
			continue
		}
		if character == '"' {
			inString = true
			out.WriteByte(character)
			continue
		}
		index = visit(index, &out)
	}
	return out.Bytes()
}

func removeJSONComments(payload []byte) []byte {
	return scanJSON(payload, func(index int, out *bytes.Buffer) int {
		character := payload[index]
		if character == '/' && index+1 < len(payload) && payload[index+1] == '/' {
			for index < len(payload) && payload[index] != '\n' {
				index++
			}
			out.WriteByte('\n')
			return index
		}
		if character == '/' && index+1 < len(payload) && payload[index+1] == '*' {
			end := bytes.Index(payload[index+2:], []byte("*/"))
			out.WriteByte(' ')
			if end < 0 {
				return len(payload)
			}
			return index + end + 3
		}
		out.WriteByte(character)
		return index
	})
}

func removeTrailingCommas(payload []byte) []byte {
	return scanJSON(payload, func(index int, out *bytes.Buffer) int {
		character := payload[index]
		if character == ',' {
			next := index + 1
			for next < len(payload) && strings.IndexByte(" \t\r\n", payload[next]) >= 0 {
				next++
			}
			if next < len(payload) && (payload[next] == '}' || payload[next] == ']') {
				return index
			}
		}
		out.WriteByte(character)
		return index
	})
}

// LiveSession is an `ssh` process running now.
type LiveSession struct {
	PID         int
	Destination string
	Target      Target
	ConfigFile  string
}

// ParseProcessList reads `ps -A -o pid= -o args=` (macOS and Linux): a PID and
// the command line on each line. It keeps the ssh processes that hold a login
// session, not ssh's helpers (-G, -O, -W...) nor agentport's own tunnels.
func ParseProcessList(output []byte) []LiveSession {
	var sessions []LiveSession
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		name := strings.ToLower(filepath.Base(strings.ReplaceAll(fields[1], `\`, "/")))
		if name != "ssh" && name != "ssh.exe" {
			continue
		}
		// agentport's own ssh (tunnel, ControlMaster, terminal) runs with its
		// control socket or options under the agentport directory.
		if strings.Contains(strings.ToLower(strings.Join(fields[2:], " ")), "agentport") {
			continue
		}
		invocation, ok := parseSSHArguments(fields[2:])
		if !ok || !invocation.Session {
			continue
		}
		sessions = append(sessions, LiveSession{PID: pid, Destination: invocation.Destination, Target: invocation.Target, ConfigFile: invocation.ConfigFile})
	}
	return sessions
}

// HistoryHost is a server the shell history shows an `ssh user@host` to.
type HistoryHost struct {
	Target Target
	Count  int
	// LastUsed is zero when the history has no timestamps.
	LastUsed time.Time
}

// ParseShellHistory reads a zsh history (plain or extended format, ": <time>:<duration>;command")
// or a bash history (with optional "#<time>" lines) and returns the user@host
// servers its ssh commands connect to, most used first. Commands that name no
// user, run ssh helpers or cannot be read are skipped.
func ParseShellHistory(payload []byte) []HistoryHost {
	payload = unmetafyZsh(payload)
	byDestination := map[string]*HistoryHost{}
	var order []string
	var stamp time.Time
	var pending strings.Builder
	lines := strings.Split(string(payload), "\n")
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if pending.Len() == 0 {
			// bash writes "#<epoch>" before a command when HISTTIMEFORMAT is set.
			if seconds, ok := bashTimestamp(line); ok {
				stamp = time.Unix(seconds, 0).UTC()
				continue
			}
			if rest, seconds, ok := zshExtended(line); ok {
				stamp = time.Unix(seconds, 0).UTC()
				line = rest
			}
		}
		// zsh keeps a multi-line command with a backslash at the end of each line.
		if strings.HasSuffix(line, `\`) {
			pending.WriteString(strings.TrimSuffix(line, `\`))
			pending.WriteByte(' ')
			continue
		}
		pending.WriteString(line)
		command := pending.String()
		pending.Reset()
		for _, target := range sshTargetsInCommand(command) {
			key := target.Destination()
			host := byDestination[key]
			if host == nil {
				host = &HistoryHost{Target: target}
				byDestination[key] = host
				order = append(order, key)
			}
			host.Count++
			if stamp.After(host.LastUsed) {
				host.LastUsed = stamp
			}
		}
		stamp = time.Time{}
	}
	hosts := make([]HistoryHost, 0, len(order))
	for _, key := range order {
		hosts = append(hosts, *byDestination[key])
	}
	sortHistory(hosts)
	return hosts
}

func bashTimestamp(line string) (int64, bool) {
	if len(line) < 2 || line[0] != '#' {
		return 0, false
	}
	seconds, err := strconv.ParseInt(line[1:], 10, 64)
	return seconds, err == nil
}

// zshExtended reads ": 1700000000:0;command".
func zshExtended(line string) (string, int64, bool) {
	if !strings.HasPrefix(line, ": ") {
		return "", 0, false
	}
	header, command, found := strings.Cut(line[2:], ";")
	if !found {
		return "", 0, false
	}
	secondsText, _, _ := strings.Cut(header, ":")
	seconds, err := strconv.ParseInt(strings.TrimSpace(secondsText), 10, 64)
	if err != nil {
		return "", 0, false
	}
	return command, seconds, true
}

// unmetafyZsh undoes zsh's history encoding: a byte 0x83 marks the next byte,
// which was XORed with 0x20.
func unmetafyZsh(payload []byte) []byte {
	if bytes.IndexByte(payload, 0x83) < 0 {
		return payload
	}
	out := make([]byte, 0, len(payload))
	for index := 0; index < len(payload); index++ {
		if payload[index] == 0x83 && index+1 < len(payload) {
			index++
			out = append(out, payload[index]^0x20)
			continue
		}
		out = append(out, payload[index])
	}
	return out
}

// sshTargetsInCommand finds the `ssh user@host` commands of a shell command
// line, which may chain several commands with ; && || and |.
func sshTargetsInCommand(command string) []Target {
	var targets []Target
	for _, words := range shellCommands(command) {
		for len(words) > 0 && (strings.Contains(words[0], "=") && !strings.HasPrefix(words[0], "=") || words[0] == "command" || words[0] == "exec" || words[0] == "time" || words[0] == "noglob") {
			words = words[1:]
		}
		if len(words) < 2 || filepath.Base(words[0]) != "ssh" {
			continue
		}
		invocation, ok := parseSSHArguments(words[1:])
		if !ok || !invocation.Session || invocation.Target.User == "" || invocation.ConfigFile != "" {
			continue
		}
		targets = append(targets, invocation.Target)
	}
	return targets
}

// shellCommands splits a command line into simple commands and their words. It
// knows single and double quotes and backslashes, enough for history lines; it
// does not expand anything.
func shellCommands(line string) [][]string {
	var commands [][]string
	var words []string
	var word strings.Builder
	inWord := false
	flushWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	flushCommand := func() {
		flushWord()
		if len(words) > 0 {
			commands = append(commands, words)
		}
		words = nil
	}
	for index := 0; index < len(line); index++ {
		character := line[index]
		switch character {
		case '\'':
			end := strings.IndexByte(line[index+1:], '\'')
			if end < 0 {
				return commands
			}
			word.WriteString(line[index+1 : index+1+end])
			inWord = true
			index += end + 1
		case '"':
			end := strings.IndexByte(line[index+1:], '"')
			if end < 0 {
				return commands
			}
			word.WriteString(line[index+1 : index+1+end])
			inWord = true
			index += end + 1
		case '\\':
			if index+1 < len(line) {
				index++
				word.WriteByte(line[index])
				inWord = true
			}
		case ' ', '\t':
			flushWord()
		case ';', '&', '|', '(', ')', '`':
			flushCommand()
		default:
			word.WriteByte(character)
			inWord = true
		}
	}
	flushCommand()
	return commands
}

// puttySessionsKey is the registry key, lowercased, under which PuTTY keeps
// one subkey per saved session.
const puttySessionsKey = `\software\simontatham\putty\sessions\`

// PuTTYSession is a saved PuTTY session that connects over SSH.
type PuTTYSession struct {
	Name   string
	Target Target
}

// ParsePuTTYRegistry reads the PuTTY sessions under
// HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions, either as a .reg
// export (`reg export`) or as the output of `reg query ... /s`. Sessions for
// other protocols, without a host or with an invalid one are skipped.
func ParsePuTTYRegistry(text string) []PuTTYSession {
	type values struct {
		name, host, user, protocol string
		port                       int
	}
	var sessions []PuTTYSession
	var current *values
	flush := func() {
		if current == nil || current.host == "" {
			return
		}
		if current.protocol != "" && current.protocol != "ssh" {
			return
		}
		target, ok := parseHostPort(current.host, false)
		if !ok {
			return
		}
		if target.User == "" && validUser(current.user) {
			target.User = current.user
		}
		if current.port != 0 {
			target.Port = current.port
		}
		sessions = append(sessions, PuTTYSession{Name: current.name, Target: target})
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		key := strings.Trim(line, "[]")
		if index := strings.Index(strings.ToLower(key), puttySessionsKey); index >= 0 && strings.HasPrefix(strings.ToUpper(key), "HKEY_") {
			flush()
			name := key[index+len(puttySessionsKey):]
			if decoded, err := url.PathUnescape(name); err == nil {
				name = decoded
			}
			current = &values{name: name}
			continue
		}
		if current == nil || line == "" {
			continue
		}
		name, kind, value := registryValue(line)
		switch strings.ToLower(name) {
		case "hostname":
			current.host = value
		case "username":
			current.user = value
		case "protocol":
			current.protocol = strings.ToLower(value)
		case "portnumber":
			if port, ok := registryNumber(kind, value); ok && port > 0 && port <= 65535 {
				current.port = port
			}
		}
	}
	flush()
	return sessions
}

// registryValue reads one value line: `"Name"="text"` or `"Name"=dword:00000016`
// from a .reg file, or `Name    REG_SZ    text` from reg query.
func registryValue(line string) (name, kind, value string) {
	if strings.HasPrefix(line, `"`) {
		end := strings.Index(line[1:], `"`)
		if end < 0 {
			return "", "", ""
		}
		name = line[1 : end+1]
		rest := strings.TrimPrefix(line[end+2:], "=")
		if strings.HasPrefix(rest, `"`) && strings.HasSuffix(rest, `"`) && len(rest) >= 2 {
			unescaped := strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(rest[1 : len(rest)-1])
			return name, "REG_SZ", unescaped
		}
		if hex, found := strings.CutPrefix(rest, "dword:"); found {
			return name, "REG_DWORD", "0x" + hex
		}
		return name, "", rest
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || !strings.HasPrefix(fields[1], "REG_") {
		return "", "", ""
	}
	// The text of a REG_SZ may contain spaces: it is everything after the type.
	index := strings.Index(line, fields[1]) + len(fields[1])
	return fields[0], fields[1], strings.TrimSpace(line[index:])
}

func registryNumber(kind, value string) (int, bool) {
	if kind != "REG_DWORD" {
		return 0, false
	}
	number, err := strconv.ParseInt(strings.TrimPrefix(strings.ToLower(value), "0x"), 16, 64)
	if err != nil {
		return 0, false
	}
	return int(number), true
}
