package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"mewossh/internal/storage"
	"mewossh/internal/vault"
)

type ToolCatalogItem struct {
	Name        string
	Category    string
	Summary     string
	Permission  string
	ReadOnly    bool
	Destructive bool
}

type ResourceCatalogItem struct {
	URI         string
	Name        string
	Description string
}

type PromptCatalogItem struct {
	Name        string
	Description string
}

func CatalogTools() []ToolCatalogItem {
	out := make([]ToolCatalogItem, 0, len(toolList))
	for _, t := range toolList {
		out = append(out, ToolCatalogItem{
			Name: t.Name, Category: t.category, Summary: t.Description, Permission: t.permission,
			ReadOnly: t.Annotations.ReadOnlyHint, Destructive: t.Annotations.DestructiveHint,
		})
	}
	return out
}

func CatalogResources() []ResourceCatalogItem {
	out := make([]ResourceCatalogItem, 0, len(resourceList))
	for _, r := range resourceList {
		out = append(out, ResourceCatalogItem{URI: r.URI, Name: r.Name, Description: r.Description})
	}
	return out
}

func CatalogPrompts() []PromptCatalogItem {
	out := make([]PromptCatalogItem, 0, len(promptList))
	for _, p := range promptList {
		out = append(out, PromptCatalogItem{Name: p.Name, Description: p.Description})
	}
	return out
}

const (
	categoryHost    = "主机与状态"
	categoryFiles   = "文件与 SFTP"
	categoryOps     = "命令与运维"
	categoryProfile = "审计与配置"

	permissionExec  = "exec"
	permissionSudo  = "sudo_optional"
	permissionFiles = "file_transfer"
)

type toolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema inputSchema     `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
	category    string
	permission  string
}

type toolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type inputSchema struct {
	Type                 string              `json:"type"`
	Properties           map[string]property `json:"properties"`
	Required             []string            `json:"required,omitempty"`
	AdditionalProperties bool                `json:"additionalProperties"`
}

type property struct {
	Type                 string    `json:"type"`
	Description          string    `json:"description"`
	Minimum              int       `json:"minimum,omitempty"`
	Maximum              int       `json:"maximum,omitempty"`
	Default              any       `json:"default,omitempty"`
	AdditionalProperties *property `json:"additionalProperties,omitempty"`
}

func tool(name, description, category, permission string, annotations toolAnnotations, fields map[string]property, required ...string) toolInfo {
	return toolInfo{
		Name: name, Description: description, category: category, permission: permission, Annotations: annotations,
		InputSchema: inputSchema{Type: "object", Properties: fields, Required: required},
	}
}

func str(description string) property { return property{Type: "string", Description: description} }
func boolean(description string) property {
	return property{Type: "boolean", Description: description, Default: false}
}

func integer(description string, maximum, fallback int) property {
	return property{Type: "integer", Description: description, Minimum: 1, Maximum: maximum, Default: fallback}
}

var (
	localRead    = toolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	remoteRead   = toolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: true}
	remoteCreate = toolAnnotations{IdempotentHint: true, OpenWorldHint: true}
	remoteChange = toolAnnotations{DestructiveHint: true, OpenWorldHint: true}
	sessionRef   = str("Saved session ID or exact case-insensitive name. Use the ID when names repeat.")
	remotePath   = str("Remote path.")
)

var toolList = []toolInfo{
	tool("list_sessions", "List saved sessions that have MCP access enabled. Returns connection metadata.", categoryHost, "", localRead, map[string]property{}),
	tool("get_session", "Read connection metadata for a session that has MCP access enabled.", categoryHost, "", localRead, map[string]property{
		"session": sessionRef,
	}, "session"),
	tool("run_command", "Run a POSIX shell command on an approved session. Returns stdout, stderr, the exit code, and whether the output was truncated. Requires AllowExec; sudo and run_as require AllowSudo.", categoryOps, permissionSudo, remoteChange, map[string]property{
		"session":          sessionRef,
		"command":          str("POSIX shell command to execute."),
		"cwd":              str("Remote working directory. An invalid directory exits with code 125."),
		"env":              {Type: "object", Description: "Environment variables for the command.", AdditionalProperties: &property{Type: "string"}},
		"stdin":            str("Text to supply to the command's standard input."),
		"sudo":             boolean("Run with sudo."),
		"run_as":           str("Run as this remote user via sudo."),
		"timeout_sec":      integer("Command and connection timeout in seconds.", 300, 30),
		"max_output_bytes": integer("Combined stdout and stderr byte budget.", 4<<20, 1<<20),
	}, "session", "command"),
	tool("list_remote_files", "List entries in a remote directory over SFTP.", categoryFiles, "", remoteRead, map[string]property{
		"session": sessionRef, "remote_path": str("Remote directory path; use . for the login directory."),
	}, "session", "remote_path"),
	tool("read_remote_text_file", "Read a UTF-8 text preview from a remote file up to 10 MiB. Returns the text, byte and line counts, and the truncation flag.", categoryFiles, "", remoteRead, map[string]property{
		"session": sessionRef, "remote_path": str("Remote file path."),
		"max_bytes": integer("Maximum UTF-8 bytes in the preview.", 2<<20, 512<<10),
		"max_lines": integer("Maximum lines in the preview.", 0, 500),
	}, "session", "remote_path"),
	tool("upload_file", "Upload a local file under its basename to a remote directory. Replaces an existing destination when the SFTP server supports replacement. Requires AllowFileTransfer.", categoryFiles, permissionFiles, remoteChange, map[string]property{
		"session": sessionRef, "local_path": str("Path to the file on the MewoSSH machine."), "remote_dir": str("Destination directory on the remote host."),
	}, "session", "local_path", "remote_dir"),
	tool("download_file", "Download a remote file under its basename to an existing local directory. Requires AllowFileTransfer.", categoryFiles, permissionFiles, remoteChange, map[string]property{
		"session": sessionRef, "remote_path": str("Path to the remote file."), "local_dir": str("Existing destination directory on the MewoSSH machine."),
		"overwrite": boolean("Replace an existing local file at the destination."),
	}, "session", "remote_path", "local_dir"),
	tool("list_audit_log", "Read recent sanitized audit events for sessions that currently allow MCP access.", categoryProfile, "", localRead, map[string]property{
		"host": str("Return events for this host only. Omit to include all approved hosts."), "limit": integer("Maximum recent events to read.", 0, 50),
	}),
	tool("test_connection", "Verify and authenticate an approved SSH route. Returns handshake latency and the SSH server version.", categoryHost, "", remoteRead, map[string]property{
		"session": sessionRef,
	}, "session"),
	tool("get_host_metrics", "Collect a single host metrics snapshot with the fixed SSH telemetry probe.", categoryHost, "", remoteRead, map[string]property{
		"session":        sessionRef,
		"include_detail": boolean("Also probe processes, services and network details, including the host's public egress IP."),
	}, "session"),
	tool("list_port_forwards", "List saved port-forward rules for approved sessions without opening tunnels.", categoryHost, "", localRead, map[string]property{
		"session": sessionRef,
	}),
	tool("list_snippets", "List saved operational snippets with credentials redacted. Returns templates without executing them.", categoryOps, "", localRead, map[string]property{
		"query": str("Case-insensitive text to match in the title, command, or category."),
	}),
	tool("stat_remote_path", "Read a remote path's type, mode, size, and modification time over SFTP.", categoryFiles, "", remoteRead, map[string]property{
		"session": sessionRef, "remote_path": remotePath,
	}, "session", "remote_path"),
	tool("search_remote_files", "Search filenames and small UTF-8 files over SFTP. Returns one matching line per file for a content search.", categoryFiles, "", remoteRead, map[string]property{
		"session": sessionRef, "remote_path": str("Directory to search or file to inspect."),
		"name_pattern":   str("Filename glob or substring. Omit to match any name."),
		"content_query":  str("Substring to find in regular UTF-8 files up to 256 KiB."),
		"max_depth":      integer("Maximum levels below the root.", 8, 4),
		"max_results":    integer("Maximum returned matches.", 500, 100),
		"case_sensitive": boolean("Match names and content case-sensitively."),
	}, "session", "remote_path"),
	tool("write_remote_text_file", "Write up to 4 MiB of UTF-8 text over SFTP. Requires AllowFileTransfer.", categoryFiles, permissionFiles, remoteChange, map[string]property{
		"session": sessionRef, "remote_path": remotePath,
		"content":     str("Text to write, including an empty string for an empty file."),
		"create_dirs": boolean("Create missing parent directories."),
		"overwrite":   boolean("Replace an existing regular file."),
	}, "session", "remote_path", "content"),
	tool("mkdir_remote", "Create a remote directory over SFTP. Requires AllowFileTransfer.", categoryFiles, permissionFiles, remoteCreate, map[string]property{
		"session": sessionRef, "remote_path": remotePath, "parents": boolean("Create missing ancestors."),
	}, "session", "remote_path"),
	tool("rename_remote_path", "Rename or move a remote path over SFTP. Requires AllowFileTransfer.", categoryFiles, permissionFiles, remoteChange, map[string]property{
		"session": sessionRef, "old_path": str("Current path."), "new_path": str("Destination path."),
	}, "session", "old_path", "new_path"),
	tool("delete_remote_path", "Delete a remote path over SFTP. Protects roots and critical system directories. Requires AllowFileTransfer.", categoryFiles, permissionFiles, remoteChange, map[string]property{
		"session": sessionRef, "remote_path": remotePath, "recursive": boolean("Delete directory contents recursively."),
	}, "session", "remote_path"),
}

const (
	sessionsURI    = "mewossh://sessions"
	snippetsURI    = "mewossh://snippets"
	recentAuditURI = "mewossh://audit/recent"
	sessionPrefix  = sessionsURI + "/"
	jsonMIME       = "application/json"
)

type resourceInfo struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MIMEType    string `json:"mimeType"`
}

var resourceList = []resourceInfo{
	{sessionsURI, "Approved SSH sessions", "Saved sessions that allow MCP access.", jsonMIME},
	{snippetsURI, "Operational snippets", "Saved command templates with credentials redacted.", jsonMIME},
	{recentAuditURI, "Recent audit events", "Sanitized audit entries for approved sessions.", jsonMIME},
}

type resourceTemplate struct {
	URITemplate string `json:"uriTemplate"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MIMEType    string `json:"mimeType"`
}

