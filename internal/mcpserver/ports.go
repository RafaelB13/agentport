package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rafaelb13/agentport/internal/portscan"
	"github.com/rafaelb13/agentport/internal/portsproto"
	"github.com/rafaelb13/agentport/internal/svc"
)

// PortTools are the port tools of the MCP server. Bridge reaches the Companion;
// ExcludePorts are server ports that are never listed (the tunnel and sshd).
type PortTools struct {
	Bridge       *BridgeClient
	ExcludePorts []int
	// Scan lists the listening ports. Nil uses portscan.Scan; tests inject a fake.
	Scan func(context.Context, portscan.Options) ([]portscan.Listener, error)
	// Logs reads the last lines of the service on a port (service_logs). Nil
	// resolves the port with Scan and runs docker or journalctl; tests inject a fake.
	Logs func(ctx context.Context, port, tail int) svc.Result
}

// sshdPort is never offered to the agent.
const sshdPort = 22

// maxCmdline bounds the command line shown per port.
const maxCmdline = 160

type listInput struct {
	IncludeSystem bool `json:"include_system,omitempty" jsonschema:"also list system services such as resolvers and print daemons; default false"`
	OnlyUser      bool `json:"only_user,omitempty" jsonschema:"list only ports owned by a non-root user; default false"`
}

type portInput struct {
	RemotePort int    `json:"remote_port" jsonschema:"the TCP port the server listens on"`
	Label      string `json:"label,omitempty" jsonschema:"short name for the port, for example web or api"`
	Path       string `json:"path,omitempty" jsonschema:"path to open in the browser; must start with /"`
}

type forwardInput struct {
	Reason string      `json:"reason" jsonschema:"why these ports need to be reachable, in plain words; the user reads it before approving"`
	Group  string      `json:"group,omitempty" jsonschema:"optional name that groups related ports in the panel"`
	Ports  []portInput `json:"ports" jsonschema:"the ports to forward, at most 64 per call"`
}

type unforwardInput struct {
	Ports []int `json:"ports,omitempty" jsonschema:"ports this session should stop using"`
	All   bool  `json:"all,omitempty" jsonschema:"stop using every port this session uses"`
}

type noInput struct{}

// registerPortTools adds the four port tools to s, and service_logs.
func registerPortTools(s *mcp.Server, t *PortTools) {
	if t.Scan == nil {
		t.Scan = portscan.Scan
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: "ports_list",
		Description: "Lists the TCP ports this server is listening on, with a display_name for each (the compose service, the " +
			"container, or the project and framework, such as \"db (shop)\" or \"site · Next.js\"), the owning process, a short " +
			"command line, the user, the working directory, the container if any (name, image, compose project and service, " +
			"container port), the project and framework detected, the owner's cpu_percent (since the previous scan) and mem_bytes " +
			"when readable, and whether the port is already forwarded to the user's machine. " +
			"Use it to find the port of a server you just started, or to see what is running; display_name is a good label for " +
			"ports_forward. System services are hidden unless include_system is true.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listInput) (*mcp.CallToolResult, any, error) {
		return t.list(ctx, in)
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "ports_forward",
		Description: "Makes ports of this server reachable from the user's machine. Call it right after you start a server and confirm " +
			"it is listening (ports_list shows it). Give a reason in plain words: the user reads it in the AgentPort panel and " +
			"approves or refuses the whole batch there. The call waits up to 2 minutes for that decision. Each result has a state: " +
			"active (with local_port, url and, when the user's named addresses are on, name and named_url such as " +
			"http://site.myserver.localhost:47080; both urls already include the path; tell the user to open named_url when it is " +
			"present, otherwise url), pending_approval " +
			"(the user has not decided yet; check forwards_list later), denied or skipped. You never choose local ports, and you " +
			"cannot stop processes on the user's machine. When the server stops, call ports_unforward for its ports.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in forwardInput) (*mcp.CallToolResult, any, error) {
		return t.forward(ctx, in)
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "ports_unforward",
		Description: "Stops this session's use of forwarded ports, for example when a server you started has stopped. Pass ports, or " +
			"all=true for every port this session uses. A port that another agent session or the user still uses stays open, and " +
			"the result says which ports stay open and who holds them. It never closes another session's port.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in unforwardInput) (*mcp.CallToolResult, any, error) {
		return t.unforward(ctx, in)
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "forwards_list",
		Description: "Lists the ports currently forwarded to the user's machine, with the local URL, the named address (name and " +
			"named_url, such as http://site.myserver.localhost:47080, when the user's named addresses are on), label, origin " +
			"(agent or manual), the owners (this session, other sessions by agent name, or the user), whether this session owns " +
			"them, uptime, and health: whether the service behind the port answers (state up, down or unknown, since when, and " +
			"last_error). Give the user named_url when it is present, otherwise url. Use it to check whether a pending_approval " +
			"request was decided.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, any, error) {
		return t.listForwards(ctx)
	})
	registerServiceTools(s, t)
}

