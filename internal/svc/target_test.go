package svc

import (
	"os"
	"path/filepath"
	"testing"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "cgroup", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The unit comes from the unified line (v2), the name=systemd line (v1) or
// both (hybrid); user units are told apart by their user@UID.service parent.
func TestParseCgroupUnitReadsV1V2AndUserUnits(t *testing.T) {
	cases := []struct {
		fixture string
		unit    string
		user    bool
		uid     int
	}{
		{"v2-system.txt", "nginx.service", false, 0},
		{"v2-user.txt", "web-dev.service", true, 1000},
		{"v2-template.txt", "postgresql@16-main.service", false, 0},
		{"v2-delegated.txt", "app.service", false, 0},
		{"v1-system.txt", "redis-server.service", false, 0},
		{"v1-user.txt", "api.service", true, 1001},
		{"hybrid.txt", "caddy.service", false, 0},
	}
	for _, c := range cases {
		got, ok := parseCgroupUnit(readFixture(t, c.fixture))
		if !ok || got.unit != c.unit || got.user != c.user || got.uid != c.uid {
			t.Errorf("%s: got %+v ok=%v, want unit %q user=%v uid=%d", c.fixture, got, ok, c.unit, c.user, c.uid)
		}
	}
}

// A login session, a terminal's scope, a container scope, a cgroup namespace
// and a name that could pass for a flag are not service units.
func TestParseCgroupUnitIgnoresScopesContainersAndBadNames(t *testing.T) {
	for _, fixture := range []string{"v2-session.txt", "v2-terminal-scope.txt", "v2-user-manager.txt", "v2-docker.txt", "v2-namespaced.txt", "v1-session.txt", "v2-bad-name.txt"} {
		if got, ok := parseCgroupUnit(readFixture(t, fixture)); ok {
			t.Errorf("%s: got unit %+v, want none", fixture, got)
		}
	}
	if _, ok := parseCgroupUnit(""); ok {
		t.Error("empty cgroup content gave a unit")
	}
}

func TestValidContainerIDIsLowercaseHexOf12To64(t *testing.T) {
	good := []string{"4f2a9c1e7b3d", "4f2a9c1e7b3d5a6f8e9d0c1b2a3f4e5d6c7b8a9f0e1d2c3b4a5f6e7d8c9b0a1f"}
	bad := []string{"", "4f2a9c1e7b3", "4F2A9C1E7B3D", "4f2a9c1e7b3g", "4f2a9c1e7b3d ", "--help12345678", "4f2a9c1e7b3d;rm", "../4f2a9c1e7b",
		"4f2a9c1e7b3d5a6f8e9d0c1b2a3f4e5d6c7b8a9f0e1d2c3b4a5f6e7d8c9b0a1f0"}
	for _, id := range good {
		if !ValidContainerID(id) {
			t.Errorf("%q should be a valid container id", id)
		}
	}
	for _, id := range bad {
		if ValidContainerID(id) {
			t.Errorf("%q should not be a valid container id", id)
		}
	}
}

func TestValidUnitRefusesFlagsAndShellCharacters(t *testing.T) {
	for _, unit := range []string{"nginx.service", "postgresql@16-main.service", `app-gnome\x2dterminal.service`, "a:b_c.service"} {
		if !ValidUnit(unit) {
			t.Errorf("%q should be a valid unit", unit)
		}
	}
	for _, unit := range []string{"", "-u.service", "--user.service", "nginx", "nginx.scope", "a b.service", "a;b.service", "a$(x).service", "a/b.service"} {
		if ValidUnit(unit) {
			t.Errorf("%q should not be a valid unit", unit)
		}
	}
}

func TestPortPIDSinceAndTailBounds(t *testing.T) {
	for port, want := range map[int]bool{0: false, 1: true, 65535: true, 65536: false, -1: false} {
		if ValidPort(port) != want {
			t.Errorf("ValidPort(%d) = %v", port, !want)
		}
	}
	for pid, want := range map[int]bool{0: false, 1: true, 1 << 22: true, 1<<22 + 1: false} {
		if ValidPID(pid) != want {
			t.Errorf("ValidPID(%d) = %v", pid, !want)
		}
	}
	for since, want := range map[int64]bool{0: false, 1764272870: true, 1<<40 + 1: false} {
		if ValidSince(since) != want {
			t.Errorf("ValidSince(%d) = %v", since, !want)
		}
	}
	for tail, want := range map[int]int{-5: DefaultTail, 0: DefaultTail, 1: 1, 200: 200, MaxTail: MaxTail, MaxTail + 1: MaxTail, 1 << 30: MaxTail} {
		if got := ClampTail(tail); got != want {
			t.Errorf("ClampTail(%d) = %d, want %d", tail, got, want)
		}
	}
}
