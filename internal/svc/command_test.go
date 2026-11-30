package svc

import (
	"reflect"
	"testing"
)

func argv(c Command) []string { return append([]string{c.Name}, c.Args...) }

var (
	dockerTarget = Target{Kind: KindContainer, Port: 5432, ContainerID: "4f2a9c1e7b3d", Container: "shop-db-1", Engine: "docker"}
	podmanTarget = Target{Kind: KindContainer, Port: 8080, ContainerID: "aabbccddeeff", Engine: "podman"}
	systemTarget = Target{Kind: KindUnit, Port: 80, PID: 101, Unit: "nginx.service"}
	userTarget   = Target{Kind: KindUnit, Port: 3000, PID: 202, Unit: "web-dev.service", UserUnit: true}
	otherTarget  = Target{Kind: KindUnit, Port: 4000, PID: 303, Unit: "api.service", UserUnit: true, OtherUser: true}
	plainTarget  = Target{Kind: KindProcess, Port: 5000, PID: 404, Process: "python3"}
	hiddenTarget = Target{Kind: KindProcess, Port: 6379}
)

func TestLogsCommandBuildsTheExactArgv(t *testing.T) {
	cases := []struct {
		target Target
		opt    LogsOptions
		want   []string
	}{
		{dockerTarget, LogsOptions{Tail: 200}, []string{"docker", "logs", "--tail", "200", "--timestamps", "4f2a9c1e7b3d"}},
		{dockerTarget, LogsOptions{}, []string{"docker", "logs", "--tail", "200", "--timestamps", "4f2a9c1e7b3d"}},
		{dockerTarget, LogsOptions{Tail: 999999}, []string{"docker", "logs", "--tail", "5000", "--timestamps", "4f2a9c1e7b3d"}},
		{dockerTarget, LogsOptions{Follow: true, Since: 1764272870}, []string{"docker", "logs", "--follow", "--timestamps", "--since", "1764272870", "4f2a9c1e7b3d"}},
		{dockerTarget, LogsOptions{Follow: true, Tail: 50}, []string{"docker", "logs", "--follow", "--timestamps", "--tail", "50", "4f2a9c1e7b3d"}},
		{podmanTarget, LogsOptions{Tail: 10}, []string{"podman", "logs", "--tail", "10", "--timestamps", "aabbccddeeff"}},
		{systemTarget, LogsOptions{Tail: 200}, []string{"journalctl", "-u", "nginx.service", "-n", "200", "--no-pager", "-o", "short-iso"}},
		{userTarget, LogsOptions{Tail: 30}, []string{"journalctl", "--user", "-u", "web-dev.service", "-n", "30", "--no-pager", "-o", "short-iso"}},
		{systemTarget, LogsOptions{Follow: true, Since: 1764272870}, []string{"journalctl", "-u", "nginx.service", "--follow", "--no-pager", "-o", "short-iso", "--since", "@1764272870", "-n", "all"}},
		{userTarget, LogsOptions{Follow: true}, []string{"journalctl", "--user", "-u", "web-dev.service", "--follow", "--no-pager", "-o", "short-iso", "-n", "200"}},
	}
	for _, c := range cases {
		got, err := LogsCommand(c.target, c.opt)
		if err != nil {
			t.Fatalf("%+v %+v: %v", c.target, c.opt, err)
		}
		if !reflect.DeepEqual(argv(got), c.want) {
			t.Errorf("%+v %+v:\n got %q\nwant %q", c.target, c.opt, argv(got), c.want)
		}
	}
}

func TestLogsCommandRefusesWhatHasNoLogsOrUnsafeValues(t *testing.T) {
	cases := []struct {
		target Target
		opt    LogsOptions
		reason string
	}{
		{plainTarget, LogsOptions{}, ReasonPlainProcess},
		{hiddenTarget, LogsOptions{}, ReasonUnknownOwner},
		{otherTarget, LogsOptions{}, ReasonOtherUser},
		{Target{Kind: KindContainer, Port: 1, ContainerID: "4f2a9c1e7b3d", Engine: "containerd"}, LogsOptions{}, ReasonEngine},
		{Target{Kind: KindContainer, Port: 1, Container: "named-only"}, LogsOptions{}, ReasonFailed},
		{Target{Kind: KindContainer, Port: 1, ContainerID: "--privileged"}, LogsOptions{}, ReasonFailed},
		{Target{Kind: KindUnit, Port: 1, PID: 2, Unit: "-x.service"}, LogsOptions{}, ReasonInvalid},
		{Target{Kind: KindUnit, Port: 1, PID: 2, Unit: "a;b.service"}, LogsOptions{}, ReasonInvalid},
		{dockerTarget, LogsOptions{Follow: true, Since: -1}, ReasonInvalid},
		{dockerTarget, LogsOptions{Follow: true, Since: 1 << 41}, ReasonInvalid},
	}
	for _, c := range cases {
		got, err := LogsCommand(c.target, c.opt)
		if reasonOf(err) != c.reason {
			t.Errorf("%+v %+v: got %q, err %v, want reason %s", c.target, c.opt, argv(got), err, c.reason)
		}
	}
}

func TestRestartCommandRunsContainersAndUserUnitsOnly(t *testing.T) {
	cases := []struct {
		target Target
		want   []string
	}{
		{dockerTarget, []string{"docker", "restart", "4f2a9c1e7b3d"}},
		{podmanTarget, []string{"podman", "restart", "aabbccddeeff"}},
		{userTarget, []string{"systemctl", "--user", "restart", "web-dev.service"}},
	}
	for _, c := range cases {
		got, err := RestartCommand(c.target)
		if err != nil || !reflect.DeepEqual(argv(got), c.want) {
			t.Errorf("%+v: got %q, %v; want %q", c.target, argv(got), err, c.want)
		}
	}
	refused := map[string]Target{
		ReasonSystemUnit:   systemTarget,
		ReasonOtherUser:    otherTarget,
		ReasonPlainProcess: plainTarget,
		ReasonUnknownOwner: hiddenTarget,
	}
	for reason, target := range refused {
		if got, err := RestartCommand(target); reasonOf(err) != reason {
			t.Errorf("%+v: got %q, %v; want reason %s", target, argv(got), err, reason)
		}
	}
	if got := SudoRestart("nginx.service"); got != "sudo systemctl restart nginx.service" {
		t.Errorf("SudoRestart = %q", got)
	}
}
