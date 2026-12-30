// Package sshmcp implements Kova's built-in Model Context Protocol (MCP)
// stdio server so coding agents (Claude Code, Codex, Cursor, Gemini CLI, etc.)
// can inspect saved SSH hosts, read live metrics, run approved commands or
// snippets, manage port forwards, and record persistent server activity —
// while NEVER exposing passwords, private keys, or passphrases.
package sshmcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"kero/internal/proto"
	"kero/internal/sshactivity"
	"kero/internal/sshprofile"
)

const (
	ServerName    = "kova"
	ServerVersion = "1.0.0"
	ProtocolVer   = "2025-06-18"
)

// AgentHost is the strict secret-free projection of an SSH profile exposed to
// MCP clients. No password, private key, or passphrase field exists on this type.
type AgentHost struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Group         string `json:"group,omitempty"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	AuthKind      string `json:"authKind"`
	IdentityName  string `json:"identityName,omitempty"`
	JumpHost      string `json:"jumpHost,omitempty"`
	RemoteDir     string `json:"remoteDir,omitempty"`
	Encoding      string `json:"encoding,omitempty"`
	HasPassword   bool   `json:"hasPassword,omitempty"`
	HasPassphrase bool   `json:"hasPassphrase,omitempty"`
}

// Backend abstracts the kovad RPCs used by the MCP server so unit tests can
// drive the full JSON-RPC server in-memory without spawning sockets.
type Backend interface {
	LoadConfig() (sshprofile.Config, error)
	Policy() (proto.MCPPolicy, error)
	RequestApproval(req proto.MCPApprovalRequest) (proto.MCPApprovalDecision, error)
	RecordActivity(entry proto.MCPActivityEntry) (proto.MCPActivityEntry, error)
	ListActivity(profileID string, limit int) ([]proto.MCPActivityEntry, error)
	GetMetrics(profileID string) (proto.SSHStats, error)
	Exec(params proto.SSHExecParams) (proto.SSHExecResult, error)
	ListForwards() ([]proto.SSHForwardStatus, error)
	StartForward(id string) (proto.SSHForwardStatus, error)
	StopForward(id string) error
	ReadFile(profileID, path string) (string, error)
	WriteFile(profileID, path, content string) error
}

// Server serves MCP JSON-RPC 2.0 requests over newline-delimited stdio.
type Server struct {
	AgentName string
	Backend   Backend
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads newline-delimited JSON-RPC messages from r and writes responses to w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if strings.TrimSpace(s.AgentName) == "" {
		s.AgentName = "mcp-client"
	}
	br := bufio.NewReaderSize(r, 1<<20)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, err := br.ReadBytes('\n')
		if len(bytesTrimSpace(line)) > 0 {
			resp := s.handleLine(line)
			if resp != nil {
				if werr := enc.Encode(resp); werr != nil {
					return werr
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func (s *Server) handleLine(line []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
		}
	}
	// Notifications carry no id and expect no response.
	if len(req.ID) == 0 || string(req.ID) == "null" && strings.HasPrefix(req.Method, "notifications/") {
		return nil
	}

	res, rerr := s.dispatch(req)
	if rerr != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rerr}
	}
	return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}
}

func (s *Server) dispatch(req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
			ClientInfo      struct {
				Name string `json:"name"`
			} `json:"clientInfo"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.ClientInfo.Name != "" && (s.AgentName == "" || s.AgentName == "mcp-client") {
			s.AgentName = p.ClientInfo.Name
		}
		ver := ProtocolVer
		if p.ProtocolVersion == "2024-11-05" {
			ver = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": ver,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"subscribe": false, "listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    ServerName,
				"version": ServerVersion,
			},
			"instructions": "Kova SSH MCP server. Read host inventories, live metrics, snippets, forwards, and persistent activity logs without ever accessing raw secrets. Always pass a concise `task` goal when running commands or writing files, and call `get_activity` before modifying a host so you see what prior agents changed.",
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{"tools": toolDefinitions()}, nil

	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}
		}
		return s.callTool(p.Name, p.Arguments)

	case "resources/list":
		return s.listResources()

	case "resources/templates/list":
		return map[string]any{
			"resourceTemplates": []map[string]any{
				{"uriTemplate": "kova://hosts/{id}", "name": "SSH Host Details", "mimeType": "application/json"},
				{"uriTemplate": "kova://hosts/{id}/metrics", "name": "SSH Host Live Metrics", "mimeType": "application/json"},
				{"uriTemplate": "kova://hosts/{id}/activity", "name": "SSH Host Agent Activity", "mimeType": "application/json"},
			},
		}, nil

	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}
		}
		return s.readResource(p.URI)

	default:
		return nil, &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
}