// ListEntry is one port in ports_list, and in `agentport ports --json`, which
// the Companion reads (internal/companion/detect.go mirrors it).
type ListEntry struct {
	Port int    `json:"port"`
	Bind string `json:"bind"`
	// DisplayName names the port when it has no label: see portscan.DisplayName.
	DisplayName    string `json:"display_name,omitempty"`
	PID            int    `json:"pid,omitempty"`
	Process        string `json:"process,omitempty"`
	Cmdline        string `json:"cmdline,omitempty"`
	User           string `json:"user,omitempty"`
	Container      string `json:"container,omitempty"`
	ContainerID    string `json:"container_id,omitempty"`
	Image          string `json:"image,omitempty"`
	ContainerPort  string `json:"container_port,omitempty"`
	ComposeProject string `json:"compose_project,omitempty"`
	ComposeService string `json:"compose_service,omitempty"`
	ComposeDir     string `json:"compose_dir,omitempty"`
	Engine         string `json:"engine,omitempty"`
	Project        string `json:"project,omitempty"`
	ProjectDir     string `json:"project_dir,omitempty"`
	Framework      string `json:"framework,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	// CPUPercent is the owner's CPU share since the previous scan (percent of
	// one core), absent on the first scan; MemBytes its resident memory.
	CPUPercent *float64      `json:"cpu_percent,omitempty"`
	MemBytes   int64         `json:"mem_bytes,omitempty"`
	Forwarded  *ForwardedRef `json:"forwarded,omitempty"`
}

// ForwardedRef says a port is already forwarded, and where.
type ForwardedRef struct {
	LocalPort int    `json:"local_port"`
	URL       string `json:"url"`
	NamedURL  string `json:"named_url,omitempty"`
	Mine      bool   `json:"mine"`
}

// ListPorts lists the listening ports of this server, as ports_list does: the
// excluded ports (sshd is always excluded) and, unless includeSystem is set, the
// system services are hidden; onlyUser drops the ports owned by root. Forwarded
// is not filled in: see MarkForwarded.
func ListPorts(ctx context.Context, scan func(context.Context, portscan.Options) ([]portscan.Listener, error), exclude []int, includeSystem, onlyUser bool) ([]ListEntry, error) {
	if scan == nil {
		scan = portscan.Scan
	}
	listeners, err := scan(ctx, portscan.Options{IncludeSystem: includeSystem, ExcludePorts: append([]int{sshdPort}, exclude...)})
	if err != nil {
		return nil, err
	}
	entries := []ListEntry{}
	for _, l := range listeners {
		if onlyUser && l.User == "root" {
			continue
		}
		entries = append(entries, listEntry(l))
	}
	return entries, nil
}

// listEntry copies a listener into a ListEntry. A listener that was not named
// (a test's fake scan) gets its display name here, from the same rule.
func listEntry(l portscan.Listener) ListEntry {
	name := l.DisplayName
	if name == "" {
		name = portscan.DisplayName(l)
	}
	return ListEntry{Port: l.Port, Bind: l.Bind, DisplayName: name, PID: l.PID, Process: l.Process,
		Cmdline: shortCmdline(l.Cmdline), User: l.User, Container: l.Container, ContainerID: l.ContainerID,
		Image: l.Image, ContainerPort: l.ContainerPort, ComposeProject: l.ComposeProject, ComposeService: l.ComposeService,
		ComposeDir: l.ComposeDir, Engine: l.Engine, Project: l.Project, ProjectDir: l.ProjectDir, Framework: l.Framework,
		Cwd: l.Cwd, CPUPercent: l.CPUPercent, MemBytes: l.MemBytes}
}

// MarkForwarded sets Forwarded on every entry whose port is forwarded.
func MarkForwarded(entries []ListEntry, forwards []portsproto.ForwardInfo) {
	byRemote := map[int]portsproto.ForwardInfo{}
	for _, f := range forwards {
		byRemote[f.RemotePort] = f
	}
	for i := range entries {
		if f, ok := byRemote[entries[i].Port]; ok {
			entries[i].Forwarded = &ForwardedRef{LocalPort: f.LocalPort, URL: f.URL, NamedURL: f.NamedURL, Mine: f.Mine}
		}
	}
}

func (t *PortTools) list(ctx context.Context, in listInput) (*mcp.CallToolResult, any, error) {
	entries, err := ListPorts(ctx, t.Scan, t.ExcludePorts, in.IncludeSystem, in.OnlyUser)
	if err != nil {
		return toolError(fmt.Errorf("list listening ports: %w", err))
	}
	forwards, fwdErr := t.Bridge.Forwards(ctx)
	MarkForwarded(entries, forwards)
	out := map[string]any{"ports": entries}
	if fwdErr != nil {
		out["forwarded_status"] = offlineText(fwdErr)
	}
	return jsonResult(out)
}

func (t *PortTools) forward(ctx context.Context, in forwardInput) (*mcp.CallToolResult, any, error) {
	req := portsproto.ForwardRequest{V: portsproto.Version, Reason: in.Reason, Group: in.Group}
	for _, p := range in.Ports {
		req.Ports = append(req.Ports, portsproto.PortRequest{RemotePort: p.RemotePort, Label: p.Label, Path: p.Path})
	}
	if err := req.Validate(); err != nil {
		return toolError(fmt.Errorf("invalid request: %w", err))
	}
	resp, err := t.Bridge.Forward(ctx, req)
	if err != nil {
		return toolFailure(err)
	}
	out := map[string]any{"results": resp.Results}
	for _, r := range resp.Results {
		if r.State == portsproto.StatePendingApproval {
			out["next"] = "The user has not decided yet. Call forwards_list later to see whether the request was approved."
			break
		}
	}
	return jsonResult(out)
}

func (t *PortTools) unforward(ctx context.Context, in unforwardInput) (*mcp.CallToolResult, any, error) {
	req := portsproto.UnforwardRequest{V: portsproto.Version, Ports: in.Ports, All: in.All}
	if err := req.Validate(); err != nil {
		return toolError(fmt.Errorf("invalid request: %w", err))
	}
	resp, err := t.Bridge.Unforward(ctx, req)
	if err != nil {
		return toolFailure(err)
	}
	return jsonResult(resp)
}

func (t *PortTools) listForwards(ctx context.Context) (*mcp.CallToolResult, any, error) {
	forwards, err := t.Bridge.Forwards(ctx)
	if err != nil {
		return toolFailure(err)
	}
	if forwards == nil {
		forwards = []portsproto.ForwardInfo{}
	}
	return jsonResult(map[string]any{"forwards": forwards})
}

// requestLostText is the answer when the Companion went away while a forward
// request waited for approval. The request is not re-sent, because the user may
// already have seen it and gone away; the agent calls again instead.
const requestLostText = "companion_restarted: the Companion stopped or restarted while this request waited for approval, " +
	"so the request was not kept. Call ports_forward again for these ports. Ports this session already uses come back " +
	"on their own once the Companion is running."

// toolFailure turns a bridge error into a tool error. An offline Companion gets
// the code agents are told to pass on, with the instruction for the user.
func toolFailure(err error) (*mcp.CallToolResult, any, error) {
	if errors.Is(err, ErrRequestLost) {
		return toolError(errors.New(requestLostText))
	}
	if CompanionOffline(err) {
		return toolError(errors.New(offlineText(err)))
	}
	return toolError(err)
}

// offlineText is the companion_offline message. Its instruction names the profile
// when the bridge knows it.
func offlineText(err error) string {
	var api *APIError
	if errors.As(err, &api) && api.Code == portsproto.CodeCompanionOff && api.Message != "" {
		return "companion_offline: " + api.Message
	}
	return "companion_offline: the Companion for this server is not reachable (the reverse tunnel is down). " +
		"Ask the user to run `agentport companion start <profile>` on their machine."
}

func shortCmdline(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if len(cmd) <= maxCmdline {
		return cmd
	}
	return cmd[:maxCmdline-3] + "..."
}

func jsonResult(value any) (*mcp.CallToolResult, any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return toolError(err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil, nil
}
