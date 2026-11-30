package main

import (
	"strings"
	"testing"

	"github.com/rafaelb13/agentport/internal/daemon"
)

func TestWriteHostsPrintsLoopbackLinesForEveryName(t *testing.T) {
	var out strings.Builder
	if err := writeHosts(&out, daemon.ProxyInfo{Hostnames: []string{"site.vortx.localhost", "api.vortx.localhost"}}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, line := range []string{"127.0.0.1\tsite.vortx.localhost\n", "::1\tsite.vortx.localhost\n", "127.0.0.1\tapi.vortx.localhost\n", "::1\tapi.vortx.localhost\n"} {
		if !strings.Contains(text, line) {
			t.Errorf("missing %q in:\n%s", line, text)
		}
	}
	if !strings.HasPrefix(text, "# ") {
		t.Errorf("no comment header:\n%s", text)
	}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "127.0.0.1\t") && !strings.HasPrefix(line, "::1\t") {
			t.Errorf("line %q maps a name to something other than loopback", line)
		}
	}
}

func TestWriteHostsSaysWhenThereIsNothing(t *testing.T) {
	var out strings.Builder
	if err := writeHosts(&out, daemon.ProxyInfo{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "127.0.0.1") || strings.TrimSpace(out.String()) == "" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestPortSuffixLeavesOutPort80(t *testing.T) {
	if portSuffix(80) != "" || portSuffix(47080) != ":47080" {
		t.Fatalf("portSuffix: %q %q", portSuffix(80), portSuffix(47080))
	}
}