func (s *Server) projectHosts(cfg sshprofile.Config) []AgentHost {
	idNames := map[string]string{}
	for _, id := range cfg.Identities {
		idNames[id.ID] = id.Name
	}
	profNames := map[string]string{}
	for _, p := range cfg.Profiles {
		profNames[p.ID] = p.EffectiveName()
	}
	out := make([]AgentHost, 0, len(cfg.Profiles))
	for _, p := range cfg.Profiles {
		p.Normalize()
		out = append(out, AgentHost{
			ID:            p.ID,
			Name:          p.EffectiveName(),
			Group:         p.Group,
			Host:          p.Host,
			Port:          p.EffectivePort(),
			User:          p.EffectiveUser(),
			AuthKind:      string(p.Auth),
			IdentityName:  idNames[p.IdentityID],
			JumpHost:      profNames[p.JumpHost],
			RemoteDir:     p.RemoteDir,
			Encoding:      p.Encoding,
			HasPassword:   p.HasPassword,
			HasPassphrase: p.HasPassphrase,
		})
	}
	return out
}

func (s *Server) ensureEnabled() error {
	pol, err := s.Backend.Policy()
	if err != nil {
		return err
	}
	if !pol.Enabled {
		return errors.New("Kova MCP server is disabled in Settings › Agents")
	}
	return nil
}

func toolJSON(v any) map[string]any {
	b, _ := json.MarshalIndent(v, "", "  ")
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(b)}},
	}
}

func toolErr(msg string) map[string]any {
	return map[string]any{
		"isError": true,
		"content": []map[string]any{{"type": "text", "text": msg}},
	}
}