var resourceTemplateList = []resourceTemplate{
	{sessionPrefix + "{session}", "Approved SSH session", "Metadata for an approved session by ID or name.", jsonMIME},
}

type promptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

type promptInfo struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Arguments   []promptArgument `json:"arguments"`
	instruction string
}

var promptSession = promptArgument{"session", sessionRef.Description, true}

var promptList = []promptInfo{
	{
		"diagnose_host", "Diagnose host health with read-only SSH telemetry.",
		[]promptArgument{promptSession},
		"Run test_connection first. If the approved session is reachable, call get_host_metrics. Summarize the likely bottleneck, cite the measurements and flag unavailable counters. Leave the host unchanged.",
	},
	{
		"inspect_service_logs", "Inspect recent service logs without changing the host.",
		[]promptArgument{promptSession, {"service", "Service name to inspect.", true}},
		"Find the requested service's log path, then use stat_remote_path and a bounded read_remote_text_file preview. For journal-only logs, use a bounded read-only journalctl query only if command execution is permitted; validate and quote the service name as data, use no sudo, and avoid following or modifying logs. Summarize recent errors and timestamps without echoing secrets.",
	},
	{
		"audit_remote_config", "Review a remote configuration file before making changes.",
		[]promptArgument{promptSession, {"path", "Remote configuration file path.", true}},
		"Use stat_remote_path and read_remote_text_file to inspect the requested file. Report relevant settings, findings, and any truncation. Redact credentials and leave the remote configuration unchanged.",
	},
	{
		"safe_change_plan", "Prepare a read-first change plan with a backup and rollback.",
		[]promptArgument{promptSession, {"goal", "Desired outcome for the proposed change.", true}},
		"Use read-only tools to gather the current state. Propose the smallest change, a backup location, a verification check, and exact rollback conditions. Present the plan for approval before running any command or tool that changes state.",
	},
}

type SelfTestResult struct {
	OK              bool   `json:"ok"`
	ProtocolVersion string `json:"protocol_version"`
	ServerVersion   string `json:"server_version"`
	ToolCount       int    `json:"tool_count"`
	ResourceCount   int    `json:"resource_count"`
	PromptCount     int    `json:"prompt_count"`
	Enabled         bool   `json:"enabled"`
	ApprovedHosts   int    `json:"approved_hosts"`
	LatencyMs       int64  `json:"latency_ms"`
	Summary         string `json:"summary"`
	Error           string `json:"error,omitempty"`
}

