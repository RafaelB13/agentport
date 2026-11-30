package connect

import (
	"bufio"
	"bytes"
	"path/filepath"
	"sort"
	"strings"
)

// Limits of the ssh_config reader. A config is small; these only stop a
// pathological file (or an Include loop) from costing time or memory.
const (
	maxConfigBytes   = 1 << 20
	maxIncludeDepth  = 16
	maxConfigHosts   = 500
	maxConfigFiles   = 128
	maxConfigLineLen = 4096
)

// HostEntry is one concrete Host alias of an ssh_config file. Wildcard
// patterns are not entries: they are no host one can connect to.
type HostEntry struct {
	Alias string
	// File is the file that declares the alias first.
	File string
	// The directives written in the alias's blocks, first value wins as in ssh.
	// They are a fallback for when `ssh -G` cannot resolve the alias.
	HostName     string
	User         string
	Port         string
	IdentityFile string
	ProxyJump    string
}

// ConfigReader reads an ssh_config file and its Include files. Home is the home
// directory that ~ and relative Include paths resolve against; ReadFile and Glob
// are injected so tests read fixtures and never the real home.
type ConfigReader struct {
	Home     string
	ReadFile func(path string) ([]byte, error)
	Glob     func(pattern string) ([]string, error)
}

// configParse is the state of one read: the entries found so far and the block
// the current line belongs to.
type configParse struct {
	reader  ConfigReader
	entries []*HostEntry
	byAlias map[string]*HostEntry
	visited map[string]bool
	files   int
	// block holds the entries the current Host line declared; nil outside any
	// concrete Host block (before the first Host, under a wildcard-only Host or
	// in a Match block).
	block []*HostEntry
	// inMatch is true in a Match block, whose conditions are not evaluated here.
	inMatch bool
}

// Hosts returns the concrete aliases of the config at path, in file order.
// A missing file is no error: it just has no hosts.
func (c ConfigReader) Hosts(path string) []HostEntry {
	parse := &configParse{reader: c, byAlias: map[string]*HostEntry{}, visited: map[string]bool{}}
	parse.file(path, 0)
	hosts := make([]HostEntry, 0, len(parse.entries))
	for _, entry := range parse.entries {
		hosts = append(hosts, *entry)
	}
	return hosts
}

func (p *configParse) file(path string, depth int) {
	if depth > maxIncludeDepth || p.visited[path] || p.files >= maxConfigFiles {
		return
	}
	p.visited[path] = true
	p.files++
	payload, err := p.reader.ReadFile(path)
	if err != nil {
		return
	}
	if len(payload) > maxConfigBytes {
		payload = payload[:maxConfigBytes]
	}
	scanner := bufio.NewScanner(bytes.NewReader(payload))
	scanner.Buffer(make([]byte, 0, 1024), maxConfigLineLen)
	for scanner.Scan() {
		keyword, arguments := configLine(scanner.Text())
		if keyword == "" {
			continue
		}
		p.directive(path, keyword, arguments, depth)
	}
}

func (p *configParse) directive(path, keyword string, arguments []string, depth int) {
	switch keyword {
	case "host":
		p.inMatch = false
		p.block = nil
		for _, pattern := range arguments {
			if !concreteHost(pattern) {
				continue
			}
			entry := p.byAlias[pattern]
			if entry == nil {
				if len(p.entries) >= maxConfigHosts {
					continue
				}
				entry = &HostEntry{Alias: pattern, File: path}
				p.byAlias[pattern] = entry
				p.entries = append(p.entries, entry)
			}
			p.block = append(p.block, entry)
		}
	case "match":
		// A Match block's conditions (host, user, exec...) are not evaluated:
		// its directives and its Include lines are skipped.
		p.inMatch = true
		p.block = nil
	case "include":
		if p.inMatch {
			return
		}
		block := p.block
		for _, pattern := range arguments {
			for _, included := range p.includeFiles(pattern) {
				p.file(included, depth+1)
				// As in ssh, an included file's Host lines do not change the block
				// of the lines that follow the Include.
				p.block, p.inMatch = block, false
			}
		}
	default:
		if len(arguments) == 0 {
			return
		}
		for _, entry := range p.block {
			setFirst(entry, keyword, arguments[0])
		}
	}
}

// setFirst records a directive for an entry unless an earlier block set it:
// for each parameter, ssh uses the first value it obtains.
func setFirst(entry *HostEntry, keyword, value string) {
	var field *string
	switch keyword {
	case "hostname":
		field = &entry.HostName
	case "user":
		field = &entry.User
	case "port":
		field = &entry.Port
	case "identityfile":
		field = &entry.IdentityFile
	case "proxyjump":
		field = &entry.ProxyJump
	default:
		return
	}
	if *field == "" {
		*field = value
	}
}

// includeFiles expands an Include argument: ~ is the home directory, and a
// relative path is relative to ~/.ssh, as ssh_config(5) says for a user
// configuration. Globs are expanded and sorted, as ssh does.
func (p *configParse) includeFiles(pattern string) []string {
	if pattern == "" {
		return nil
	}
	if pattern == "~" || strings.HasPrefix(pattern, "~/") {
		pattern = filepath.Join(p.reader.Home, strings.TrimPrefix(pattern, "~"))
	} else if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(p.reader.Home, ".ssh", pattern)
	}
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}
	}
	matches, err := p.reader.Glob(pattern)
	if err != nil {
		return nil
	}
	sort.Strings(matches)
	return matches
}

// concreteHost reports whether a Host pattern names one host: no wildcard, no
// negation and a valid alias.
func concreteHost(pattern string) bool {
	if strings.ContainsAny(pattern, "*?!") {
		return false
	}
	return ValidAlias(pattern)
}

// configLine splits an ssh_config line into its lowercased keyword and its
// arguments. It accepts "Keyword value", "Keyword=value" and "Keyword = value",
// double-quoted arguments, and # comments (a whole line, or an unquoted token
// that starts with #). An empty keyword means the line has no directive.
func configLine(line string) (string, []string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", nil
	}
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return strings.ToLower(line), nil
	}
	keyword := strings.ToLower(line[:end])
	rest := strings.TrimLeft(line[end:], " \t")
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimLeft(rest[1:], " \t")
	}
	return keyword, configArguments(rest)
}

// configArguments splits the arguments of a directive on blanks, keeping
// double-quoted text together. An unterminated quote drops the line's rest.
func configArguments(text string) []string {
	var arguments []string
	var current strings.Builder
	inToken, quoted := false, false
	for index := 0; index < len(text); index++ {
		character := text[index]
		switch {
		case quoted:
			if character == '"' {
				quoted = false
			} else {
				current.WriteByte(character)
			}
		case character == '"':
			quoted, inToken = true, true
		case character == ' ' || character == '\t':
			if inToken {
				arguments = append(arguments, current.String())
				current.Reset()
				inToken = false
			}
		case character == '#' && !inToken:
			return arguments
		default:
			current.WriteByte(character)
			inToken = true
		}
	}
	if quoted {
		return arguments
	}
	if inToken {
		arguments = append(arguments, current.String())
	}
	return arguments
}
