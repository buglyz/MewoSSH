package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/vault"
)

const usage = `mewossh cli <命令>

  sessions [--json]
  session <id-or-name> [--json]
  exec <id-or-name> [--cwd DIR] [--timeout SEC] [--max-bytes N] [--sudo] [--run-as USER] [--stdin TEXT] [--json] -- <command...>
  files <id-or-name> <remote-path> [--json]
  read <id-or-name> <remote-path> [--max-lines N] [--max-bytes N]
  upload <id-or-name> <local-file> <remote-dir>
  download <id-or-name> <remote-file> <local-dir>
  audit [--host HOST] [--limit N] [--json]
  help

管道或多条 shell 命令请作为 -- 后的单个参数传入。
`

type arguments struct {
	command, ref, firstPath, secondPath string
	script, cwd, runAs, stdin, host     string
	maxBytes, maxLines, timeout, limit  int
	json, sudo                          bool
}

func parseArgs(args []string) (arguments, error) {
	var cfg arguments
	if len(args) == 0 {
		return cfg, nil
	}
	cfg.command, args = args[0], args[1:]
	var positions int
	switch cfg.command {
	case "help", "--help", "-h":
		if len(args) != 0 {
			return cfg, errors.New("help 无需参数")
		}
		cfg.command = ""
		return cfg, nil
	case "sessions", "audit":
	case "session", "exec":
		positions = 1
	case "files", "read":
		positions = 2
	case "upload", "download":
		positions = 3
	default:
		return cfg, errors.New("未知的 CLI 命令")
	}
	if len(args) < positions {
		return cfg, errors.New("缺少会话或文件路径参数")
	}
	for _, arg := range args[:positions] {
		if arg == "" || strings.HasPrefix(arg, "--") {
			return cfg, errors.New("缺少会话或文件路径参数")
		}
	}
	if positions >= 1 {
		cfg.ref = args[0]
	}
	if positions >= 2 {
		cfg.firstPath = args[1]
	}
	if positions >= 3 {
		cfg.secondPath = args[2]
	}
	args = args[positions:]
	flags := flag.NewFlagSet(cfg.command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	switch cfg.command {
	case "sessions", "session", "exec", "files", "audit":
		flags.BoolVar(&cfg.json, "json", false, "")
	}
	switch cfg.command {
	case "exec":
		separator := slices.Index(args, "--")
		if separator < 0 || separator == len(args)-1 {
			return cfg, errors.New("请在 -- 后提供远端命令")
		}
		words := args[separator+1:]
		if len(words) == 1 {
			cfg.script = words[0]
		} else {
			cfg.script = mewosftp.ShellQuoteJoin(words)
		}
		args = args[:separator]
		flags.StringVar(&cfg.cwd, "cwd", "", "")
		flags.IntVar(&cfg.timeout, "timeout", 0, "")
		flags.IntVar(&cfg.maxBytes, "max-bytes", 0, "")
		flags.BoolVar(&cfg.sudo, "sudo", false, "")
		flags.StringVar(&cfg.runAs, "run-as", "", "")
		flags.StringVar(&cfg.stdin, "stdin", "", "")
	case "read":
		flags.IntVar(&cfg.maxLines, "max-lines", 0, "")
		flags.IntVar(&cfg.maxBytes, "max-bytes", 0, "")
	case "audit":
		flags.StringVar(&cfg.host, "host", "", "")
		flags.IntVar(&cfg.limit, "limit", 0, "")
	}
	if err := flags.Parse(args); err != nil {
		return cfg, err
	}
	if flags.NArg() != 0 {
		return cfg, errors.New("存在多余参数")
	}
	if cfg.command == "exec" && strings.TrimSpace(cfg.script) == "" {
		return cfg, errors.New("请在 -- 后提供远端命令")
	}
	if cfg.timeout < 0 || cfg.maxBytes < 0 || cfg.maxLines < 0 || cfg.limit < 0 {
		return cfg, errors.New("超时和数量上限须为非负整数")
	}
	return cfg, nil
}

// Run dispatches arguments after the binary's "cli" subcommand.
func Run(ctx context.Context, dataDir string, args []string, opts ServiceOptions, stdout, stderr io.Writer) int {
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, vault.SanitizeLogText(err.Error()))
		return code
	}
	cfg, err := parseArgs(args)
	if errors.Is(err, flag.ErrHelp) || err == nil && cfg.command == "" {
		if _, err := io.WriteString(stdout, usage); err != nil {
			return fail(1, err)
		}
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "用法：mewossh cli help")
		return fail(2, err)
	}
	if cfg.command == "audit" {
		rows, err := readAudit(opts.AuditReader, cfg.host, cfg.limit)
		if err != nil {
			return fail(1, err)
		}
		encoder := json.NewEncoder(stdout)
		if !cfg.json {
			encoder.SetIndent("", "  ")
		}
		if err := encoder.Encode(rows); err != nil {
			return fail(1, err)
		}
		return 0
	}
	s, err := OpenService(ctx, dataDir, opts)
	if err != nil {
		return fail(1, err)
	}
	defer s.Close()
	code, err := cfg.run(ctx, s, stdout, stderr)
	if err != nil {
		if code == 0 {
			code = 1
		}
		return fail(code, err)
	}
	return code
}

