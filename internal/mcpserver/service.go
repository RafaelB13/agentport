package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rafaelb13/agentport/internal/svc"
)

// service_logs reads at most maxServiceTail lines, and returns at most
// maxServiceBytes of them, the newest kept.
const (
	defaultServiceTail = 100
	maxServiceTail     = 500
	maxServiceBytes    = 64 << 10
)

type serviceLogsInput struct {
	Port int `json:"port" jsonschema:"the TCP port this server listens on"`
	Tail int `json:"tail,omitempty" jsonschema:"how many of the last lines to return; default 100, at most 500"`
}

// registerServiceTools adds service_logs, which only reads. Restarting a
// service is the user's decision, taken in the panel; no tool does it.
func registerServiceTools(s *mcp.Server, t *PortTools) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "service_logs",
		Description: "Reads the last lines of the logs of the service listening on a port of this server: docker logs (or podman) " +
			"for a container, journalctl for a systemd service. Use it to see why a server you started fails or what it printed. " +
			"It only reads: at most 500 lines, 100 by default, oldest first, with timestamps. A plain process (not a container or " +
			"a systemd service) has no logs this tool can read; look at its output in your own terminal instead.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in serviceLogsInput) (*mcp.CallToolResult, any, error) {
		return t.serviceLogs(ctx, in)
	})
}

func (t *PortTools) serviceLogs(ctx context.Context, in serviceLogsInput) (*mcp.CallToolResult, any, error) {
	if !svc.ValidPort(in.Port) {
		return toolError(errors.New("invalid request: port must be between 1 and 65535"))
	}
	tail := in.Tail
	switch {
	case tail <= 0:
		tail = defaultServiceTail
	case tail > maxServiceTail:
		tail = maxServiceTail
	}
	logs := t.Logs
	if logs == nil {
		logs = func(ctx context.Context, port, tail int) svc.Result {
			service := svc.Service{Resolver: &svc.Resolver{Scan: t.Scan, UID: os.Getuid()}}
			return service.Logs(ctx, port, svc.Expect{}, tail)
		}
	}
	result := logs(ctx, in.Port, tail)
	if !result.OK {
		return toolError(fmt.Errorf("%s: %s", result.Reason, result.Message))
	}
	lines, truncated := newestWithin(result.Lines, maxServiceBytes)
	out := map[string]any{"port": in.Port, "target": result.Target, "lines": lines}
	if truncated || result.Truncated {
		out["truncated"] = true
	}
	if result.Note != "" {
		out["note"] = result.Note
	}
	return jsonResult(out)
}

// newestWithin keeps the newest lines whose total size fits in limit bytes.
func newestWithin(lines []string, limit int) ([]string, bool) {
	size := 0
	for i := len(lines) - 1; i >= 0; i-- {
		size += len(lines[i]) + 1
		if size > limit {
			return lines[i+1:], true
		}
	}
	if lines == nil {
		lines = []string{}
	}
	return lines, false
}
