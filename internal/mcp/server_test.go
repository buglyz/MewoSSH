package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mewossh/internal/cli"
	"mewossh/internal/core"
	"mewossh/internal/mcp"
	"mewossh/internal/storage"
	"mewossh/internal/vault"

	pkgsftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

const (
	fixturePassword = "mcp-vault-password-fixture-90"
	fixtureSeed     = "JBSWY3DPEHPK3PKZ"
)

func startSSH(t *testing.T, root string) (*net.TCPAddr, gossh.PublicKey) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := gossh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	config := &gossh.ServerConfig{PasswordCallback: func(_ gossh.ConnMetadata, password []byte) (*gossh.Permissions, error) {
		if string(password) != fixturePassword {
			return nil, errors.New("fixture auth failed")
		}
		return nil, nil
	}}
	config.AddHostKey(key)
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer raw.Close()
				conn, channels, requests, err := gossh.NewServerConn(raw, config)
				if err != nil {
					return
				}
				defer conn.Close()
				go gossh.DiscardRequests(requests)
				for channel := range channels {
					if channel.ChannelType() != "session" {
						_ = channel.Reject(gossh.UnknownChannelType, "fixture accepts session channels only")
						continue
					}
					if ch, requests, err := channel.Accept(); err == nil {
						go serveFixtureSession(ch, requests, root)
					}
				}
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr), key.PublicKey()
}

func serveFixtureSession(ch gossh.Channel, requests <-chan *gossh.Request, root string) {
	defer ch.Close()
	for request := range requests {
		var payload struct{ Value string }
		if gossh.Unmarshal(request.Payload, &payload) != nil {
			_ = request.Reply(false, nil)
			continue
		}
		switch {
		case request.Type == "subsystem" && payload.Value == "sftp":
			_ = request.Reply(true, nil)
			if ftp, err := pkgsftp.NewServer(ch, pkgsftp.WithServerWorkingDirectory(root)); err == nil {
				defer ftp.Close()
				_ = ftp.Serve()
			}
			return
		case request.Type == "exec":
			_ = request.Reply(true, nil)
			_, _ = io.Copy(io.Discard, ch)
			switch {
			case strings.Contains(payload.Value, "---MEWO_DET---"):
				_, _ = io.WriteString(ch, "---MEWO_DET--- system\nphysical_cores\t2\n---MEWO_DET--- top_cpu\nPID USER %CPU %MEM COMMAND\n9 ops 0.1 1.0 "+fixtureSeed+"\n")
			case strings.Contains(payload.Value, "---MEWO_SEC---"):
				sections := []string{
					"Linux 6.0 x86_64", "1234.50 5000", "0.25 0.50 0.75", "cpu 10 20 30 40",
					"MemTotal: 8192 kB\nMemAvailable: 4096 kB", "", "", "9 ops 0.1 1.0 " + fixturePassword,
					"fixture-host", "Fixture Linux", "4",
				}
				_, _ = io.WriteString(ch, strings.Join(sections, "\n---MEWO_SEC---\n"))
			default:
				// Reflect saved credentials to verify the response filter, even on a
				// hostile SSH peer. The fixture never launches a shell on the host.
				_, _ = io.WriteString(ch, "ok\n"+fixturePassword+"\n")
				_, _ = io.WriteString(ch.Stderr(), fixtureSeed+"\n")
			}
			_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
			return
		default:
			_ = request.Reply(false, nil)
		}
	}
}

type auditLog struct {
	mu     sync.Mutex
	events []cli.AuditEvent
}

func (a *auditLog) Record(event cli.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, event)
	return nil
}

func (a *auditLog) snapshot() []cli.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.events)
}

func (a *auditLog) Read(host string, limit int) ([]map[string]any, error) {
	events := a.snapshot()
	rows := make([]map[string]any, 0, len(events))
	for i := len(events) - 1; i >= 0 && len(rows) < limit; i-- {
		event := events[i]
		if host != "" && event.Host != host {
			continue
		}
		row := map[string]any{"host": event.Host, "session_id": event.SessionID, "action": event.Action}
		rows = append(rows, row)
	}
	return rows, nil
}

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type stdioClient struct {
	t     *testing.T
	input *io.PipeWriter
	lines <-chan []byte
	next  int
}

func connectStdio(t *testing.T, server *mcp.Server) *stdioClient {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	in, input := io.Pipe()
	output, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- server.ServeStdio(ctx, in, out)
		_ = out.Close()
		_ = in.Close()
	}()
	lines := make(chan []byte, 8)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			select {
			case lines <- bytes.Clone(scanner.Bytes()):
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = input.Close()
		defer output.Close()
		defer cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("ServeStdio returned %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("ServeStdio did not stop at EOF")
		}
	})
	return &stdioClient{t: t, input: input, lines: lines}
}