func (cfg arguments) run(ctx context.Context, s *Service, stdout, stderr io.Writer) (int, error) {
	encoder := json.NewEncoder(stdout)
	switch cfg.command {
	case "sessions", "session":
		var sessions []SafeSession
		if cfg.command == "sessions" {
			list, err := s.ListSessions(ctx, false)
			if err != nil {
				return 1, err
			}
			if cfg.json {
				return 0, encoder.Encode(list)
			}
			sessions = list
		} else {
			session, err := s.GetSession(ctx, cfg.ref, false)
			if err != nil {
				return 1, err
			}
			if cfg.json {
				return 0, encoder.Encode(session)
			}
			sessions = []SafeSession{session}
		}
		table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(table, "ID\t会话\t地址\t用户\t认证")
		for _, session := range sessions {
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", session.ID, session.Name,
				net.JoinHostPort(session.Host, strconv.Itoa(session.Port)), session.Username, session.AuthType)
		}
		return 0, table.Flush()
	case "exec":
		result, err := s.Exec(ctx, ExecRequest{
			Source: "cli", SessionRef: cfg.ref, AllowSavedCreds: true, AllowSudo: cfg.sudo || cfg.runAs != "",
			Command: cfg.script, CWD: cfg.cwd, Stdin: cfg.stdin, Sudo: cfg.sudo, RunAs: cfg.runAs,
			TimeoutSec: cfg.timeout, MaxOutputBytes: cfg.maxBytes,
		})
		if err != nil && result.ExitCode == 0 {
			return 1, err
		}
		if cfg.json {
			return result.ExitCode, errors.Join(err, encoder.Encode(result))
		}
		_, outErr := io.WriteString(stdout, result.Stdout)
		_, errErr := io.WriteString(stderr, result.Stderr)
		if result.Truncated {
			fmt.Fprintln(stderr, "命令输出已按字节上限截断")
		}
		return result.ExitCode, errors.Join(err, outErr, errErr)
	case "files":
		files, err := s.ListRemoteFiles(ctx, FileListRequest{Source: "cli", SessionRef: cfg.ref, AllowSavedCreds: true, RemotePath: cfg.firstPath})
		if err != nil {
			return 1, err
		}
		if cfg.json {
			return 0, encoder.Encode(files)
		}
		table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		for _, file := range files {
			fmt.Fprintf(table, "%s\t%s\t%s\n", file.PermText, file.SizeText, file.Name)
		}
		return 0, table.Flush()
	case "read":
		result, err := s.ReadRemoteTextFile(ctx, ReadFileRequest{
			Source: "cli", SessionRef: cfg.ref, AllowSavedCreds: true, RemotePath: cfg.firstPath,
			MaxLines: cfg.maxLines, MaxBytes: cfg.maxBytes,
		})
		if err != nil {
			return 1, err
		}
		if result.Truncated {
			fmt.Fprintln(stderr, "远端文本已按读取上限截断")
		}
		_, err = io.WriteString(stdout, result.Content)
		return 0, err
	case "upload", "download":
		req := TransferFileRequest{Source: "cli", SessionRef: cfg.ref, AllowSavedCreds: true}
		var result TransferFileResult
		var err error
		if cfg.command == "upload" {
			req.LocalPath, req.RemotePath = cfg.firstPath, cfg.secondPath
			result, err = s.UploadFile(ctx, req)
		} else {
			req.RemotePath, req.LocalPath = cfg.firstPath, cfg.secondPath
			result, err = s.DownloadFile(ctx, req)
		}
		if err != nil {
			return 1, err
		}
		from, to := result.LocalPath, result.RemotePath
		if cfg.command == "download" {
			from, to = to, from
		}
		_, err = fmt.Fprintf(stdout, "%s → %s (%d 字节)\n", from, to, result.Bytes)
		return 0, err
	default:
		return 2, errors.New("未知的 CLI 命令")
	}
}
