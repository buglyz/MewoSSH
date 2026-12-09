package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"mewossh/internal/ai/safety"
	"mewossh/internal/audit"
	"mewossh/internal/cli"
	"mewossh/internal/mcp"
	"mewossh/internal/vault"
)

type auditAdapter struct {
	path   string
	logger *audit.Logger
}

var (
	_ cli.AuditSink   = auditAdapter{}
	_ cli.AuditReader = auditAdapter{}
)

func (a auditAdapter) Record(e cli.AuditEvent) error {
	_, err := a.logger.Append(audit.Entry{
		Source: e.Source, Action: e.Action, SessionID: e.SessionID, Host: e.Host,
		Summary: e.Summary, EnvKeys: e.EnvKeys, StdinBytes: e.StdinBytes, ExitCode: e.ExitCode, Error: e.Error,
	})
	return err
}

func (a auditAdapter) Read(host string, limit int) ([]map[string]any, error) {
	verified, entries, err := audit.VerifyAndQuery(a.path, audit.QueryFilter{Host: host, Limit: limit})
	if err != nil {
		return nil, err
	}
	if !verified.Valid {
		return nil, fmt.Errorf("审计日志第 %d 条校验失败：%s", verified.BrokenAtSeq, verified.Reason)
	}
	clean := func(s string) string {
		s, _ = safety.SanitizeContext(safety.StripANSI(s), false)
		return s
	}
	rows := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		keys := make([]string, len(e.EnvKeys))
		for i, name := range e.EnvKeys {
			keys[i] = clean(name)
		}
		rows = append(rows, map[string]any{
			"seq": e.Seq, "timestamp": e.Timestamp, "source": clean(e.Source), "action": clean(e.Action),
			"session_id": e.SessionID, "host": clean(e.Host), "summary": clean(e.Summary), "env_keys": keys,
			"stdin_bytes": e.StdinBytes, "exit_code": e.ExitCode, "error": clean(e.Error),
			"prev_hash": e.PrevHash, "hash": e.Hash,
		})
	}
	return rows, nil
}

// dispatchSubcommand leaves GUI flags to main when the headless prefix is absent.
func dispatchSubcommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (handled bool, code int) {
	mode, dataDir, subArgs, err := splitSubcommandArgs(args)
	if mode == "" {
		return false, 0
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return true, 2
	}
	if mode == "mcp" && (len(subArgs) != 1 || (subArgs[0] != "serve" && subArgs[0] != "test")) {
		return true, runMCPInstaller(dataDir, subArgs, stdout, stderr)
	}

	dataDir = resolveDataDir(dataDir)
	path := filepath.Join(dataDir, audit.FileName)
	adapter := auditAdapter{path: path, logger: audit.NewLogger(path)}
	opts := cli.ServiceOptions{Audit: adapter, AuditReader: adapter}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if mode == "cli" {
		return true, cli.Run(ctx, dataDir, subArgs, opts, stdout, stderr)
	}
	svc, err := cli.OpenService(ctx, dataDir, opts)
	if err != nil {
		fmt.Fprintln(stderr, "启动 MCP 失败："+vault.SanitizeLogText(err.Error()))
		return true, 1
	}
	defer svc.Close()
	server := mcp.NewServer(svc, appVersion)
	if subArgs[0] == "test" {
		result := server.SelfTest(ctx)
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(result); err != nil {
			fmt.Fprintln(stderr, "输出 MCP 自检结果失败："+vault.SanitizeLogText(err.Error()))
			return true, 1
		}
		if !result.OK {
			return true, 1
		}
		return true, 0
	}
	if err := server.ServeStdio(ctx, stdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, "MCP stdio 失败："+vault.SanitizeLogText(err.Error()))
		return true, 1
	}
	return true, 0
}

const mcpUsage = `用法：mewossh [--data-dir DIR] mcp <命令>
  serve
  clients [--json]
  install <client-id|all>
  uninstall <client-id>
  test
`