func (c *stdioClient) send(v any) {
	c.t.Helper()
	if err := json.NewEncoder(c.input).Encode(v); err != nil {
		c.t.Fatal(err)
	}
}

func (c *stdioClient) receive(id string) rpcReply {
	c.t.Helper()
	select {
	case line := <-c.lines:
		var reply rpcReply
		if err := json.Unmarshal(line, &reply); err != nil || reply.JSONRPC != "2.0" || string(reply.ID) != id {
			c.t.Fatalf("expected JSON-RPC response id=%s, got %s (%v)", id, line, err)
		}
		return reply
	case <-time.After(10 * time.Second):
		c.t.Fatalf("timed out waiting for JSON-RPC response id=%s", id)
		return rpcReply{}
	}
}

func (c *stdioClient) request(method string, params any) rpcReply {
	c.t.Helper()
	c.next++
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	return c.receive(fmt.Sprint(c.next))
}

func (c *stdioClient) call(name string, args map[string]any, wantError string) string {
	c.t.Helper()
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	reply := c.request("tools/call", params)
	var result struct {
		Content []struct {
			Type, Text string
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(reply.Result, &result); reply.Error != nil || err != nil || len(result.Content) != 1 || result.Content[0].Type != "text" {
		c.t.Fatalf("invalid %s tool response: %+v (%v), result=%s", name, reply.Error, err, reply.Result)
	}
	text := result.Content[0].Text
	if result.IsError != (wantError != "") || !strings.Contains(text, wantError) {
		c.t.Fatalf("%s result: isError=%v text=%q, expected error containing %q", name, result.IsError, text, wantError)
	}
	return text
}

func TestSettingsDefaultsAndRoundTrip(t *testing.T) {
	s, err := cli.OpenService(t.Context(), t.TempDir(), cli.ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := mcp.LoadSettings(t.Context(), s.Store()); err != nil || got != (mcp.Settings{AllowSavedCredentials: true}) {
		t.Fatalf("MCP defaults %+v (%v)", got, err)
	}
	want := mcp.Settings{Enabled: true, AllowExec: true, AllowFileTransfer: true, AllowSudo: true}
	if err := mcp.SaveSettings(t.Context(), s.Store(), want); err != nil {
		t.Fatal(err)
	}
	var raw map[string]bool
	if found, err := s.Store().GetPreference(t.Context(), "mcp_settings", &raw); err != nil || !found || !raw["allow_sudo"] || raw["allow_saved_credentials"] {
		t.Fatalf("persisted MCP settings %+v, found=%v (%v)", raw, found, err)
	}
	if got, err := mcp.LoadSettings(t.Context(), s.Store()); err != nil || got != want {
		t.Fatalf("MCP round trip %+v (%v), want %+v", got, err, want)
	}
}

func TestStdioMCPPermissionsAndLoopback(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "test.txt"), []byte("first\nsecond\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	address, key := startSSH(t, root)
	profile := t.TempDir()
	audit := &auditLog{}
	service, err := cli.OpenService(t.Context(), profile, cli.ServiceOptions{Audit: audit, AuditReader: audit})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	// A separate handle models changes made by the desktop process.
	gui, err := storage.Open(t.Context(), filepath.Join(profile, "mewossh.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gui.Close() })
	meta, _, err := gui.LoadVaultMeta(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	v := vault.New()
	if err := v.UnlockWithDevice(meta, profile); err != nil {
		t.Fatal(err)
	}
	defer v.Lock()
	save := func(id, name string, allowMCP bool, jumps ...string) core.Connection {
		t.Helper()
		conn, err := gui.SaveConnectionWithCredentials(t.Context(), v, core.Connection{
			ID: id, Name: name, AuthType: core.AuthPassword, AllowMCP: allowMCP, JumpChain: jumps,
			Host: address.IP.String(), Port: address.Port, Username: "ops",
		}, []byte(fixturePassword), []byte(fixtureSeed))
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	allowed := save("approved", "Approved Server", true)
	disabled := save("private", "Private Server", false)
	middle := save("middle", "Middle Server", true, disabled.ID)
	routed := save("routed", "Routed Server", true, middle.Name)
	if err := gui.UpsertKnownHost(t.Context(), core.KnownHostRecord{
		HostPort: address.String(), KeyType: key.Type(), FingerprintSHA256: gossh.FingerprintSHA256(key),
		PublicKeyBase64: base64.StdEncoding.EncodeToString(key.Marshal()),
	}); err != nil {
		t.Fatal(err)
	}
	c := connectStdio(t, mcp.NewServer(service, "test-build"))
	c.send(map[string]any{"jsonrpc": "2.0", "id": "init", "method": "initialize", "params": map[string]any{
		"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "test", "version": "1"},
	}})
	init := c.receive(`"init"`)
	var handshake struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		ServerInfo      map[string]string          `json:"serverInfo"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(init.Result, &handshake); err != nil || init.Error != nil || handshake.ProtocolVersion != "2025-11-25" || handshake.ServerInfo["name"] != "mewossh" || handshake.ServerInfo["version"] != "test-build" || handshake.Capabilities["tools"] == nil {
		t.Fatalf("invalid initialize response: %s (%v)", init.Result, err)
	}
	for _, key := range []string{"resources", "prompts"} {
		var cap map[string]bool
		if err := json.Unmarshal(handshake.Capabilities[key], &cap); err != nil || len(cap) != 1 || cap["listChanged"] {
			t.Fatalf("%s capability: %s (%v)", key, handshake.Capabilities[key], err)
		}
	}
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	var catalog struct {
		Tools []struct {
			Name        string
			Description string
			InputSchema struct{ Type string }
			Annotations map[string]bool
		}
	}
	list := c.request("tools/list", nil)
	if err := json.Unmarshal(list.Result, &catalog); err != nil || list.Error != nil {
		t.Fatalf("tools/list: %s (%v)", list.Result, err)
	}
	var names []string
	exported := mcp.CatalogTools()
	for i, tool := range catalog.Tools {
		if tool.Description == "" || tool.InputSchema.Type != "object" {
			t.Fatalf("undocumented tool: %+v", tool)
		}
		if i >= len(exported) || tool.Name != exported[i].Name || exported[i].Category == "" || exported[i].Summary != tool.Description ||
			exported[i].ReadOnly != tool.Annotations["readOnlyHint"] || exported[i].Destructive != tool.Annotations["destructiveHint"] {
			t.Fatalf("tool catalog diverged: %+v, exported %+v", tool, exported)
		}
		for _, hint := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
			if _, ok := tool.Annotations[hint]; !ok {
				t.Errorf("missing %s: %+v", hint, tool)
			}
		}
		switch tool.Name {
		case "run_command":
			if exported[i].Permission != "sudo_optional" || !exported[i].Destructive || exported[i].ReadOnly {
				t.Fatalf("exec annotations: %+v", tool)
			}
		case "delete_remote_path", "write_remote_text_file", "rename_remote_path", "upload_file", "download_file", "mkdir_remote":
			if exported[i].Permission != "file_transfer" || exported[i].ReadOnly || !tool.Annotations["openWorldHint"] {
				t.Fatalf("file write annotations: %+v", tool)
			}
		default:
			if exported[i].Permission != "" || !exported[i].ReadOnly || exported[i].Destructive {
				t.Fatalf("read-only annotations: %+v", tool)
			}
		}
		names = append(names, tool.Name)
	}
	if !slices.Equal(names, []string{
		"list_sessions", "get_session", "run_command", "list_remote_files", "read_remote_text_file", "upload_file", "download_file", "list_audit_log",
		"test_connection", "get_host_metrics", "list_port_forwards", "list_snippets", "stat_remote_path", "search_remote_files",
		"write_remote_text_file", "mkdir_remote", "rename_remote_path", "delete_remote_path",
	}) {
		t.Fatalf("tool catalog: %v", names)
	}
	if ping := c.request("ping", nil); ping.Error != nil || string(ping.Result) != "{}" {
		t.Fatalf("ping: %+v", ping)
	}
	if _, err := io.WriteString(c.input, "{broken\n"); err != nil {
		t.Fatal(err)
	}
	if malformed := c.receive("null"); malformed.Error == nil || malformed.Error.Code != -32700 {
		t.Fatalf("missing parse error: %+v", malformed)
	}
	c.call("list_sessions", nil, "MCP 已关闭")

	settings := mcp.DefaultSettings()
	settings.Enabled = true
	update := func() {
		t.Helper()
		if err := mcp.SaveSettings(t.Context(), gui, settings); err != nil {
			t.Fatal(err)
		}
	}
	update()
	public := c.call("list_sessions", nil, "")
	var sessions []cli.SafeSession
	if err := json.Unmarshal([]byte(public), &sessions); err != nil || len(sessions) != 3 || slices.ContainsFunc(sessions, func(s cli.SafeSession) bool { return !s.AllowMCP || s.ID == disabled.ID }) {
		t.Fatalf("MCP session list: %s (%v)", public, err)
	}
	if strings.Contains(public, allowed.CredentialSecretID) || strings.Contains(public, allowed.TOTPSecretID) {
		t.Fatal("session metadata exposed credential references")
	}
	c.call("get_session", map[string]any{"session": disabled.ID}, "未开启 MCP 访问")
	text := c.call("get_session", map[string]any{"session": "approved server"}, "")
	var session cli.SafeSession
	if err := json.Unmarshal([]byte(text), &session); err != nil || session.ID != allowed.ID {
		t.Fatalf("get_session: %s (%v)", text, err)
	}
	command := map[string]any{"session": allowed.ID, "command": "fixture"}
	c.call("run_command", command, "未开启命令执行")
	c.call("upload_file", map[string]any{"session": allowed.ID, "local_path": "local.txt", "remote_dir": "."}, "未开启文件传输")
	c.call("download_file", map[string]any{"session": allowed.ID, "remote_path": "test.txt", "local_dir": t.TempDir()}, "未开启文件传输")
	for _, name := range []string{"write_remote_text_file", "mkdir_remote", "rename_remote_path", "delete_remote_path"} {
		c.call(name, map[string]any{"session": allowed.ID}, "未开启文件传输")
	}
	read := map[string]any{"session": allowed.ID, "remote_path": "test.txt", "max_lines": 1}
	var preview cli.ReadFileResult
	text = c.call("read_remote_text_file", read, "")
	if err := json.Unmarshal([]byte(text), &preview); err != nil || preview.Content != "first\n" || !preview.Truncated || preview.Lines != 1 {
		t.Fatalf("preview: %s (%v)", text, err)
	}
	c.call("list_remote_files", map[string]any{"session": allowed.ID, "remote_path": "."}, "")
	stat := decodeTool[cli.StatPathResult](t, c.call("stat_remote_path", map[string]any{"session": allowed.ID, "remote_path": "test.txt"}, ""))
	if stat.Name != "test.txt" || stat.Size != 13 || stat.IsDir || stat.Mode == "" || stat.ModTime == "" {
		t.Fatalf("stat: %+v", stat)
	}
	search := decodeTool[cli.SearchRemoteFilesResult](t, c.call("search_remote_files", map[string]any{
		"session": allowed.ID, "remote_path": ".", "name_pattern": "*.txt", "content_query": "SECOND",
	}, ""))
	if len(search.Matches) != 1 || search.Matches[0].Line != 2 || search.Matches[0].Snippet != "second" || search.Truncated {
		t.Fatalf("search: %+v", search)
	}
	probe := map[string]any{"session": allowed.ID}
	reachable := decodeTool[cli.TestConnectionResult](t, c.call("test_connection", probe, ""))
	if !reachable.Reachable || reachable.Host != address.IP.String() || reachable.SessionID != allowed.ID ||
		reachable.Port != address.Port || reachable.LatencyMs < 0 || !strings.HasPrefix(reachable.ServerVersion, "SSH-2.0-") {
		t.Fatalf("SSH test: %+v", reachable)
	}
	metrics := decodeTool[cli.HostMetricsResult](t, c.call("get_host_metrics", map[string]any{"session": allowed.ID, "include_detail": true}, ""))
	if metrics.Metrics.Hostname != "fixture-host" || metrics.Metrics.CPUCores != 4 || metrics.Metrics.MemUsedBytes != 4<<20 ||
		metrics.Detail == nil || metrics.Detail.CPUPhysicalCores != 2 || len(metrics.Metrics.Processes) != 1 ||
		metrics.Metrics.Processes[0].Command != "[REDACTED]" || len(metrics.Detail.TopCPU) != 1 || metrics.Detail.TopCPU[0].Command != "[REDACTED]" {
		t.Fatalf("metrics: %+v detail=%+v", metrics, metrics.Detail)
	}
	c.call("get_host_metrics", map[string]any{"session": disabled.ID}, "未开启 MCP 访问")
	c.call("test_connection", map[string]any{"session": routed.ID}, "跳板会话未开启 MCP 访问")

	settings.AllowExec = true
	update()
	c.call("run_command", map[string]any{"session": disabled.ID, "command": "fixture"}, "未开启 MCP 访问")
	c.call("run_command", map[string]any{"session": routed.ID, "command": "fixture"}, "跳板会话未开启 MCP 访问")
	c.call("read_remote_text_file", map[string]any{"session": routed.ID, "remote_path": "test.txt"}, "跳板会话未开启 MCP 访问")
	c.call("run_command", map[string]any{"session": allowed.ID, "command": "fixture", "sudo": true}, "未开启 sudo")
	c.call("run_command", map[string]any{"session": allowed.ID, "command": "fixture", "run_as": "root"}, "未开启 sudo")
	settings.AllowSavedCredentials = false
	update()
	c.call("run_command", command, "禁止使用已保存凭据")
	c.call("test_connection", probe, "禁止使用已保存凭据")
	c.call("stat_remote_path", map[string]any{"session": allowed.ID, "remote_path": "test.txt"}, "禁止使用已保存凭据")
	settings.AllowSavedCredentials = true
	update()
	c.call("run_command", map[string]any{"session": allowed.ID, "command": "fixture", "OnlyMCP": false}, "inputSchema")
	// A tools/call notification must neither execute nor write a response.
	c.send(map[string]any{"jsonrpc": "2.0", "method": "tools/call", "params": map[string]any{"name": "run_command", "arguments": command}})
	stdin := strings.Repeat("private-stdin-", 6000)
	command["env"], command["stdin"] = map[string]any{"SAFE_KEY": "private-env-value"}, stdin
	text = c.call("run_command", command, "")
	var result cli.ExecResult
	if err := json.Unmarshal([]byte(text), &result); err != nil || result.ExitCode != 0 || result.Stdout != "ok\n[REDACTED]\n" || result.Stderr != "[REDACTED]\n" {
		t.Fatalf("exec response: %s (%v)", text, err)
	}
	var runs int
	for _, ev := range audit.snapshot() {
		if ev.Action == "exec" && ev.SessionID == allowed.ID && ev.Error == "" {
			runs++
			if ev.Source != "mcp" || ev.ExitCode != 0 || ev.StdinBytes != len(stdin) || !slices.Equal(ev.EnvKeys, []string{"SAFE_KEY"}) {
				t.Fatalf("wrong exec audit: %+v", ev)
			}
		}
	}
	if runs != 1 {
		t.Fatalf("expected one authorized exec, got %d", runs)
	}
	if !slices.ContainsFunc(audit.snapshot(), func(ev cli.AuditEvent) bool {
		return ev.Source == "mcp" && ev.Action == "read_remote_text_file" && ev.SessionID == allowed.ID && ev.Error == ""
	}) {
		t.Fatal("successful read missing from audit")
	}
	wire, err := json.Marshal(audit.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{fixturePassword, fixtureSeed, "private-env-value", "private-stdin-", "first\\n", "ok\\n"} {
		if bytes.Contains(wire, []byte(forbidden)) {
			t.Fatal("private operation data appeared in the audit")
		}
	}
	if got := c.call("list_audit_log", map[string]any{"host": address.IP.String()}, ""); !strings.Contains(got, `"session_id":"approved"`) || strings.Contains(got, `"session_id":"private"`) {
		t.Fatalf("MCP audit scope: %s", got)
	}

	settings.AllowFileTransfer = true
	update()
	c.call("write_remote_text_file", map[string]any{"session": allowed.ID, "remote_path": "empty"}, "请提供要写入的文本")
	mkdir := map[string]any{"session": allowed.ID, "remote_path": "nested/build", "parents": true}
	if made := decodeTool[cli.MkdirResult](t, c.call("mkdir_remote", mkdir, "")); !made.Created {
		t.Fatalf("mkdir: %+v", made)
	}
	if made := decodeTool[cli.MkdirResult](t, c.call("mkdir_remote", mkdir, "")); made.Created {
		t.Fatalf("directory already existed: %+v", made)
	}
	write := map[string]any{"session": allowed.ID, "remote_path": "nested/build/config", "content": "héllo\n"}
	if wrote := decodeTool[cli.WriteFileResult](t, c.call("write_remote_text_file", write, "")); !wrote.Created || wrote.Bytes != len("héllo\n") {
		t.Fatalf("write: %+v", wrote)
	}
	c.call("write_remote_text_file", write, "远端文件已存在")
	write["overwrite"], write["content"] = true, "updated"
	if wrote := decodeTool[cli.WriteFileResult](t, c.call("write_remote_text_file", write, "")); wrote.Created || wrote.Bytes != 7 {
		t.Fatalf("overwrite: %+v", wrote)
	}
	c.call("rename_remote_path", map[string]any{"session": allowed.ID, "old_path": "nested/build/config", "new_path": "nested/build/settings"}, "")
	if got, err := os.ReadFile(filepath.Join(root, "nested", "build", "settings")); err != nil || string(got) != "updated" {
		t.Fatalf("rename did not move new content: %q (%v)", got, err)
	}
	// A regression in the guard must never send a system path to the fixture.
	c.call("delete_remote_path", map[string]any{"session": "guard-never-dials", "remote_path": "/var/../etc", "recursive": true}, "受保护的系统目录")
	if deleted := decodeTool[cli.DeletePathResult](t, c.call("delete_remote_path", map[string]any{"session": allowed.ID, "remote_path": "nested", "recursive": true}, "")); !deleted.Deleted {
		t.Fatalf("delete: %+v", deleted)
	}
	if _, err := os.Stat(filepath.Join(root, "nested")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recursive removal left directory: %v", err)
	}
	// The UTF-8 limit applies to decoded content. Control characters require
	// six times as much space on the JSON-RPC wire.
	big := decodeTool[cli.WriteFileResult](t, c.call("write_remote_text_file", map[string]any{
		"session": allowed.ID, "remote_path": "limit.txt", "content": strings.Repeat("\x01", cli.MaxWriteTextBytes),
	}, ""))
	if !big.Created || big.Bytes != cli.MaxWriteTextBytes {
		t.Fatalf("wire budget rejected the maximum valid payload: %+v", big)
	}
	dest := t.TempDir()
	c.call("upload_file", map[string]any{"session": disabled.ID, "local_path": filepath.Join(dest, "missing"), "remote_dir": "."}, "未开启 MCP 访问")
	c.call("download_file", map[string]any{"session": routed.ID, "remote_path": "test.txt", "local_dir": filepath.Join(dest, "missing")}, "跳板会话未开启 MCP 访问")
	download := map[string]any{"session": allowed.ID, "remote_path": "test.txt", "local_dir": dest}
	c.call("download_file", download, "")
	if got, err := os.ReadFile(filepath.Join(dest, "test.txt")); err != nil || string(got) != "first\nsecond\n" {
		t.Fatalf("download: %q (%v)", got, err)
	}
	c.call("download_file", download, "本地目标已存在")
	c.call("upload_file", map[string]any{"session": allowed.ID, "local_path": filepath.Join(dest, "test.txt"), "remote_dir": "incoming"}, "")
	if got, err := os.ReadFile(filepath.Join(root, "incoming", "test.txt")); err != nil || string(got) != "first\nsecond\n" {
		t.Fatalf("upload: %q (%v)", got, err)
	}
	allowed.AllowMCP = false
	if _, err := gui.SaveConnection(t.Context(), allowed); err != nil {
		t.Fatal(err)
	}
	c.call("get_session", map[string]any{"session": allowed.ID}, "未开启 MCP 访问")
	if got := c.call("list_audit_log", nil, ""); strings.Contains(got, `"session_id":"approved"`) {
		t.Fatalf("revoked session remains visible in MCP audit: %s", got)
	}
	settings.Enabled = false
	update()
	c.call("read_remote_text_file", read, "MCP 已关闭")
}

func decodeTool[T any](t *testing.T, raw string) T {
	t.Helper()
	var value T
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("decode tool result: %q (%v)", raw, err)
	}
	return value
}

func TestMCPResourcesPromptsAndSelfTest(t *testing.T) {
	ctx := t.Context()
	audit := &auditLog{}
	svc, err := cli.OpenService(ctx, t.TempDir(), cli.ServiceOptions{Audit: audit, AuditReader: audit})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	st := svc.Store()
	for _, session := range []core.Connection{
		{ID: "allowed", Name: "Ops / 东京", Host: "example.test", Port: 22, AuthType: core.AuthAgent, AllowMCP: true},
		{ID: "private", Name: "Private", Host: "private.test", Port: 22, AuthType: core.AuthAgent},
	} {
		if _, err := st.SaveConnection(ctx, session); err != nil {
			t.Fatal(err)
		}
		if err := audit.Record(cli.AuditEvent{SessionID: session.ID, Host: session.Host, Action: "test_connection"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SavePortForward(ctx, core.PortForwardRule{
			ID: "pf-" + session.ID, ConnectionID: session.ID, Name: session.Name, Kind: "L", BindPort: 4000, TargetPort: 80, TargetHost: "localhost",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.SaveSnippet(ctx, core.Snippet{
		ID: "snip-status", Title: "Check service", Category: "Operations",
		Template: "password=fixture-snippet-secret systemctl status fixture-health.service", RequireConfirm: true,
	}); err != nil {
		t.Fatal(err)
	}
	server := mcp.NewServer(svc, "self-test-fixture")
	checkSelfTest := func(result mcp.SelfTestResult, enabled bool, version string) {
		t.Helper()
		if !result.OK || result.Error != "" || result.Enabled != enabled || result.ApprovedHosts != 1 ||
			result.ProtocolVersion != mcp.ProtocolVersion || result.ServerVersion != version ||
			result.ToolCount != 18 || result.ResourceCount != 3 || result.PromptCount != 4 || result.Summary == "" || result.LatencyMs < 0 {
			t.Fatalf("unexpected self-test: %+v", result)
		}
	}
	checkSelfTest(server.SelfTest(ctx), false, "self-test-fixture")
	checkSelfTest(mcp.SelfTestStore(ctx, st, ""), false, "0.0.0-dev")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if got := mcp.SelfTestStore(cancelled, st, "cancelled"); got.OK || got.Error == "" {
		t.Fatalf("cancelled self-test: %+v", got)
	}

	c := connectStdio(t, server)
	for _, method := range []string{"tools/list", "resources/list", "resources/templates/list", "prompts/list"} {
		if response := c.request(method, nil); response.Error == nil {
			t.Fatalf("%s accepted before initialize", method)
		}
	}
	if response := c.request("initialize", nil); response.Error != nil {
		t.Fatalf("initialize: %+v", response.Error)
	}
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	decode := func(method string, params any, value any) {
		t.Helper()
		response := c.request(method, params)
		if err := json.Unmarshal(response.Result, value); err != nil || response.Error != nil {
			t.Fatalf("%s: %s (%v), RPC error=%+v", method, response.Result, err, response.Error)
		}
	}
	var resources struct {
		Resources []struct{ URI, Name, Description, MIMEType string }
	}
	decode("resources/list", nil, &resources)
	exported := mcp.CatalogResources()
	if len(resources.Resources) != 3 || len(exported) != 3 {
		t.Fatalf("resources: %+v, %+v", resources, exported)
	}
	for i, resource := range resources.Resources {
		if resource.URI != exported[i].URI || resource.Name != exported[i].Name ||
			resource.Description != exported[i].Description || resource.MIMEType != "application/json" {
			t.Fatalf("resource catalog diverged: %+v %+v", resource, exported[i])
		}
	}
	var templates struct {
		ResourceTemplates []struct{ URITemplate, MIMEType string }
	}
	decode("resources/templates/list", nil, &templates)
	if len(templates.ResourceTemplates) != 1 || templates.ResourceTemplates[0].URITemplate != "mewossh://sessions/{session}" ||
		templates.ResourceTemplates[0].MIMEType != "application/json" {
		t.Fatalf("resource template: %+v", templates)
	}
	read := func(uri string) rpcReply { return c.request("resources/read", map[string]string{"uri": uri}) }
	if disabled := read("mewossh://sessions"); disabled.Error == nil || !strings.Contains(disabled.Error.Message, "MCP 已关闭") {
		t.Fatalf("disabled resource read: %+v", disabled)
	}
	if err := mcp.SaveSettings(ctx, st, mcp.Settings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	checkSelfTest(mcp.SelfTestStore(ctx, st, "same-open-store"), true, "same-open-store")
	for _, uri := range []string{"mewossh://sessions/private", "mewossh://sessions/missing", "mewossh://sessions/allowed?bad", "mewossh://unknown"} {
		if reply := read(uri); reply.Error == nil || reply.Error.Code != -32002 {
			t.Fatalf("unknown or private URI %s: %+v", uri, reply)
		}
	}
	body := func(uri string) string {
		t.Helper()
		reply := read(uri)
		var out struct {
			Contents []struct{ URI, MIMEType, Text string }
		}
		if err := json.Unmarshal(reply.Result, &out); err != nil || reply.Error != nil || len(out.Contents) != 1 ||
			out.Contents[0].URI != uri || out.Contents[0].MIMEType != "application/json" {
			t.Fatalf("resource %s: %s (%v), RPC error=%+v", uri, reply.Result, err, reply.Error)
		}
		return out.Contents[0].Text
	}
	if sessions := decodeTool[[]cli.SafeSession](t, body("mewossh://sessions")); len(sessions) != 1 || sessions[0].ID != "allowed" {
		t.Fatalf("approved resources: %+v", sessions)
	}
	if session := decodeTool[cli.SafeSession](t, body("mewossh://sessions/"+url.PathEscape("Ops / 东京"))); session.ID != "allowed" {
		t.Fatalf("session resource: %+v", session)
	}
	if audit := decodeTool[[]map[string]any](t, body("mewossh://audit/recent")); len(audit) != 1 || audit[0]["session_id"] != "allowed" {
		t.Fatalf("audit resource: %+v", audit)
	}
	if raw := body("mewossh://snippets"); !strings.Contains(raw, "systemctl status") || strings.Contains(raw, "fixture-snippet-secret") {
		t.Fatalf("snippets resource: %s", raw)
	}
	for _, args := range []map[string]any{nil, {"session": "Ops / 东京"}} {
		rules := decodeTool[[]cli.SafePortForward](t, c.call("list_port_forwards", args, ""))
		if len(rules) != 1 || rules[0].ConnectionID != "allowed" || rules[0].BindPort != 4000 {
			t.Fatalf("forward rules: %+v", rules)
		}
	}
	c.call("list_port_forwards", map[string]any{"session": "private"}, "未开启 MCP 访问")
	for _, query := range []string{"OPERATIONS", "CHECK", "FIXTURE-HEALTH"} {
		out := decodeTool[[]cli.SafeSnippet](t, c.call("list_snippets", map[string]any{"query": query}, ""))
		if len(out) != 1 || out[0].ID != "snip-status" || strings.Contains(out[0].Command, "fixture-snippet-secret") || !out[0].RequireConfirm {
			t.Fatalf("snippet query %q: %+v", query, out)
		}
	}
	if out := decodeTool[[]cli.SafeSnippet](t, c.call("list_snippets", map[string]any{"query": "fixture-snippet-secret"}, "")); len(out) != 0 {
		t.Fatalf("snippet lookup searched redacted values: %+v", out)
	}

	var prompts struct {
		Prompts []struct {
			Name, Description string
			Arguments         []struct {
				Name     string
				Required bool
			}
		}
	}
	decode("prompts/list", nil, &prompts)
	catalog := mcp.CatalogPrompts()
	steps := map[string]string{"diagnose_host": "get_host_metrics", "inspect_service_logs": "journalctl",
		"audit_remote_config": "stat_remote_path", "safe_change_plan": "rollback"}
	arg := map[string]string{"inspect_service_logs": "service", "audit_remote_config": "path", "safe_change_plan": "goal"}
	if len(prompts.Prompts) != len(steps) || len(catalog) != len(steps) {
		t.Fatalf("prompt catalog: %+v %+v", prompts, catalog)
	}
	for i, prompt := range prompts.Prompts {
		if prompt.Name != catalog[i].Name || prompt.Description != catalog[i].Description || steps[prompt.Name] == "" {
			t.Fatalf("prompt catalog diverged: %+v, %+v", prompt, catalog[i])
		}
		values := map[string]string{"session": "allowed"}
		wantArgs := []string{"session"}
		if name := arg[prompt.Name]; name != "" {
			wantArgs = append(wantArgs, name)
			values[name] = "fixture-input"
		}
		var args []string
		for _, a := range prompt.Arguments {
			if !a.Required {
				t.Fatalf("missing required flag: %+v", a)
			}
			args = append(args, a.Name)
		}
		if !slices.Equal(args, wantArgs) {
			t.Fatalf("%s args: %v, want %v", prompt.Name, args, wantArgs)
		}
		var out struct {
			Description string
			Messages    []struct {
				Role    string
				Content struct{ Type, Text string }
			}
		}
		decode("prompts/get", map[string]any{"name": prompt.Name, "arguments": values}, &out)
		if out.Description != prompt.Description || len(out.Messages) != 1 || out.Messages[0].Role != "user" ||
			out.Messages[0].Content.Type != "text" || !strings.Contains(out.Messages[0].Content.Text, steps[prompt.Name]) ||
			!strings.Contains(out.Messages[0].Content.Text, `"session":"allowed"`) {
			t.Fatalf("%s prompt: %+v", prompt.Name, out)
		}
		delete(values, wantArgs[len(wantArgs)-1])
		if reply := c.request("prompts/get", map[string]any{"name": prompt.Name, "arguments": values}); reply.Error == nil || reply.Error.Code != -32602 {
			t.Fatalf("missing argument accepted for %s: %+v", prompt.Name, reply)
		}
	}
	if reply := c.request("prompts/get", map[string]string{"name": "missing"}); reply.Error == nil || reply.Error.Code != -32602 {
		t.Fatalf("unknown prompt: %+v", reply)
	}
}

func TestServeStdioStripsLeadingUTF8BOM(t *testing.T) {
	ctx := context.Background()
	svc, err := cli.OpenService(ctx, t.TempDir(), cli.ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	input := "\xEF\xBB\xBF{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{}}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"ping\"}\n"
	var out bytes.Buffer
	if err := mcp.NewServer(svc, "2.0.5").ServeStdio(ctx, strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio with UTF-8 BOM: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %d: %s", len(lines), out.String())
	}
	for i, line := range lines {
		var reply rpcReply
		if err := json.Unmarshal([]byte(line), &reply); err != nil || reply.Error != nil {
			t.Fatalf("response %d failed: %s (err=%v, rpcErr=%+v)", i, line, err, reply.Error)
		}
	}
}