// SelfTest checks the live profile and exercises the stdio protocol in memory.
// It uses catalog discovery only, so disabled MCP and zero approved hosts are
// reported separately from protocol failures.
func (s *Server) SelfTest(ctx context.Context) (result SelfTestResult) {
	start := time.Now()
	defer func() { result.LatencyMs = time.Since(start).Milliseconds() }()
	fail := func(err error) SelfTestResult {
		result.Summary = "MCP 自检失败"
		result.Error = vault.SanitizeLogText(err.Error())
		return result
	}
	if s.store == nil {
		return fail(errors.New("未打开 MewoSSH 资料库"))
	}
	settings, err := LoadSettings(ctx, s.store)
	if err != nil {
		return fail(fmt.Errorf("读取 MCP 设置: %w", err))
	}
	result.Enabled = settings.Enabled
	connections, err := s.store.ListConnections(ctx)
	if err != nil {
		return fail(fmt.Errorf("读取会话: %w", err))
	}
	for _, c := range connections {
		if c.AllowMCP {
			result.ApprovedHosts++
		}
	}

	var input, output bytes.Buffer
	encoder := json.NewEncoder(&input)
	_ = encoder.Encode(rpcRequest{JSONRPC: "2.0", Method: "initialize", ID: json.RawMessage("1"),
		Params: json.RawMessage(`{"protocolVersion":"` + ProtocolVersion + `","clientInfo":{"name":"mewossh-self-test","version":"1"},"capabilities":{}}`)})
	// A notification must not produce a response. Use no ID and no params.
	input.WriteString("{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n")
	for i, method := range []string{"tools/list", "resources/list", "prompts/list", "ping"} {
		_ = encoder.Encode(rpcRequest{JSONRPC: "2.0", Method: method, ID: json.RawMessage(fmt.Sprint(i + 2))})
	}
	if err := s.ServeStdio(ctx, &input, &output); err != nil {
		return fail(fmt.Errorf("MCP stdio: %w", err))
	}
	decoder := json.NewDecoder(&output)
	check := func(id int, method string, dest any) error {
		var reply struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      int             `json:"id"`
			Result  json.RawMessage `json:"result"`
			Error   *rpcError       `json:"error"`
		}
		if err := decoder.Decode(&reply); err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
		if reply.Error != nil {
			return fmt.Errorf("%s: %s", method, reply.Error.Message)
		}
		if reply.JSONRPC != "2.0" || reply.ID != id || len(reply.Result) == 0 || json.Unmarshal(reply.Result, dest) != nil {
			return fmt.Errorf("%s: 无效的 JSON-RPC 响应", method)
		}
		return nil
	}

	var handshake struct {
		ProtocolVersion string
		ServerInfo      struct{ Name, Version string }
		Capabilities    map[string]json.RawMessage
	}
	if err := check(1, "initialize", &handshake); err != nil {
		return fail(err)
	}
	result.ProtocolVersion, result.ServerVersion = handshake.ProtocolVersion, handshake.ServerInfo.Version
	if result.ProtocolVersion != ProtocolVersion || handshake.ServerInfo.Name != "mewossh" || result.ServerVersion != s.version ||
		handshake.Capabilities["tools"] == nil || handshake.Capabilities["resources"] == nil || handshake.Capabilities["prompts"] == nil {
		return fail(errors.New("initialize: 服务标识或能力声明异常"))
	}
	var tools struct{ Tools []toolInfo }
	var resources struct{ Resources []resourceInfo }
	var prompts struct{ Prompts []promptInfo }
	var ping map[string]json.RawMessage
	for _, step := range []struct {
		id     int
		method string
		dest   any
	}{
		{2, "tools/list", &tools},
		{3, "resources/list", &resources},
		{4, "prompts/list", &prompts},
		{5, "ping", &ping},
	} {
		if err := check(step.id, step.method, step.dest); err != nil {
			return fail(err)
		}
	}
	result.ToolCount, result.ResourceCount, result.PromptCount = len(tools.Tools), len(resources.Resources), len(prompts.Prompts)
	if result.ToolCount != len(toolList) || result.ResourceCount != len(resourceList) || result.PromptCount != len(promptList) ||
		ping == nil || len(ping) != 0 || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return fail(errors.New("MCP 能力目录或 ping 响应异常"))
	}
	result.OK = true
	result.Summary = "MCP stdio 自检通过"
	return result
}

// SelfTestStore borrows the desktop's open store without reopening or unlocking it.
func SelfTestStore(ctx context.Context, store *storage.Store, version string) SelfTestResult {
	return newServerWithStore(store, version).SelfTest(ctx)
}