func runMCPInstaller(dataDir string, args []string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprint(stderr, mcpUsage)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, vault.SanitizeLogText(err.Error()))
		return 1
	}
	if len(args) == 0 {
		return usage()
	}
	command := args[0]
	var id mcp.ClientID
	switch command {
	case "help", "--help", "-h":
		if len(args) != 1 {
			return usage()
		}
		if _, err := io.WriteString(stdout, mcpUsage); err != nil {
			return fail(err)
		}
		return 0
	case "clients":
		if len(args) != 1 && (len(args) != 2 || args[1] != "--json") {
			return usage()
		}
	case "install", "uninstall":
		if len(args) != 2 {
			return usage()
		}
		id = mcp.ClientID(args[1])
		if (command != "install" || id != "all") && !slices.Contains(mcp.SupportedClients(), id) {
			fmt.Fprintf(stderr, "未知的 MCP 客户端：%s\n", id)
			return usage()
		}
	default:
		return usage()
	}
	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	if dataDir != "" {
		dataDir, err = filepath.Abs(dataDir)
		if err != nil {
			return fail(err)
		}
	}
	target := mcp.InstallTarget{ExecutablePath: exe, DataDir: dataDir}
	if command == "clients" {
		clients := mcp.DetectClients(target)
		if len(args) == 2 {
			if err := json.NewEncoder(stdout).Encode(clients); err != nil {
				return fail(err)
			}
			return 0
		}
		table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(table, "ID\t客户端\t检测到\t状态\t配置路径")
		for _, info := range clients {
			fmt.Fprintf(table, "%s\t%s\t%t\t%s\t%s\n", info.ID, info.Name, info.Detected, info.Status, info.ConfigPath)
		}
		if err := table.Flush(); err != nil {
			return fail(err)
		}
		return 0
	}
	ids := []mcp.ClientID{id}
	if id == "all" {
		ids = nil
		for _, info := range mcp.DetectClients(target) {
			if info.Detected {
				ids = append(ids, info.ID)
			}
		}
		if len(ids) == 0 {
			_, err := fmt.Fprintln(stdout, "未检测到已安装的客户端。可指定客户端 ID 创建配置。")
			if err != nil {
				return fail(err)
			}
			return 0
		}
	}
	code := 0
	for _, id := range ids {
		change := mcp.InstallClient
		if command == "uninstall" {
			change = mcp.UninstallClient
		}
		result, err := change(id, target)
		if err != nil {
			code = fail(fmt.Errorf("%s (%s): %w", id, result.Client.ConfigPath, err))
		} else if _, err = fmt.Fprintf(stdout, "%s\t%s\t%s\n", id, result.Client.Status, result.Client.ConfigPath); err != nil {
			return fail(err)
		}
		if result.BackupPath != "" {
			if _, err := fmt.Fprintf(stdout, "备份：%s\n", result.BackupPath); err != nil {
				return fail(err)
			}
		}
	}
	return code
}

func splitSubcommandArgs(args []string) (mode, dataDir string, subArgs []string, err error) {
	argError := errors.New("--data-dir 需要一个目录")
	isMode := func(arg string) bool { return arg == "cli" || arg == "mcp" }
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if isMode(arg) {
			mode = arg
			break
		}
		flag, value, inline := strings.Cut(arg, "=")
		if flag != "--data-dir" && flag != "-data-dir" {
			return "", "", nil, nil
		}
		if !inline {
			if len(args) == 0 {
				return "", "", nil, nil // The GUI flag parser reports this form.
			}
			value, args = args[0], args[1:]
		}
		dataDir = value
		if value == "" {
			err = argError
		}
	}
	if mode == "" || err != nil {
		return
	}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			subArgs = append(subArgs, arg)
			subArgs = append(subArgs, args...)
			break
		}
		flag, value, inline := strings.Cut(arg, "=")
		if flag == "--data-dir" || flag == "-data-dir" {
			if !inline && len(args) > 0 && !strings.HasPrefix(args[0], "--") {
				value, args = args[0], args[1:]
			}
			if value == "" {
				return mode, "", nil, argError
			}
			dataDir = value
			continue
		}
		subArgs = append(subArgs, arg)
		// These options can take arbitrary text, including "--data-dir".
		if !inline && len(args) > 0 {
			switch flag {
			case "--cwd", "-cwd", "--run-as", "-run-as", "--stdin", "-stdin", "--host", "-host":
				subArgs = append(subArgs, args[0])
				args = args[1:]
			}
		}
	}
	return
}