func (s *Server) callTool(name string, rawArgs json.RawMessage) (any, *rpcError) {
	if err := s.ensureEnabled(); err != nil {
		return toolErr(err.Error()), nil
	}
	switch name {
	case "list_hosts":
		var a struct {
			Query string `json:"query"`
			Group string `json:"group"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		cfg, err := s.Backend.LoadConfig()
		if err != nil {
			return toolErr(err.Error()), nil
		}
		q := strings.ToLower(strings.TrimSpace(a.Query))
		g := strings.ToLower(strings.TrimSpace(a.Group))
		var hosts []AgentHost
		for _, h := range s.projectHosts(cfg) {
			if g != "" && strings.ToLower(h.Group) != g {
				continue
			}
			if q != "" {
				hay := strings.ToLower(h.Name + " " + h.Host + " " + h.Group + " " + h.User + " " + h.ID)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			hosts = append(hosts, h)
		}
		return toolJSON(hosts), nil

	case "get_host":
		var a struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		cfg, err := s.Backend.LoadConfig()
		if err != nil {
			return toolErr(err.Error()), nil
		}
		for _, h := range s.projectHosts(cfg) {
			if (a.ID != "" && h.ID == a.ID) || (a.Name != "" && strings.EqualFold(h.Name, a.Name)) {
				return toolJSON(h), nil
			}
		}
		return toolErr("host not found"), nil

	case "get_metrics":
		var a struct {
			ProfileID string `json:"profile_id"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if a.ProfileID == "" {
			return toolErr("profile_id is required"), nil
		}
		st, err := s.Backend.GetMetrics(a.ProfileID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(st), nil

	case "list_snippets":
		var a struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		cfg, err := s.Backend.LoadConfig()
		if err != nil {
			return toolErr(err.Error()), nil
		}
		q := strings.ToLower(strings.TrimSpace(a.Query))
		var out []sshprofile.Snippet
		for _, sn := range cfg.Snippets {
			if q == "" || strings.Contains(strings.ToLower(sn.Name+" "+sn.Group+" "+sn.Description+" "+sn.Command), q) {
				out = append(out, sn)
			}
		}
		return toolJSON(out), nil

	case "list_forwards":
		fwds, err := s.Backend.ListForwards()
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(fwds), nil

	case "get_activity":
		var a struct {
			ProfileID string `json:"profile_id"`
			Limit     int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		list, err := s.Backend.ListActivity(a.ProfileID, a.Limit)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(list), nil

	case "read_file":
		var a struct {
			ProfileID string `json:"profile_id"`
			Path      string `json:"path"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if a.ProfileID == "" || a.Path == "" {
			return toolErr("profile_id and path are required"), nil
		}
		text, err := s.Backend.ReadFile(a.ProfileID, a.Path)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
		}, nil

	case "run_command", "run_snippet":
		var a struct {
			Targets     []string `json:"targets"`
			Command     string   `json:"command"`
			SnippetID   string   `json:"snippet_id"`
			Task        string   `json:"task"`
			TimeoutSec  int      `json:"timeout_s"`
			Concurrency int      `json:"concurrency"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if len(a.Targets) == 0 {
			return toolErr("targets is required"), nil
		}
		cfg, err := s.Backend.LoadConfig()
		if err != nil {
			return toolErr(err.Error()), nil
		}
		cmd := strings.TrimSpace(a.Command)
		if name == "run_snippet" {
			sn := sshprofile.FindSnippet(cfg.Snippets, a.SnippetID)
			if sn == nil {
				return toolErr("snippet not found: " + a.SnippetID), nil
			}
			cmd = sn.Command
			if a.Task == "" {
				a.Task = "Run snippet: " + sn.Name
			}
		}
		if cmd == "" {
			return toolErr("command is required"), nil
		}
		risk := sshactivity.ClassifyCommandRisk(cmd)
		targetNames := resolveTargetNames(cfg.Profiles, a.Targets)

		dec, err := s.Backend.RequestApproval(proto.MCPApprovalRequest{
			Agent:   s.AgentName,
			Tool:    name,
			Task:    a.Task,
			Targets: targetNames,
			Command: cmd,
			Risk:    risk,
		})
		if err != nil || dec.Decision == "deny" || dec.Decision == "" {
			msg := "denied by user"
			if err != nil {
				msg = err.Error()
			}
			for _, pid := range a.Targets {
				_, _ = s.Backend.RecordActivity(proto.MCPActivityEntry{
					Task:        a.Task,
					Agent:       s.AgentName,
					ProfileID:   pid,
					ProfileName: profileNameByID(cfg.Profiles, pid),
					Tool:        name,
					Command:     cmd,
					Risk:        risk,
					Outcome:     "denied",
					Output:      msg,
				})
			}
			return toolErr("action denied: " + msg), nil
		}

		res, err := s.Backend.Exec(proto.SSHExecParams{
			ProfileIDs:  a.Targets,
			Command:     cmd,
			TimeoutSec:  a.TimeoutSec,
			Concurrency: a.Concurrency,
		})
		if err != nil {
			return toolErr(err.Error()), nil
		}
		for _, hr := range res.Results {
			outcome := "ok"
			outPreview := strings.TrimSpace(hr.Stdout)
			if hr.Error != "" || hr.ExitCode != 0 {
				outcome = "error"
				if hr.Error != "" {
					outPreview = hr.Error
				} else if hr.Stderr != "" {
					outPreview = strings.TrimSpace(hr.Stderr)
				}
			}
			_, _ = s.Backend.RecordActivity(proto.MCPActivityEntry{
				Task:        a.Task,
				Agent:       s.AgentName,
				ProfileID:   hr.ProfileID,
				ProfileName: hr.Name,
				Tool:        name,
				Command:     cmd,
				Risk:        risk,
				Outcome:     outcome,
				ExitCode:    hr.ExitCode,
				Output:      outPreview,
				DurationMs:  hr.DurationMs,
			})
		}
		return toolJSON(res), nil

	case "write_file":
		var a struct {
			ProfileID string `json:"profile_id"`
			Path      string `json:"path"`
			Content   string `json:"content"`
			Task      string `json:"task"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if a.ProfileID == "" || a.Path == "" {
			return toolErr("profile_id and path are required"), nil
		}
		cfg, _ := s.Backend.LoadConfig()
		pname := profileNameByID(cfg.Profiles, a.ProfileID)
		dec, err := s.Backend.RequestApproval(proto.MCPApprovalRequest{
			Agent:   s.AgentName,
			Tool:    "write_file",
			Task:    a.Task,
			Targets: []string{pname},
			Command: fmt.Sprintf("write %s (%d bytes)", a.Path, len(a.Content)),
			Risk:    "modify",
		})
		if err != nil || dec.Decision == "deny" || dec.Decision == "" {
			msg := "denied by user"
			if err != nil {
				msg = err.Error()
			}
			_, _ = s.Backend.RecordActivity(proto.MCPActivityEntry{
				Task: a.Task, Agent: s.AgentName, ProfileID: a.ProfileID, ProfileName: pname,
				Tool: "write_file", Command: a.Path, Risk: "modify", Outcome: "denied", Output: msg,
			})
			return toolErr("write_file denied: " + msg), nil
		}
		start := time.Now()
		err = s.Backend.WriteFile(a.ProfileID, a.Path, a.Content)
		outcome, outMsg := "ok", fmt.Sprintf("wrote %d bytes to %s", len(a.Content), a.Path)
		if err != nil {
			outcome, outMsg = "error", err.Error()
		}
		_, _ = s.Backend.RecordActivity(proto.MCPActivityEntry{
			Task: a.Task, Agent: s.AgentName, ProfileID: a.ProfileID, ProfileName: pname,
			Tool: "write_file", Command: a.Path, Risk: "modify", Outcome: outcome,
			Output: outMsg, DurationMs: time.Since(start).Milliseconds(),
		})
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(map[string]any{"ok": true, "path": a.Path, "bytes": len(a.Content)}), nil

	case "start_forward", "stop_forward":
		var a struct {
			ID   string `json:"id"`
			Task string `json:"task"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if a.ID == "" {
			return toolErr("id is required"), nil
		}
		dec, err := s.Backend.RequestApproval(proto.MCPApprovalRequest{
			Agent:   s.AgentName,
			Tool:    name,
			Task:    a.Task,
			Command: name + " " + a.ID,
			Risk:    "modify",
		})
		if err != nil || dec.Decision == "deny" || dec.Decision == "" {
			return toolErr(name + " denied"), nil
		}
		if name == "start_forward" {
			st, err := s.Backend.StartForward(a.ID)
			if err != nil {
				return toolErr(err.Error()), nil
			}
			_, _ = s.Backend.RecordActivity(proto.MCPActivityEntry{
				Task: a.Task, Agent: s.AgentName, ProfileID: st.ProfileID, ProfileName: st.ProfileName,
				Tool: name, Command: st.Name, Risk: "modify", Outcome: "ok", Output: st.ListenAddr,
			})
			return toolJSON(st), nil
		}
		if err := s.Backend.StopForward(a.ID); err != nil {
			return toolErr(err.Error()), nil
		}
		_, _ = s.Backend.RecordActivity(proto.MCPActivityEntry{
			Task: a.Task, Agent: s.AgentName, Tool: name, Command: a.ID, Risk: "modify", Outcome: "ok",
		})
		return toolJSON(map[string]any{"ok": true, "id": a.ID}), nil

	case "log_activity":
		var a struct {
			ProfileID string `json:"profile_id"`
			Task      string `json:"task"`
			Command   string `json:"command"`
			Summary   string `json:"summary"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		cfg, _ := s.Backend.LoadConfig()
		entry, err := s.Backend.RecordActivity(proto.MCPActivityEntry{
			Task:        a.Task,
			Agent:       s.AgentName,
			ProfileID:   a.ProfileID,
			ProfileName: profileNameByID(cfg.Profiles, a.ProfileID),
			Tool:        "log_activity",
			Command:     a.Command,
			Outcome:     "logged",
			Output:      a.Summary,
		})
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(entry), nil

	default:
		return nil, &rpcError{Code: -32602, Message: "unknown tool: " + name}
	}
}

func (s *Server) listResources() (any, *rpcError) {
	cfg, err := s.Backend.LoadConfig()
	if err != nil {
		return nil, &rpcError{Code: -32000, Message: err.Error()}
	}
	resources := []map[string]any{
		{"uri": "kova://hosts", "name": "All SSH Hosts", "mimeType": "application/json"},
	}
	for _, h := range s.projectHosts(cfg) {
		resources = append(resources, map[string]any{
			"uri":      "kova://hosts/" + h.ID,
			"name":     h.Name,
			"mimeType": "application/json",
		})
	}
	return map[string]any{"resources": resources}, nil
}

func (s *Server) readResource(uri string) (any, *rpcError) {
	if err := s.ensureEnabled(); err != nil {
		return nil, &rpcError{Code: -32000, Message: err.Error()}
	}
	cfg, err := s.Backend.LoadConfig()
	if err != nil {
		return nil, &rpcError{Code: -32000, Message: err.Error()}
	}
	wrap := func(v any) (any, *rpcError) {
		b, _ := json.MarshalIndent(v, "", "  ")
		return map[string]any{
			"contents": []map[string]any{{"uri": uri, "mimeType": "application/json", "text": string(b)}},
		}, nil
	}
	if uri == "kova://hosts" {
		return wrap(s.projectHosts(cfg))
	}
	rest := strings.TrimPrefix(uri, "kova://hosts/")
	if rest == uri {
		return nil, &rpcError{Code: -32602, Message: "unknown resource URI: " + uri}
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	switch {
	case len(parts) == 1:
		for _, h := range s.projectHosts(cfg) {
			if h.ID == id {
				return wrap(h)
			}
		}
		return nil, &rpcError{Code: -32002, Message: "host not found: " + id}
	case len(parts) == 2 && parts[1] == "metrics":
		st, err := s.Backend.GetMetrics(id)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return wrap(st)
	case len(parts) == 2 && parts[1] == "activity":
		act, err := s.Backend.ListActivity(id, 50)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return wrap(act)
	default:
		return nil, &rpcError{Code: -32602, Message: "unknown resource URI: " + uri}
	}
}

func resolveTargetNames(profiles []sshprofile.Profile, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, profileNameByID(profiles, id))
	}
	return out
}

func profileNameByID(profiles []sshprofile.Profile, id string) string {
	if p := sshprofile.Find(profiles, id); p != nil {
		return p.EffectiveName()
	}
	return id
}

func toolDefinitions() []map[string]any {
	obj := func(props map[string]any, req ...string) map[string]any {
		m := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			m["required"] = req
		}
		return m
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	integer := func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
	strArr := func(desc string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
	}
	return []map[string]any{
		{"name": "list_hosts", "description": "List saved SSH servers (metadata only; never returns secrets).", "inputSchema": obj(map[string]any{"query": str("Optional search filter"), "group": str("Optional group name")})},
		{"name": "get_host", "description": "Get secret-free metadata for one SSH server by id or name.", "inputSchema": obj(map[string]any{"id": str("Profile ID"), "name": str("Profile name")})},
		{"name": "get_metrics", "description": "Collect live CPU, memory, disk, network, GPU, Docker, and top processes for an SSH server.", "inputSchema": obj(map[string]any{"profile_id": str("Profile ID")}, "profile_id")},
		{"name": "list_snippets", "description": "List saved SSH command snippets.", "inputSchema": obj(map[string]any{"query": str("Optional filter")})},
		{"name": "list_forwards", "description": "List saved SSH port forwards (-L/-R/-D) and their live status.", "inputSchema": obj(map[string]any{})},
		{"name": "get_activity", "description": "Read persistent agent activity audit log across sessions, optionally filtered by profile_id.", "inputSchema": obj(map[string]any{"profile_id": str("Optional profile ID"), "limit": integer("Max entries (default 100)")})},
		{"name": "read_file", "description": "Read a remote file over SFTP (capped at 1 MiB).", "inputSchema": obj(map[string]any{"profile_id": str("Profile ID"), "path": str("Remote file path")}, "profile_id", "path")},
		{"name": "run_command", "description": "Run a shell command on one or more SSH servers (requires user approval in Kova).", "inputSchema": obj(map[string]any{"targets": strArr("Target profile IDs"), "command": str("Shell command to run"), "task": str("Short human-readable task goal for the audit log"), "timeout_s": integer("Timeout seconds"), "concurrency": integer("Max parallel hosts")}, "targets", "command")},
		{"name": "run_snippet", "description": "Execute a saved snippet on one or more SSH servers (requires user approval in Kova).", "inputSchema": obj(map[string]any{"targets": strArr("Target profile IDs"), "snippet_id": str("Snippet ID"), "task": str("Short task goal"), "timeout_s": integer("Timeout seconds")}, "targets", "snippet_id")},
		{"name": "write_file", "description": "Write a remote file over SFTP (capped at 1 MiB; requires user approval).", "inputSchema": obj(map[string]any{"profile_id": str("Profile ID"), "path": str("Remote path"), "content": str("UTF-8 content"), "task": str("Short task goal")}, "profile_id", "path", "content")},
		{"name": "start_forward", "description": "Start a saved SSH port forward (requires user approval).", "inputSchema": obj(map[string]any{"id": str("Forward ID"), "task": str("Short task goal")}, "id")},
		{"name": "stop_forward", "description": "Stop a running SSH port forward (requires user approval).", "inputSchema": obj(map[string]any{"id": str("Forward ID"), "task": str("Short task goal")}, "id")},
		{"name": "log_activity", "description": "Record an external server operation into Kova's persistent per-server audit log.", "inputSchema": obj(map[string]any{"profile_id": str("Profile ID"), "task": str("Task goal"), "command": str("Optional command run"), "summary": str("Outcome summary")}, "task", "summary")},
	}
}
