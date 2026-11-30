package svc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/rafaelb13/agentport/internal/portscan"
)

// fakeProc writes a procfs fixture: <pid>/cgroup for each pid.
func fakeProc(t *testing.T, cgroups map[int]string) string {
	t.Helper()
	root := t.TempDir()
	for pid, fixture := range cgroups {
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cgroup"), []byte(readFixture(t, fixture)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func fakeScan(listeners ...portscan.Listener) func(context.Context, portscan.Options) ([]portscan.Listener, error) {
	return func(_ context.Context, opt portscan.Options) ([]portscan.Listener, error) {
		if !opt.IncludePrivileged || !opt.IncludeSystem {
			return nil, errors.New("the resolver must ask for every port")
		}
		return listeners, nil
	}
}

func reasonOf(err error) string {
	var known *Error
	if errors.As(err, &known) {
		return known.Reason
	}
	return ""
}

func TestResolveTellsContainersUnitsAndPlainProcessesApart(t *testing.T) {
	resolver := &Resolver{
		UID: 1000,
		Scan: fakeScan(
			portscan.Listener{Port: 5432, PID: 900, Process: "docker-proxy", ContainerID: "4f2a9c1e7b3d", Container: "shop-db-1", Image: "postgres:16", Engine: "docker"},
			portscan.Listener{Port: 8080, PID: 0, Container: "api", ContainerID: "aabbccddeeff", Engine: "podman"},
			portscan.Listener{Port: 80, PID: 101, Process: "nginx"},
			portscan.Listener{Port: 3000, PID: 202, Process: "node"},
			portscan.Listener{Port: 4000, PID: 303, Process: "node"},
			portscan.Listener{Port: 5000, PID: 404, Process: "python3"},
			portscan.Listener{Port: 6379, PID: 0},
			portscan.Listener{Port: 9000, PID: 505, Process: "gone"},
		),
		ProcRoot: fakeProc(t, map[int]string{
			101: "v2-system.txt",
			202: "v2-user.txt",
			303: "v1-user.txt", // user@1001: another user's manager
			404: "v2-session.txt",
		}),
	}
	cases := []struct {
		port int
		want Target
	}{
		{5432, Target{Kind: KindContainer, Port: 5432, PID: 900, Process: "docker-proxy", ContainerID: "4f2a9c1e7b3d", Container: "shop-db-1", Image: "postgres:16", Engine: "docker"}},
		{8080, Target{Kind: KindContainer, Port: 8080, ContainerID: "aabbccddeeff", Container: "api", Engine: "podman"}},
		{80, Target{Kind: KindUnit, Port: 80, PID: 101, Process: "nginx", Unit: "nginx.service"}},
		{3000, Target{Kind: KindUnit, Port: 3000, PID: 202, Process: "node", Unit: "web-dev.service", UserUnit: true}},
		{4000, Target{Kind: KindUnit, Port: 4000, PID: 303, Process: "node", Unit: "api.service", UserUnit: true, OtherUser: true}},
		{5000, Target{Kind: KindProcess, Port: 5000, PID: 404, Process: "python3"}},
		{6379, Target{Kind: KindProcess, Port: 6379}},
		// The process exited between the scan and the read of its cgroup.
		{9000, Target{Kind: KindProcess, Port: 9000, PID: 505, Process: "gone"}},
	}
	for _, c := range cases {
		got, err := resolver.Resolve(context.Background(), c.port)
		if err != nil {
			t.Fatalf("port %d: %v", c.port, err)
		}
		if got != c.want {
			t.Errorf("port %d:\n got %+v\nwant %+v", c.port, got, c.want)
		}
	}
}

func TestResolveRefusesBadPortsAndPortsNobodyListensOn(t *testing.T) {
	resolver := &Resolver{Scan: fakeScan(portscan.Listener{Port: 3000, PID: 1})}
	for _, port := range []int{0, -1, 65536} {
		if _, err := resolver.Resolve(context.Background(), port); reasonOf(err) != ReasonInvalid {
			t.Errorf("port %d: err = %v, want invalid", port, err)
		}
	}
	if _, err := resolver.Resolve(context.Background(), 3001); reasonOf(err) != ReasonNotListening {
		t.Errorf("free port: err = %v, want not_listening", err)
	}
	failing := &Resolver{Scan: func(context.Context, portscan.Options) ([]portscan.Listener, error) {
		return nil, portscan.ErrUnsupported
	}}
	if _, err := failing.Resolve(context.Background(), 3000); reasonOf(err) != ReasonFailed {
		t.Errorf("unsupported scan: err = %v, want failed", err)
	}
}

func TestResolveContainerPicksDockerThenPodman(t *testing.T) {
	installed := map[string]bool{}
	resolver := &Resolver{LookPath: func(name string) (string, error) {
		if installed[name] {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}}
	if _, err := resolver.ResolveContainer("4f2a9c1e7b3d"); reasonOf(err) != ReasonToolMissing {
		t.Errorf("no engine: err = %v", err)
	}
	installed["podman"] = true
	if got, err := resolver.ResolveContainer("4f2a9c1e7b3d"); err != nil || got.Engine != "podman" || got.Kind != KindContainer {
		t.Errorf("podman only: %+v %v", got, err)
	}
	installed["docker"] = true
	if got, err := resolver.ResolveContainer("4f2a9c1e7b3d"); err != nil || got.Engine != "docker" {
		t.Errorf("both: %+v %v", got, err)
	}
	for _, id := range []string{"", "xyz", "4F2A9C1E7B3D", "4f2a9c1e7b3d;id"} {
		if _, err := resolver.ResolveContainer(id); reasonOf(err) != ReasonInvalid {
			t.Errorf("id %q: err = %v, want invalid", id, err)
		}
	}
}

func TestExpectRefusesAPortWhoseOwnerChanged(t *testing.T) {
	container := Target{Kind: KindContainer, Port: 5432, ContainerID: "4f2a9c1e7b3d"}
	unit := Target{Kind: KindUnit, Port: 3000, PID: 202, Unit: "web-dev.service", UserUnit: true}
	ok := []struct {
		expect Expect
		target Target
	}{
		{Expect{}, container},
		{Expect{ContainerID: "4f2a9c1e7b3d"}, container},
		{Expect{ContainerID: "4f2a9c1e7b3d5a6f8e9d0c1b2a3f4e5d6c7b8a9f0e1d2c3b4a5f6e7d8c9b0a1f"}, container},
		{Expect{PID: 202}, unit},
	}
	for _, c := range ok {
		if err := c.expect.Check(c.target); err != nil {
			t.Errorf("%+v on %+v: %v", c.expect, c.target, err)
		}
	}
	changed := []struct {
		expect Expect
		target Target
	}{
		{Expect{ContainerID: "aabbccddeeff"}, container},
		{Expect{ContainerID: "4f2a9c1e7b3d"}, unit},
		{Expect{PID: 203}, unit},
		{Expect{PID: 202}, container},
	}
	for _, c := range changed {
		if err := c.expect.Check(c.target); reasonOf(err) != ReasonOwnerChanged {
			t.Errorf("%+v on %+v: err = %v, want owner_changed", c.expect, c.target, err)
		}
	}
	if err := (Expect{ContainerID: "zz"}).Check(container); reasonOf(err) != ReasonInvalid {
		t.Errorf("bad id: %v", err)
	}
	if err := (Expect{PID: -4}).Check(unit); reasonOf(err) != ReasonInvalid {
		t.Errorf("bad pid: %v", err)
	}
}
