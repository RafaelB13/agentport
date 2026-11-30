package namedurl

import "testing"

func TestParseHost(t *testing.T) {
	cases := []struct {
		in   string
		want Target
	}{
		{"localhost", Target{}},
		{"localhost:47080", Target{}},
		{"vortx.localhost", Target{Profile: "vortx"}},
		{"site.vortx.localhost", Target{Name: "site", Profile: "vortx"}},
		{"site.vortx.localhost:80", Target{Name: "site", Profile: "vortx"}},
		{"site.vortx.localhost:47080", Target{Name: "site", Profile: "vortx"}},
		{"SITE.Vortx.LOCALHOST", Target{Name: "site", Profile: "vortx"}},
		{"site.vortx.localhost.", Target{Name: "site", Profile: "vortx"}},
		{"site.vortx.localhost.:47080", Target{Name: "site", Profile: "vortx"}},
		{"3025.vortx.localhost", Target{Name: "3025", Profile: "vortx", RemotePort: 3025}},
		{"a.b.c.localhost", Target{Deep: true}},
	}
	for _, c := range cases {
		got, err := ParseHost(c.in)
		if err != nil {
			t.Errorf("ParseHost(%q) error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseHost(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestParseHostRejectsHostsOutsideLocalhost(t *testing.T) {
	bad := []string{
		"",
		"example.com",
		"evil.com:80",
		"localhost.evil.com",
		"sitelocalhost",
		"site.vortx.localhost.evil.com",
		"127.0.0.1",
		"127.0.0.1:47080",
		"[::1]",
		"[::1]:47080",
		"::1",
		"site.vortx.localhost:",
		"site.vortx.localhost:0",
		"site.vortx.localhost:65536",
		"site.vortx.localhost:http",
		"site..localhost",
		".localhost",
		"site_x.vortx.localhost",
		"-site.vortx.localhost",
		"site-.vortx.localhost",
		"sité.vortx.localhost",
		"site.vortx.localhost..",
		"site vortx.localhost",
		"site.vortx.localhost:80:80",
	}
	for _, in := range bad {
		if got, err := ParseHost(in); err == nil {
			t.Errorf("ParseHost(%q) = %+v, want an error", in, got)
		}
	}
}

func TestParseHostPortRoute(t *testing.T) {
	for _, in := range []string{"0.vortx.localhost", "65536.vortx.localhost", "00080.vortx.localhost"} {
		got, err := ParseHost(in)
		if err != nil {
			t.Fatalf("ParseHost(%q): %v", in, err)
		}
		if got.RemotePort != 0 {
			t.Errorf("ParseHost(%q) gave port %d, want none (not a valid port route)", in, got.RemotePort)
		}
	}
}
