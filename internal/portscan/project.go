package portscan

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// projectMarkers are the files that make a folder a project root, in the
// order they are tried within one folder. The first ones also carry a
// package name; the others give the folder's name.
var projectMarkers = []string{
	"package.json", "pyproject.toml", "Cargo.toml", "composer.json", "deno.json", "deno.jsonc", "go.mod",
	"Gemfile", "pom.xml", "build.gradle", "build.gradle.kts", ".git",
}

// projectLevels is how many folders, the working directory included, are
// searched for a marker.
const projectLevels = 4

// maxManifest caps how much of a manifest is read for the package name.
const maxManifest = 64 << 10

// project is what findProject learns about a working directory.
type project struct {
	name string
	dir  string
}

// projectFinder finds the project around a working directory with a few
// stats per folder and at most one small read; it never lists a folder. Its
// file access is a parameter so tests can use a temp tree.
type projectFinder struct {
	home        string
	homeParents []string // folders whose children are users' homes
	stat        func(string) (fs.FileInfo, error)
	read        func(path string, max int64) ([]byte, error)
	cache       map[string]project // by working directory, for one scan
}

func newProjectFinder() *projectFinder {
	home, _ := os.UserHomeDir()
	return &projectFinder{home: home, homeParents: []string{"/home", "/Users", "/var/home"}, stat: os.Stat, read: readHead,
		cache: map[string]project{}}
}

// find returns the nearest folder at or above cwd, at most projectLevels
// deep, that holds a project marker, named after its package or, without
// one, after the folder. It stops at the user's home, at another user's home
// and at the root, so a dotfiles repository does not name every process.
func (f *projectFinder) find(cwd string) project {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return project{}
	}
	if p, ok := f.cache[cwd]; ok {
		return p
	}
	var found project
	dir := filepath.Clean(cwd)
	for level := 0; level < projectLevels && !f.stopAt(dir); level++ {
		if marker := f.marker(dir); marker != "" {
			name := packageName(marker, f.readManifest(dir, marker))
			if name == "" {
				name = filepath.Base(dir)
			}
			found = project{name: cleanName(name), dir: dir}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	f.cache[cwd] = found
	return found
}

func (f *projectFinder) stopAt(dir string) bool {
	if dir == f.home || dir == "/root" || filepath.Dir(dir) == dir {
		return true // the root, and the homes of this user and of root
	}
	return slices.Contains(f.homeParents, filepath.Dir(dir)) // another user's home
}

func (f *projectFinder) marker(dir string) string {
	for _, m := range projectMarkers {
		if _, err := f.stat(filepath.Join(dir, m)); err == nil {
			return m
		}
	}
	return ""
}

func (f *projectFinder) readManifest(dir, marker string) []byte {
	switch marker {
	case "package.json", "pyproject.toml", "Cargo.toml", "composer.json", "deno.json", "deno.jsonc", "go.mod":
		data, err := f.read(filepath.Join(dir, marker), maxManifest)
		if err != nil {
			return nil
		}
		return data
	}
	return nil
}

// readHead reads at most max bytes of a regular file.
func readHead(path string, max int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	return io.ReadAll(io.LimitReader(file, max))
}

var (
	jsonName  = regexp.MustCompile(`"name"\s*:\s*"([^"\\]{1,200})"`)
	tomlName  = regexp.MustCompile(`^name\s*=\s*["']([^"']{1,200})["']`)
	tomlTable = regexp.MustCompile(`^\[\s*([A-Za-z0-9_.\-]+)\s*\]`)
	goModule  = regexp.MustCompile(`(?m)^module\s+"?([^\s"]+)"?`)
)

// packageName reads the package name from a manifest, or "" when it has none.
// The parse is deliberately light: JSON is decoded (or, when truncated, its
// first "name" taken), TOML is read line by line, and go.mod's module path
// gives its last element. Scopes and vendors are dropped: "@acme/site" and
// "acme/site" read "site".
func packageName(marker string, data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var name string
	switch marker {
	case "package.json", "composer.json", "deno.json", "deno.jsonc":
		var manifest struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(data, &manifest); err == nil {
			name = manifest.Name
		} else if m := jsonName.FindSubmatch(data); m != nil {
			name = string(m[1])
		}
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			name = name[i+1:]
		}
	case "pyproject.toml":
		name = tomlTableName(data, "project", "tool.poetry")
	case "Cargo.toml":
		name = tomlTableName(data, "package")
	case "go.mod":
		if m := goModule.FindSubmatch(data); m != nil {
			parts := strings.Split(string(m[1]), "/")
			name = parts[len(parts)-1]
			if len(parts) > 1 && isMajorVersion(name) {
				name = parts[len(parts)-2]
			}
		}
	}
	return strings.TrimSpace(name)
}

// tomlTableName returns the name key of the first of tables found in data.
func tomlTableName(data []byte, tables ...string) string {
	current := ""
	found := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if m := tomlTable.FindStringSubmatch(line); m != nil {
			current = m[1]
			continue
		}
		if m := tomlName.FindStringSubmatch(line); m != nil {
			if _, seen := found[current]; !seen {
				found[current] = m[1]
			}
		}
	}
	for _, t := range tables {
		if name := found[t]; name != "" {
			return name
		}
	}
	return ""
}

// isMajorVersion reports whether a module path element is a major version
// suffix such as "v2".
func isMajorVersion(s string) bool {
	if len(s) < 2 || s[0] != 'v' {
		return false
	}
	for _, c := range s[1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// cleanName keeps a name short and printable.
func cleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	if r := []rune(name); len(r) > 64 {
		name = string(r[:64])
	}
	return name
}
