package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rafaelb13/agentport/internal/svc"
)

func serviceSession(t *testing.T, logs func(ctx context.Context, port, tail int) svc.Result) *mcp.ClientSession {
	t.Helper()
	bridge := newFakeBridge(t)
	client, err := NewBridgeClient(bridge.port(t), fakeToken, "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	server := New(fakeProvider{}, &PortTools{Bridge: client, Logs: logs})
	mc := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1.0"}, nil)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(context.Background(), serverTransport, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mc.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close(); client.Close() })
	return session
}

func TestServiceLogsReadsCappedLinesAndNeverRestarts(t *testing.T) {
	var asked []int
	session := serviceSession(t, func(_ context.Context, port, tail int) svc.Result {
		asked = append(asked, port, tail)
		return svc.Result{V: svc.Version, OK: true, Target: &svc.Target{Kind: svc.KindContainer, Port: port, Container: "shop-db-1"},
			Lines: []string{"2026-11-27T19:47:50Z ready", "2026-11-27T19:47:51Z listening"}}
	})
	list, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range list.Tools {
		if strings.Contains(strings.ToLower(tool.Name), "restart") {
			t.Errorf("an MCP tool can restart services: %s", tool.Name)
		}
		if tool.Name == "service_logs" {
			found = true
			for _, must := range []string{"only reads", "500", "plain process"} {
				if !strings.Contains(tool.Description, must) {
					t.Errorf("service_logs description misses %q", must)
				}
			}
		}
	}
	if !found {
		t.Fatal("service_logs is not registered")
	}
	text, isErr := callText(t, session, "service_logs", map[string]any{"port": 5432})
	if isErr {
		t.Fatalf("service_logs failed: %s", text)
	}
	var out struct {
		Lines  []string   `json:"lines"`
		Target svc.Target `json:"target"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Lines) != 2 || out.Target.Container != "shop-db-1" {
		t.Fatalf("answer %s: %v", text, err)
	}
	callText(t, session, "service_logs", map[string]any{"port": 80, "tail": 100000})
	if want := []int{5432, defaultServiceTail, 80, maxServiceTail}; len(asked) != 4 || asked[1] != want[1] || asked[3] != want[3] {
		t.Errorf("asked %v, want %v", asked, want)
	}
	if text, isErr := callText(t, session, "service_logs", map[string]any{"port": 0}); !isErr || !strings.Contains(text, "port") {
		t.Errorf("port 0: %s", text)
	}
}

func TestServiceLogsSaysWhyAPortHasNoLogs(t *testing.T) {
	session := serviceSession(t, func(context.Context, int, int) svc.Result {
		return svc.Result{V: svc.Version, Reason: svc.ReasonPlainProcess, Message: "node (pid 42) is a plain process"}
	})
	text, isErr := callText(t, session, "service_logs", map[string]any{"port": 3000})
	if !isErr || !strings.HasPrefix(text, "plain_process: ") {
		t.Errorf("plain process: %q", text)
	}
}

func TestNewestWithinKeepsTheEndOfTheLog(t *testing.T) {
	lines := []string{strings.Repeat("a", 10), strings.Repeat("b", 10), strings.Repeat("c", 10)}
	got, cut := newestWithin(lines, 25)
	if !cut || len(got) != 2 || got[0][0] != 'b' {
		t.Errorf("got %q cut=%v", got, cut)
	}
	if got, cut := newestWithin(nil, 10); cut || got == nil {
		t.Errorf("empty: %v %v", got, cut)
	}
}
