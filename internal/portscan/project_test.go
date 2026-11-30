package portscan

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree writes files under a fresh temp dir; a name ending in "/" is a folder.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func finderFor(home string) (*projectFinder, *int) {
	stats := 0
	f := newProjectFinder()
	f.home = home
	f.stat = func(path string) (fs.FileInfo, error) {
		stats++
		return os.Stat(path)
	}
	return f, &stats
}

func TestProjectFinder(t *testing.T) {
	big := `{"name": "@acme/giant", "description": "` + strings.Repeat("x", 70<<10) + `"}`
	root := tree(t, map[string]string{
		"home/dev/.git/":                       "",
		"home/dev/notes/":                      "",
		"home/dev/apps/site/package.json":      `{"name": "@acme/site", "author": {"name": "someone"}, "private": true}`,
		"home/dev/apps/site/.next/server/app/": "",
		"home/dev/apps/api/pyproject.toml":     "[build-system]\nrequires = [\"hatchling\"]\nname = \"not-this\"\n\n[project]\nname = \"api\"\nversion = \"0.1.0\"\n",
		"home/dev/apps/api/app/routes/":        "",
		"home/dev/apps/legacy/pyproject.toml":  "[tool.poetry]\nname = 'legacy-api'\n",
		"home/dev/apps/engine/Cargo.toml":      "[workspace]\nmembers = [\"core\"]\n\n[package]\nname = \"engine\"\n",
		"home/dev/apps/ws/Cargo.toml":          "[workspace]\nmembers = [\"a\"]\n",
		"home/dev/apps/tool/go.mod":            "module github.com/acme/tool/v2\n\ngo 1.23\n",
		"home/dev/apps/shop/composer.json":     `{"name": "acme/shop"}`,
		"home/dev/apps/blog/Gemfile":           "source 'https://rubygems.org'\n",
		"home/dev/apps/plain/.git/":            "",
		"home/dev/apps/huge/package.json":      big,
		"home/dev/apps/bad/package.json":       `{"name": `,
		"home/dev/apps/deep/package.json":      `{"name": "deep"}`,
		"home/dev/apps/deep/a/b/c/d/":          "",
		"home/dev/apps/both/package.json":      `{"name": "front"}`,
		"home/dev/apps/both/go.mod":            "module back\n",
		"home/dev/apps/deno/deno.json":         `{"name": "@scope/edge"}`,
		"srv/www/.git/":                        "",
		"home/other/.git/":                     "",
		"home/other/scratch/":                  "",
	})
	home := filepath.Join(root, "home", "dev")
	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	tests := []struct {
		cwd, wantName, wantDir string
	}{
		{"home/dev/apps/site", "site", "home/dev/apps/site"},
		{"home/dev/apps/site/.next/server/app", "site", "home/dev/apps/site"},
		{"home/dev/apps/api/app/routes", "api", "home/dev/apps/api"},
		{"home/dev/apps/legacy", "legacy-api", "home/dev/apps/legacy"},
		{"home/dev/apps/engine", "engine", "home/dev/apps/engine"},
		{"home/dev/apps/ws", "ws", "home/dev/apps/ws"},
		{"home/dev/apps/tool", "tool", "home/dev/apps/tool"},
		{"home/dev/apps/shop", "shop", "home/dev/apps/shop"},
		{"home/dev/apps/blog", "blog", "home/dev/apps/blog"},
		{"home/dev/apps/plain", "plain", "home/dev/apps/plain"},
		{"home/dev/apps/huge", "giant", "home/dev/apps/huge"},
		{"home/dev/apps/bad", "bad", "home/dev/apps/bad"},
		{"home/dev/apps/both", "front", "home/dev/apps/both"},
		{"home/dev/apps/deno", "edge", "home/dev/apps/deno"},
		{"srv/www", "www", "srv/www"},
		// Five levels below the project: too deep.
		{"home/dev/apps/deep/a/b/c/d", "", ""},
		// The home's own dotfiles repository does not count.
		{"home/dev/notes", "", ""},
		{"home/dev", "", ""},
		// Nor another user's.
		{"home/other/scratch", "", ""},
	}
	for _, tt := range tests {
		f, _ := finderFor(home)
		f.homeParents = []string{filepath.Join(root, "home")}
		got := f.find(at(tt.cwd))
		wantDir := ""
		if tt.wantDir != "" {
			wantDir = at(tt.wantDir)
		}
		if got.name != tt.wantName || got.dir != wantDir {
			t.Errorf("find(%s) = %+v, want name %q dir %q", tt.cwd, got, tt.wantName, wantDir)
		}
	}
}

func TestProjectFinderIgnoresRelativeAndEmptyPaths(t *testing.T) {
	f, stats := finderFor("/nonexistent-home")
	if p := f.find(""); p.name != "" {
		t.Errorf("empty cwd = %+v", p)
	}
	if p := f.find("relative/dir"); p.name != "" {
		t.Errorf("relative cwd = %+v", p)
	}
	if p := f.find("/"); p.name != "" {
		t.Errorf("root = %+v", p)
	}
	if *stats != 0 {
		t.Errorf("%d stats for paths that cannot hold a project", *stats)
	}
}

func TestProjectFinderCachesPerScanAndStaysCheap(t *testing.T) {
	root := tree(t, map[string]string{"w/x/y/z/": ""})
	f, stats := finderFor("/nonexistent-home")
	cwd := filepath.Join(root, "w", "x", "y", "z")
	f.find(cwd)
	first := *stats
	if max := projectLevels * len(projectMarkers); first > max {
		t.Errorf("%d stats, more than %d", first, max)
	}
	f.find(cwd)
	if *stats != first {
		t.Errorf("the second lookup of the same folder made %d more stats", *stats-first)
	}
}

func TestPackageName(t *testing.T) {
	tests := []struct {
		marker, data, want string
	}{
		{"package.json", `{"name":"web"}`, "web"},
		{"package.json", `{"name":"@shop/admin"}`, "admin"},
		{"package.json", `{"private":true}`, ""},
		{"package.json", `{"name": "trunc`, ""},
		{"package.json", `{"name": "cut", "x": "` + strings.Repeat("y", 10), "cut"},
		{"composer.json", `{"name":"laravel/laravel"}`, "laravel"},
		{"pyproject.toml", "[project]\nname = \"svc\"\n", "svc"},
		{"pyproject.toml", "[tool.poetry]\nname = \"poet\"\n[project]\nname = \"pep621\"\n", "pep621"},
		{"pyproject.toml", "[tool.black]\nline-length = 100\n", ""},
		{"Cargo.toml", "[package]\nname = \"crab\"\nversion = \"0.1.0\"\n", "crab"},
		{"Cargo.toml", "[dependencies]\nname = \"nope\"\n", ""},
		{"go.mod", "module example.com/svc\n", "svc"},
		{"go.mod", "module example.com/svc/v3\n", "svc"},
		{"go.mod", "module v2\n", "v2"},
		{"go.mod", "// just a comment\n", ""},
		{"Gemfile", "source 'x'", ""},
	}
	for _, tt := range tests {
		if got := packageName(tt.marker, []byte(tt.data)); got != tt.want {
			t.Errorf("packageName(%s, %q) = %q, want %q", tt.marker, tt.data, got, tt.want)
		}
	}
}

func TestCleanName(t *testing.T) {
	if got := cleanName(" a\x1b[31mb\n "); got != "a[31mb" {
		t.Errorf("cleanName = %q", got)
	}
	if got := cleanName(strings.Repeat("é", 80)); len([]rune(got)) != 64 {
		t.Errorf("cleanName kept %d runes", len([]rune(got)))
	}
}
