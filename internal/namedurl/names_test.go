package namedurl

import (
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	cases := []struct{ in, want string }{
		{"site", "site"},
		{"Vortx Site", "vortx-site"},
		{"  web   app  ", "web-app"},
		{"Café São João", "cafe-sao-joao"},
		{"Ñandú über straße", "nandu-uber-strasse"},
		{"Ærø Œuvre", "aero-oeuvre"},
		{"🚀 rocket 🚀", "rocket"},
		{"api_v2.dev", "api-v2-dev"},
		{"--leading and trailing--", "leading-and-trailing"},
		{"a---b", "a-b"},
		{"UPPER", "upper"},
		{"我的网站", ""},
		{"🙂🙂", ""},
		{"", ""},
		{"-", ""},
		{"python3.11", "python3-11"},
	}
	for _, c := range cases {
		if got := Slug(c.in); got != c.want {
			t.Errorf("Slug(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSlugTruncatesToDNSLabel(t *testing.T) {
	long := strings.Repeat("abcdefghij", 10)
	got := Slug(long)
	if len(got) != MaxLabel {
		t.Fatalf("len(Slug(long)) = %d, want %d", len(got), MaxLabel)
	}
	// A cut that lands on a separator must not leave a trailing hyphen.
	withSep := strings.Repeat("a", 62) + " b"
	if got := Slug(withSep); got != strings.Repeat("a", 62) {
		t.Fatalf("Slug cut on a separator = %q", got)
	}
	// Multibyte input is measured after folding, in bytes of the label.
	accents := strings.Repeat("é", 80)
	if got := Slug(accents); got != strings.Repeat("e", MaxLabel) {
		t.Fatalf("Slug(accents) = %q", got)
	}
}

func TestBaseSourcesInOrder(t *testing.T) {
	cases := []struct {
		name string
		c    Candidate
		want string
	}{
		{"custom wins", Candidate{Remote: 3000, Custom: "mine", Label: "Web", Display: "d", Process: "node"}, "mine"},
		{"label", Candidate{Remote: 3000, Label: "Vortx Site", Display: "d", Process: "node"}, "vortx-site"},
		{"display when label has no usable letters", Candidate{Remote: 3000, Label: "🚀", Display: "billing-api", Process: "node"}, "billing-api"},
		{"process", Candidate{Remote: 3000, Process: "node"}, "node"},
		{"port", Candidate{Remote: 3025}, "p3025"},
		{"digits-only label would clash with the port route", Candidate{Remote: 3000, Label: "8080"}, "p8080"},
	}
	for _, c := range cases {
		if got := Base(c.c); got != c.want {
			t.Errorf("%s: Base = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAssignResolvesCollisionsInOrder(t *testing.T) {
	names := Assign([]Candidate{
		{Remote: 3000, Label: "web"},
		{Remote: 3001, Label: "Web"},
		{Remote: 3002, Label: "WEB!"},
		{Remote: 4000, Label: "api"},
	})
	want := map[int]string{3000: "web", 3001: "web-2", 3002: "web-3", 4000: "api"}
	for port, name := range want {
		if names[port] != name {
			t.Errorf("port %d: %q, want %q (all: %v)", port, names[port], name, names)
		}
	}
}

func TestAssignIsStableAcrossReloads(t *testing.T) {
	first := Assign([]Candidate{{Remote: 3000, Label: "web"}, {Remote: 3001, Label: "web"}, {Remote: 3002, Label: "web"}})
	// The first forward closes: the others keep the names they had, from the
	// persisted Previous field, instead of shifting down.
	second := Assign([]Candidate{
		{Remote: 3001, Label: "web", Previous: first[3001]},
		{Remote: 3002, Label: "web", Previous: first[3002]},
	})
	if second[3001] != "web-2" || second[3002] != "web-3" {
		t.Fatalf("names shifted after a close: %v", second)
	}
	// A new forward with the same label takes the free base name.
	third := Assign([]Candidate{
		{Remote: 3001, Label: "web", Previous: "web-2"},
		{Remote: 3002, Label: "web", Previous: "web-3"},
		{Remote: 3003, Label: "web"},
	})
	if third[3003] != "web" {
		t.Fatalf("new forward did not get the free base: %v", third)
	}
	// The same input always gives the same output.
	again := Assign([]Candidate{
		{Remote: 3001, Label: "web", Previous: "web-2"},
		{Remote: 3002, Label: "web", Previous: "web-3"},
		{Remote: 3003, Label: "web"},
	})
	for port := range third {
		if third[port] != again[port] {
			t.Fatalf("Assign is not deterministic: %v vs %v", third, again)
		}
	}
}

func TestAssignDropsPreviousWhenTheBaseChanged(t *testing.T) {
	names := Assign([]Candidate{{Remote: 3000, Label: "shop", Previous: "web"}})
	if names[3000] != "shop" {
		t.Fatalf("renamed label kept the old name: %v", names)
	}
}

func TestAssignKeepsPreviousWhenTheSourceIsUnknown(t *testing.T) {
	// Restored forward without a label: the process is not known yet (the server
	// was not scanned), so it keeps its name instead of flapping to p<port>.
	names := Assign([]Candidate{{Remote: 5173, Previous: "vite"}})
	if names[5173] != "vite" {
		t.Fatalf("restored name lost: %v", names)
	}
	names = Assign([]Candidate{{Remote: 5173}})
	if names[5173] != "p5173" {
		t.Fatalf("no source: %v", names)
	}
}

func TestAssignCustomNamesWinOverAutomaticOnes(t *testing.T) {
	names := Assign([]Candidate{
		{Remote: 3000, Label: "web", Previous: "web"},
		{Remote: 3001, Custom: "web"},
	})
	if names[3001] != "web" || names[3000] != "web-2" {
		t.Fatalf("custom name did not win: %v", names)
	}
	// Two identical custom names (a hand-edited file) still get unique names.
	names = Assign([]Candidate{{Remote: 1, Custom: "x"}, {Remote: 2, Custom: "x"}})
	if names[1] != "x" || names[2] != "x-2" {
		t.Fatalf("duplicate custom names: %v", names)
	}
}

func TestAssignSuffixFitsTheLabelLimit(t *testing.T) {
	long := strings.Repeat("a", 70)
	names := Assign([]Candidate{{Remote: 1, Label: long}, {Remote: 2, Label: long}})
	if len(names[1]) != MaxLabel || len(names[2]) > MaxLabel || !strings.HasSuffix(names[2], "-2") {
		t.Fatalf("suffix broke the label limit: %q (%d) %q (%d)", names[1], len(names[1]), names[2], len(names[2]))
	}
	if names[1] == names[2] {
		t.Fatal("long labels collided")
	}
}

func TestAssignNeverReusesANameOfAnotherForward(t *testing.T) {
	// A label that looks like a suffixed name must not take a name in use.
	names := Assign([]Candidate{
		{Remote: 1, Label: "web"},
		{Remote: 2, Label: "web"},
		{Remote: 3, Label: "web-2"},
	})
	seen := map[string]int{}
	for port, name := range names {
		if other, dup := seen[name]; dup {
			t.Fatalf("ports %d and %d share %q: %v", other, port, name, names)
		}
		seen[name] = port
	}
}

func TestValidateName(t *testing.T) {
	valid := []string{"site", "my-app", "a", "v2", "x1-y2", strings.Repeat("a", 63)}
	for _, name := range valid {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v, want nil", name, err)
		}
	}
	invalid := []string{
		"", "-site", "site-", "My-App", "my app", "my_app", "my.app", "café", "🚀",
		"3000", "0", strings.Repeat("a", 64), "a/b", "a:b",
	}
	for _, name := range invalid {
		if err := ValidateName(name); err == nil {
			t.Errorf("ValidateName(%q) = nil, want an error", name)
		}
	}
}

func TestProfileLabel(t *testing.T) {
	cases := map[string]string{
		"vortx":          "vortx",
		"Work_Server":    "work-server",
		"__":             "profile",
		"prod-1":         "prod-1",
		"1234":           "p1234",
		"a_" + "b":       "a-b",
		"x" + "--" + "y": "x-y",
	}
	for in, want := range cases {
		if got := ProfileLabel(in); got != want {
			t.Errorf("ProfileLabel(%q) = %q, want %q", in, got, want)
		}
	}
	if got := ProfileLabel(strings.Repeat("p", 64)); len(got) > MaxLabel {
		t.Errorf("ProfileLabel too long: %d", len(got))
	}
}

func TestURL(t *testing.T) {
	cases := []struct {
		name, profile string
		port          int
		path, want    string
	}{
		{"site", "vortx", 80, "", "http://site.vortx.localhost"},
		{"site", "vortx", 47080, "", "http://site.vortx.localhost:47080"},
		{"site", "vortx", 47080, "/app?x=1", "http://site.vortx.localhost:47080/app?x=1"},
		{"site", "Work_Server", 80, "/", "http://site.work-server.localhost/"},
	}
	for _, c := range cases {
		if got := URL(c.name, c.profile, c.port, c.path); got != c.want {
			t.Errorf("URL(%q,%q,%d,%q) = %q, want %q", c.name, c.profile, c.port, c.path, got, c.want)
		}
	}
	if got := URL("site", "vortx", 0, ""); got != "" {
		t.Errorf("URL without a proxy port = %q, want empty", got)
	}
}
