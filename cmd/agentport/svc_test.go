package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/rafaelb13/agentport/internal/svc"
)

func TestParseSvcChecksEveryValueBeforeAnyCommand(t *testing.T) {
	good := map[string]svcRequest{
		"logs --port 5432":                             {action: "logs", port: 5432, tail: 200},
		"logs --port 5432 --tail 99999":                {action: "logs", port: 5432, tail: svc.MaxTail},
		"logs --container 4f2a9c1e7b3d --follow":       {action: "logs", container: "4f2a9c1e7b3d", tail: 200, follow: true},
		"logs --port 80 --pid 101 --json":              {action: "logs", port: 80, pid: 101, tail: 200, json: true},
		"logs --port 80 --follow --since 1764272870":   {action: "logs", port: 80, tail: 200, follow: true, since: 1764272870},
		"restart --port 5432 --container 4f2a9c1e7b3d": {action: "restart", port: 5432, container: "4f2a9c1e7b3d", tail: 200},
		"restart --port 3000 --pid 202 --json":         {action: "restart", port: 3000, pid: 202, tail: 200, json: true},
		"resolve --port 22":                            {action: "resolve", port: 22, tail: 200},
	}
	for line, want := range good {
		got, err := parseSvc(strings.Fields(line))
		if err != nil || got != want {
			t.Errorf("%q: got %+v, %v; want %+v", line, got, err, want)
		}
	}
	bad := []string{
		"",
		"stop --port 1",
		"logs",
		"logs --port 0",
		"logs --port 70000",
		"logs --port abc",
		"logs --container 4F2A9C1E7B3D",
		"logs --container 4f2a;id",
		"logs --container --privileged",
		"logs --port 1 --tail 0",
		"logs --port 1 --since 1764272870",
		"logs --port 1 --follow --since -1",
		"logs --pid 5",
		"logs --port 1 extra",
		"restart --port 1",
		"restart --container 4f2a9c1e7b3d",
		"restart --port 1 --container 4f2a9c1e7b3d --pid 3",
		"restart --port 1 --pid 3 --follow",
		"resolve",
	}
	for _, line := range bad {
		_, err := parseSvc(strings.Fields(line))
		var usage usageError
		if !errors.As(err, &usage) {
			t.Errorf("%q: err = %v, want a usage error", line, err)
		}
	}
}

func TestSvcAnswersJSONEvenForAWrongCommandLine(t *testing.T) {
	result := runCLI(t, "svc", "logs", "--port", "0", "--json")
	if result.exitCode != 2 {
		t.Fatalf("exit %d, stderr %q", result.exitCode, result.stderr)
	}
	var answer svc.Result
	if err := json.Unmarshal([]byte(result.stdout), &answer); err != nil || answer.V != svc.Version || answer.OK || answer.Reason != svc.ReasonInvalid {
		t.Fatalf("stdout %q: %+v %v", result.stdout, answer, err)
	}
	// Without --json a wrong command line is a usage error on stderr, which an
	// older Companion would also read.
	plain := runCLI(t, "svc", "restart", "--port", "80")
	if plain.exitCode != 2 || plain.stdout != "" || !strings.Contains(plain.stderr, "--container ID or --pid N") {
		t.Fatalf("plain = %+v", plain)
	}
}

// resolve names the process that holds a port: here, this test.
func TestSvcResolvesAPortHeldByThisProcess(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	result := runCLI(t, "svc", "resolve", "--port", strconv.Itoa(port), "--json")
	var answer svc.Result
	if err := json.Unmarshal([]byte(result.stdout), &answer); err != nil {
		t.Fatalf("stdout %q stderr %q: %v", result.stdout, result.stderr, err)
	}
	if !answer.OK && answer.Reason == svc.ReasonFailed {
		t.Skipf("this platform cannot list listening ports: %s", answer.Message)
	}
	if !answer.OK || answer.Target == nil || answer.Target.Port != port || answer.Target.PID != os.Getpid() || answer.Target.Kind == svc.KindContainer {
		t.Fatalf("answer = %+v (target %+v)", answer, answer.Target)
	}
	free := runCLI(t, "svc", "logs", "--port", strconv.Itoa(port), "--pid", strconv.Itoa(os.Getpid()+1), "--json")
	if err := json.Unmarshal([]byte(free.stdout), &answer); err != nil || answer.Reason != svc.ReasonOwnerChanged || free.exitCode != 3 {
		t.Fatalf("another pid: exit %d, %+v %v", free.exitCode, answer, err)
	}
}
