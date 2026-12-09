package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mewossh/internal/audit"
	"mewossh/internal/cli"
	"mewossh/internal/core"
	"mewossh/internal/mcp"
)

func TestDispatchSubcommandCLISessionsAndAudit(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	svc, err := cli.OpenService(ctx, dir, cli.ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	row, err := svc.Store().SaveConnection(ctx, core.Connection{
		Name: "预发巡检", Host: "192.0.2.20", Port: 2222, Username: "ops",
		AuthType: core.AuthAgent, CredentialSecretID: "private-reference",
	})
	if closeErr := svc.Close(); closeErr != nil || err != nil {
		t.Fatalf("seed profile: save=%v close=%v", err, closeErr)
	}

	run := func(args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		ok, code := dispatchSubcommand(ctx, args, strings.NewReader(""), &stdout, &stderr)
		if !ok || code != 0 || stderr.Len() != 0 {
			t.Fatalf("headless dispatch: handled=%v code=%d stderr=%s", ok, code, &stderr)
		}
		return stdout.Bytes()
	}
	out := run("--data-dir", dir, "cli", "sessions", "--json")
	var sessions []cli.SafeSession
	if err := json.Unmarshal(out, &sessions); err != nil || len(sessions) != 1 || sessions[0].ID != row.ID ||
		sessions[0].Port != 2222 || bytes.Contains(out, []byte("private-reference")) {
		t.Fatalf("unexpected sessions JSON: %s (%v)", out, err)
	}

	path := filepath.Join(dir, audit.FileName)
	adapter := auditAdapter{path: path, logger: audit.NewLogger(path)}
	if err := adapter.Record(cli.AuditEvent{Source: "mcp", Action: "exec", SessionID: row.ID, Host: row.Host,
		Summary: "诊断", EnvKeys: []string{"LANG=private-value"}, ExitCode: 3}); err != nil {
		t.Fatal(err)
	}
	out = run("cli", "audit", "--host", row.Host, "--data-dir="+dir)
	var entries []audit.Entry
	if err := json.Unmarshal(out, &entries); err != nil || len(entries) != 1 || entries[0].SessionID != row.ID ||
		entries[0].Source != "mcp" || entries[0].ExitCode != 3 || !slices.Equal(entries[0].EnvKeys, []string{"LANG"}) {
		t.Fatalf("unexpected audit JSON: %s (%v)", out, err)
	}
	if result, err := audit.VerifyChain(path); err != nil || !result.Valid || result.Count != 1 {
		t.Fatalf("audit chain: %+v, %v", result, err)
	}
}

func TestDispatchSubcommandMCPStdio(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	in, send := io.Pipe()
	receive, out := io.Pipe()
	defer send.Close()
	defer receive.Close()
	var stderr bytes.Buffer
	type outcome struct {
		ok   bool
		code int
	}
	done := make(chan outcome, 1)
	go func() {
		ok, code := dispatchSubcommand(ctx, []string{"mcp", "--data-dir", dir, "serve"}, in, out, &stderr)
		_ = out.Close()
		_ = in.Close()
		done <- outcome{ok, code}
	}()
	decoder := json.NewDecoder(receive)
	rpc := func(id int, request string, into any) {
		t.Helper()
		if _, err := io.WriteString(send, request+"\n"); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			JSONRPC string
			ID      int
			Result  json.RawMessage
			Error   json.RawMessage
		}
		if err := decoder.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if reply.JSONRPC != "2.0" || reply.ID != id || len(reply.Error) != 0 {
			t.Fatalf("unexpected JSON-RPC response: %+v", reply)
		}
		if err := json.Unmarshal(reply.Result, into); err != nil {
			t.Fatal(err)
		}
	}
	var init struct {
		ProtocolVersion string
		ServerInfo      struct{ Name, Version string }
	}
	rpc(1, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, &init)
	if init.ProtocolVersion != mcp.ProtocolVersion || init.ServerInfo.Name != "mewossh" || init.ServerInfo.Version != appVersion {
		t.Fatalf("initialize result: %+v", init)
	}
	if _, err := io.WriteString(send, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n"); err != nil {
		t.Fatal(err)
	}
	var list struct{ Tools []struct{ Name string } }
	rpc(2, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, &list)
	if !slices.ContainsFunc(list.Tools, func(tool struct{ Name string }) bool { return tool.Name == "list_audit_log" }) {
		t.Fatalf("tools/list result: %+v", list)
	}
	_ = send.Close()
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatalf("MCP stdout contained extra bytes or a response: %q, %v", extra, err)
	}
	got := <-done
	if !got.ok || got.code != 0 || stderr.Len() != 0 {
		t.Fatalf("MCP shutdown: %+v, stderr=%s", got, &stderr)
	}
}

func TestSplitSubcommandArgsPreservesGUIAndRemoteArguments(t *testing.T) {
	for _, args := range [][]string{{}, {"--local-shell"}, {"--smoke-shot", "cli"}, {"--data-dir", "custom", "--local-shell"}} {
		if mode, _, _, _ := splitSubcommandArgs(args); mode != "" {
			t.Fatalf("GUI args were intercepted: %v", args)
		}
	}
	want := []string{"exec", "session", "--stdin", "--data-dir", "--", "printf", "--data-dir"}
	args := append([]string{"cli", "--data-dir", "custom"}, want...)
	mode, dir, parsed, err := splitSubcommandArgs(args)
	if err != nil || mode != "cli" || dir != "custom" || !slices.Equal(parsed, want) {
		t.Fatalf("headless parse: %q %q %q, %v", mode, dir, parsed, err)
	}
	var stdout, stderr bytes.Buffer
	ok, code := dispatchSubcommand(context.Background(), []string{"mcp", "serve", "--data-dir"}, strings.NewReader(""), &stdout, &stderr)
	if !ok || code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "--data-dir") {
		t.Fatalf("invalid flags: handled=%v code=%d stdout=%q stderr=%q", ok, code, &stdout, &stderr)
	}
}
