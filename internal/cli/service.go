// Package cli supplies the headless operations shared by the CLI and MCP server.
package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"mewossh/internal/ai/safety"
	"mewossh/internal/core"
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/storage"
	"mewossh/internal/vault"

	gossh "golang.org/x/crypto/ssh"
)

const (
	defaultTimeoutSec = 30
	maxTimeoutSec     = 300
	defaultOutput     = 1 << 20
	maxOutput         = 4 << 20
	defaultReadBytes  = 512 << 10
	maxReadBytes      = 2 << 20
	defaultReadLines  = 500
	defaultAuditLimit = 50

	MaxWriteTextBytes = 4 << 20
	maxSearchText     = 256 << 10
	maxSearchSnippet  = 256
)

type AuditEvent struct {
	Source     string   `json:"source"`
	Action     string   `json:"action"`
	SessionID  string   `json:"session_id"`
	Host       string   `json:"host"`
	Summary    string   `json:"summary"`
	EnvKeys    []string `json:"env_keys"`
	StdinBytes int      `json:"stdin_bytes"`
	ExitCode   int      `json:"exit_code"`
	Error      string   `json:"error"`
}

type AuditSink interface {
	Record(ev AuditEvent) error
}

type AuditReader interface {
	// Read returns sanitized rows. MCP visibility is checked using session_id.
	Read(host string, limit int) ([]map[string]any, error)
}

type ServiceOptions struct {
	VaultPassword string
	Audit         AuditSink
	AuditReader   AuditReader
}

type Service struct {
	store       *storage.Store
	vault       *vault.EnvelopeVault
	dataDir     string
	verifier    *mewossh.HostKeyVerifier
	audit       AuditSink
	auditReader AuditReader
}

// OpenService opens the desktop profile and unlocks the existing vault in memory.
func OpenService(ctx context.Context, dataDir string, opts ServiceOptions) (*Service, error) {
	if dataDir == "" {
		return nil, errors.New("请指定 MewoSSH 数据目录")
	}
	st, err := storage.Open(ctx, filepath.Join(dataDir, "mewossh.db"))
	if err != nil {
		return nil, err
	}
	s := &Service{store: st, vault: vault.New(), dataDir: dataDir, audit: opts.Audit, auditReader: opts.AuditReader}
	if err := s.unlockVault(ctx, opts.VaultPassword); err != nil {
		_ = s.Close()
		return nil, err
	}
	s.verifier = mewossh.NewHostKeyVerifier(st, func(_ context.Context, p mewossh.HostKeyPrompt) (mewossh.HostKeyDecision, error) {
		if p.Mismatch {
			return mewossh.HostKeyReject, fmt.Errorf("主机 %s 的 SSH 指纹已变更（旧 %s，新 %s），请先在 GUI 连接一次，核验并保存正确的指纹", p.HostPort, p.OldFingerprint, p.Fingerprint)
		}
		return mewossh.HostKeyReject, fmt.Errorf("主机 %s 的 SSH 指纹尚未受信（%s），请先在 GUI 连接一次，核验并保存指纹", p.HostPort, p.Fingerprint)
	})
	return s, nil
}

func (s *Service) unlockVault(ctx context.Context, password string) error {
	meta, exists, err := s.store.LoadVaultMeta(ctx)
	if err != nil {
		return err
	}
	if !exists {
		meta, err = s.vault.InitDeviceMode(s.dataDir)
		if err != nil {
			return err
		}
		return s.store.SaveVaultMeta(ctx, meta)
	}
	switch meta.Mode {
	case vault.ModeDeviceSilent:
		return s.vault.UnlockWithDevice(meta, s.dataDir)
	case vault.ModeMasterPassword:
		if password == "" {
			password = os.Getenv("MEWOSSH_VAULT_PASSWORD")
		}
		if password == "" {
			return errors.New("凭据保险箱已设置主密码，请通过 MEWOSSH_VAULT_PASSWORD 提供解锁口令")
		}
		return s.vault.UnlockWithPassword(meta, password)
	default:
		return errors.New("凭据保险箱的保护模式无效")
	}
}

// Store gives the MCP server access to the same profile's live preferences.
// The Service owns the store and closes it with Close.
func (s *Service) Store() *storage.Store { return s.store }

func (s *Service) Close() error {
	s.vault.Lock()
	return s.store.Close()
}

type SafeSession struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	GroupName       string          `json:"group_name"`
	Host            string          `json:"host"`
	Port            int             `json:"port"`
	Username        string          `json:"username"`
	AuthType        core.AuthMethod `json:"auth_type"`
	JumpChain       []string        `json:"jump_chain"`
	Tags            []string        `json:"tags"`
	InitialDir      string          `json:"initial_dir"`
	AllowMCP        bool            `json:"allow_mcp"`
	LastConnectedAt int64           `json:"last_connected_at"`
}

func safeSession(c core.Connection) SafeSession {
	return SafeSession{
		ID: c.ID, Name: c.Name, GroupName: c.GroupName, Host: c.Host, Port: c.Port,
		Username: c.Username, AuthType: c.AuthType, JumpChain: c.JumpChain, Tags: c.Tags,
		InitialDir: c.InitialDir, AllowMCP: c.AllowMCP, LastConnectedAt: c.LastConnectedAt,
	}
}

func (s *Service) ListSessions(ctx context.Context, onlyMCP bool) ([]SafeSession, error) {
	connections, err := s.store.ListConnections(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SafeSession, 0, len(connections))
	for _, c := range connections {
		if !onlyMCP || c.AllowMCP {
			out = append(out, safeSession(c))
		}
	}
	return out, nil
}

func (s *Service) ResolveSession(ctx context.Context, ref string, onlyMCP bool) (core.Connection, error) {
	connections, err := s.store.ListConnections(ctx)
	if err != nil {
		return core.Connection{}, err
	}
	c, err := matchSession(connections, ref)
	if err != nil {
		return core.Connection{}, err
	}
	if onlyMCP && !c.AllowMCP {
		return core.Connection{}, errors.New("该会话未开启 MCP 访问")
	}
	return c, nil
}

// GetSession is the response-safe view of ResolveSession.
func (s *Service) GetSession(ctx context.Context, ref string, onlyMCP bool) (SafeSession, error) {
	c, err := s.ResolveSession(ctx, ref, onlyMCP)
	if err != nil {
		return SafeSession{}, err
	}
	return safeSession(c), nil
}

func matchSession(connections []core.Connection, ref string) (core.Connection, error) {
	if strings.TrimSpace(ref) == "" {
		return core.Connection{}, errors.New("请提供会话 ID 或名称")
	}
	for _, c := range connections {
		if c.ID == ref {
			return c, nil
		}
	}
	return matchUnique(connections, func(c core.Connection) bool { return strings.EqualFold(c.Name, ref) })
}

func matchUnique(connections []core.Connection, match func(core.Connection) bool) (core.Connection, error) {
	var found core.Connection
	for _, c := range connections {
		if match(c) {
			if found.ID != "" {
				return core.Connection{}, errors.New("匹配到多个会话，请指定会话 ID")
			}
			found = c
		}
	}
	if found.ID == "" {
		return core.Connection{}, fmt.Errorf("找不到会话: %w", storage.ErrNotFound)
	}
	return found, nil
}

// Resolve and authorize the whole route before touching the vault or network.
func resolveRoute(connections []core.Connection, target core.Connection, onlyMCP bool) ([]core.Connection, error) {
	const maxRoute = 8 // DialChain's limit, including the destination.
	var route []core.Connection
	visiting := make(map[string]bool)
	var expand func(core.Connection, int) error
	expand = func(c core.Connection, depth int) error {
		if onlyMCP && !c.AllowMCP {
			if depth == 0 {
				return errors.New("该会话未开启 MCP 访问")
			}
			return errors.New("跳板会话未开启 MCP 访问")
		}
		if c.ID != "" && visiting[c.ID] {
			return errors.New("检测到循环 ProxyJump 跳板配置")
		}
		if len(route)+depth >= maxRoute {
			return errors.New("SSH 连接链最多支持 8 个节点")
		}
		visiting[c.ID] = true
		defer delete(visiting, c.ID)
		for _, ref := range c.JumpChain {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			hop, err := matchSession(connections, ref)
			if errors.Is(err, storage.ErrNotFound) {
				hop, err = matchUnique(connections, func(saved core.Connection) bool { return strings.EqualFold(saved.Host, ref) })
			}
			if errors.Is(err, storage.ErrNotFound) {
				if onlyMCP {
					return errors.New("MCP 跳板须引用已保存且开启 MCP 访问的会话")
				}
				hop, err = core.ParseQuickConnect(ref)
				if err == nil && (strings.HasPrefix(hop.Host, "conn_") || len(hop.JumpChain) != 0) {
					err = errors.New("跳板地址无效")
				}
			}
			if err != nil {
				return fmt.Errorf("解析跳板配置失败: %w", err)
			}
			if err := expand(hop, depth+1); err != nil {
				return err
			}
		}
		route = append(route, c)
		return nil
	}
	if err := expand(target, 0); err != nil {
		return nil, err
	}
	return route, nil
}

type operation struct {
	AuditEvent
	secrets  []string
	replacer *strings.Replacer
}

func newOperation(source, action, summary string) *operation {
	if source == "" {
		source = "cli"
	}
	return &operation{AuditEvent: AuditEvent{Source: source, Action: action, Summary: summary}}
}

func (op *operation) redact(text string) string {
	if text == "" || len(op.secrets) == 0 {
		return text
	}
	if op.replacer == nil {
		op.replacer = op.secretReplacer(false)
	}
	return op.replacer.Replace(text)
}

func (op *operation) secretReplacer(keepLines bool) *strings.Replacer {
	// Redact longer secrets first when one is a prefix of another.
	slices.SortFunc(op.secrets, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, 2*len(op.secrets))
	for _, secret := range op.secrets {
		marker := "[REDACTED]"
		if keepLines {
			marker += strings.Repeat("\n", strings.Count(secret, "\n"))
		}
		pairs = append(pairs, secret, marker)
	}
	return strings.NewReplacer(pairs...)
}

func (op *operation) safeText(text string) string {
	return vault.SanitizeLogText(op.redact(text))
}

func (s *Service) finishOperation(op *operation, err *error) {
	clean := op.safeText
	if *err != nil {
		original := (*err).Error()
		op.Error = clean(original)
		if original != op.Error {
			*err = errors.New(op.Error)
		}
		if op.ExitCode == 0 {
			op.ExitCode = 1
		}
	}
	if s.audit == nil {
		return
	}
	ev := op.AuditEvent
	ev.Source, ev.SessionID, ev.Host = clean(ev.Source), clean(ev.SessionID), clean(ev.Host)
	for i, key := range ev.EnvKeys {
		ev.EnvKeys[i] = clean(key)
	}
	if recErr := s.audit.Record(ev); recErr != nil {
		if *err == nil {
			*err = errors.New("远端操作已结束，保存审计日志失败")
		} else {
			*err = errors.Join(*err, errors.New("保存审计日志失败"))
		}
	}
}

func (s *Service) planRoute(ctx context.Context, op *operation, ref string, onlyMCP bool) ([]core.Connection, error) {
	connections, err := s.store.ListConnections(ctx)
	if err != nil {
		return nil, err
	}
	target, err := matchSession(connections, ref)
	if err != nil {
		return nil, err
	}
	op.SessionID, op.Host = target.ID, target.Host
	return resolveRoute(connections, target, onlyMCP)
}

func (s *Service) dial(ctx context.Context, op *operation, route []core.Connection, allowSaved bool) (*mewossh.DialResult, func(), string, error) {
	hops := make([]mewossh.ResolvedHop, len(route))
	defer func() {
		for i := range hops {
			clear(hops[i].PrivateKey)
			clear(hops[i].Passphrase)
		}
		clear(hops)
	}()
	if err := s.loadHops(ctx, op, route, hops, allowSaved); err != nil {
		return nil, nil, "", err
	}
	dialed, err := mewossh.DialChain(ctx, hops, s.verifier, nil)
	if err != nil {
		return nil, nil, "", err
	}
	stop := context.AfterFunc(ctx, func() { _ = dialed.CloseAll() })
	cleanup := func() {
		if stop() {
			_ = dialed.CloseAll()
		}
	}
	return dialed, cleanup, hops[len(hops)-1].Password, nil
}

func (s *Service) loadHops(ctx context.Context, op *operation, route []core.Connection, hops []mewossh.ResolvedHop, allowSaved bool) error {
	var keys []core.SSHKeyRecord
	var proxies []core.ProxyConfig
	var err error
	if allowSaved && slices.ContainsFunc(route, func(c core.Connection) bool { return c.KeyID != "" }) {
		keys, err = s.store.ListSSHKeys(ctx)
		if err != nil {
			return err
		}
	}
	if slices.ContainsFunc(route, func(c core.Connection) bool { return c.ProxyID != "" }) {
		proxies, err = s.store.ListProxies(ctx)
		if err != nil {
			return err
		}
	}
	get := func(id string, kind core.SecretKind) ([]byte, error) {
		if id == "" {
			return nil, nil
		}
		value, err := s.store.GetSecret(ctx, s.vault, id, kind)
		if err != nil {
			return nil, fmt.Errorf("读取已保存的 SSH 凭据失败: %w", err)
		}
		if len(value) > 0 {
			secret := string(value)
			op.secrets = append(op.secrets, secret)
			if kind == core.SecretPrivateKey {
				if trimmed := strings.TrimRight(secret, "\r\n"); trimmed != "" && trimmed != secret {
					op.secrets = append(op.secrets, trimmed)
				}
			}
		}
		return value, nil
	}
	getString := func(id string, kind core.SecretKind) (string, error) {
		value, err := get(id, kind)
		defer clear(value)
		return string(value), err
	}
	for i, c := range route {
		hop := &hops[i]
		hop.Conn = c
		if c.ProxyID != "" {
			p := slices.IndexFunc(proxies, func(p core.ProxyConfig) bool { return p.ID == c.ProxyID })
			if p < 0 {
				return errors.New("连接使用的出站代理已移除，请重新选择")
			}
			hop.Proxy = &proxies[p]
			if allowSaved {
				hop.ProxyPass, err = getString(hop.Proxy.PasswordSecretID, core.SecretProxyPassword)
				if err != nil {
					return err
				}
			} else if i == 0 && hop.Proxy.PasswordSecretID != "" {
				return errors.New("出站代理需要已保存凭据，请调整 MCP 授权或更换代理")
			}
		}
		if !allowSaved {
			if c.AuthType != core.AuthAgent {
				return errors.New("当前操作禁止使用已保存凭据，请选择 SSH Agent 会话")
			}
			continue
		}
		if hop.Password, err = getString(c.CredentialSecretID, core.SecretPassword); err != nil {
			return err
		}
		if hop.TOTPSeed, err = getString(c.TOTPSecretID, core.SecretTOTPSeed); err != nil {
			return err
		}
		if c.KeyID != "" {
			k := slices.IndexFunc(keys, func(k core.SSHKeyRecord) bool { return k.ID == c.KeyID })
			if k < 0 {
				return errors.New("连接使用的 SSH 密钥已移除，请重新选择")
			}
			if hop.PrivateKey, err = get(keys[k].PrivateKeySecretID, core.SecretPrivateKey); err != nil {
				return err
			}
			if hop.Passphrase, err = get(keys[k].PassphraseSecretID, core.SecretKeyPassphrase); err != nil {
				return err
			}
		}
	}
	return nil
}

type ExecRequest struct {
	Source          string
	SessionRef      string
	OnlyMCP         bool
	AllowSavedCreds bool
	AllowSudo       bool // Permits supplying the saved password to sudo.
	Command         string
	CWD             string
	Env             map[string]string
	Stdin           string
	Sudo            bool
	RunAs           string
	TimeoutSec      int
	MaxOutputBytes  int
}

type ExecResult struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exit_code"`
	Truncated bool   `json:"truncated"`
}

var envNamePattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)

func (s *Service) Exec(ctx context.Context, req ExecRequest) (result ExecResult, err error) {
	op := newOperation(req.Source, "exec", "执行远端命令")
	op.StdinBytes = len(req.Stdin)
	for key := range req.Env {
		if envNamePattern.MatchString(key) {
			op.EnvKeys = append(op.EnvKeys, key)
		}
	}
	slices.Sort(op.EnvKeys)
	defer s.finishOperation(op, &err)
	if len(op.EnvKeys) != len(req.Env) {
		return result, errors.New("环境变量名须使用字母、数字或下划线，且以字母或下划线开头")
	}
	script, err := commandScript(req, op.EnvKeys)
	if err != nil {
		return result, err
	}
	sudo := req.Sudo || req.RunAs != ""
	if sudo {
		op.Summary = "使用 sudo 执行远端命令"
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(bounded(req.TimeoutSec, defaultTimeoutSec, maxTimeoutSec))*time.Second)
	defer cancel()
	route, err := s.planRoute(ctx, op, req.SessionRef, req.OnlyMCP)
	if err != nil {
		return result, err
	}
	dialed, cleanup, password, err := s.dial(ctx, op, route, req.AllowSavedCreds)
	if err != nil {
		return result, err
	}
	defer cleanup()
	command := "sh -c " + mewosftp.ShellQuotePOSIX(script)
	var stdin io.Reader = strings.NewReader(req.Stdin)
	limit := bounded(req.MaxOutputBytes, defaultOutput, maxOutput)
	capture := outputCapture{remaining: limit}
	stderr := capture.writer(&capture.stderr)
	var sudoStatus *sudoStatusWriter
	if sudo {
		if !req.AllowSudo {
			password = ""
		}
		if strings.ContainsAny(password, "\x00\r\n") {
			return result, errors.New("已保存的口令无法通过 sudo 的单行输入传递")
		}
		marker := "__mewossh_sudo_" + rand.Text() + "__"
		var prefix io.Reader
		command, prefix = sudoCommand(script, req.RunAs, password, marker, len(req.Stdin))
		if prefix != nil {
			stdin = io.MultiReader(prefix, stdin)
		}
		sudoStatus = &sudoStatusWriter{dst: stderr, marker: []byte(marker + "\n")}
		stderr = sudoStatus
	}
	session, err := dialed.Client.NewSession()
	if err != nil {
		return result, contextError(ctx, err)
	}
	defer session.Close()
	session.Stdin, session.Stdout, session.Stderr = stdin, capture.writer(&capture.stdout), stderr
	if err := session.Start(command); err != nil {
		// x/crypto/ssh includes the entire command in a rejected exec error.
		return result, contextError(ctx, errors.New("远端 SSH 服务未启动命令"))
	}
	runErr := session.Wait()
	if sudoStatus != nil {
		sudoStatus.flush()
	}
	result.Stdout = op.redact(capture.stdout.String())
	result.Stderr = op.redact(capture.stderr.String())
	result.Truncated = capture.truncated || len(result.Stdout)+len(result.Stderr) > limit
	if result.Truncated {
		result.Stdout = cutUTF8(result.Stdout, min(len(result.Stdout), limit))
		result.Stderr = cutUTF8(result.Stderr, min(len(result.Stderr), limit-len(result.Stdout)))
	}
	if runErr != nil {
		var exit *gossh.ExitError
		if ctx.Err() != nil || !errors.As(runErr, &exit) {
			return result, contextError(ctx, runErr)
		}
		result.ExitCode = exit.ExitStatus()
		// sudo returns 1 on authorization failure and also forwards the command's status.
		if sudoStatus != nil && !sudoStatus.started && result.ExitCode == 1 {
			result.ExitCode = 126
		}
		op.ExitCode = result.ExitCode
		op.Error = fmt.Sprintf("远端命令退出码 %d", result.ExitCode)
	}
	return result, nil
}

func commandScript(req ExecRequest, keys []string) (string, error) {
	if strings.TrimSpace(req.Command) == "" {
		return "", errors.New("请提供要执行的命令")
	}
	if strings.ContainsRune(req.Command, 0) || strings.ContainsRune(req.CWD, 0) || strings.ContainsRune(req.RunAs, 0) {
		return "", errors.New("命令、工作目录和运行用户须为无 NUL 字节的文本")
	}
	var script strings.Builder
	if req.CWD != "" {
		fmt.Fprintf(&script, "cd -- %s || exit 125\n", mewosftp.ShellQuotePOSIX(req.CWD))
	}
	for _, key := range keys {
		value := req.Env[key]
		if strings.ContainsRune(value, 0) {
			return "", errors.New("环境变量值须为无 NUL 字节的文本")
		}
		fmt.Fprintf(&script, "export %s=%s\n", key, mewosftp.ShellQuotePOSIX(value))
	}
	script.WriteString(req.Command)
	return script.String(), nil
}

func sudoCommand(script, user, password, marker string, stdinBytes int) (string, io.Reader) {
	prefix := "sudo -n"
	var input io.Reader
	if password != "" {
		prefix = "sudo -S -p ''"
		// With a cached ticket or NOPASSWD, sudo can leave the password line unread.
		// Forward only the caller's last N bytes, whether sudo consumed the line or not.
		// POSIX command -p takes tail from the system's standard utility path.
		if stdinBytes == 0 {
			script = "exec sh -c " + mewosftp.ShellQuotePOSIX(script) + " </dev/null"
		} else {
			script = fmt.Sprintf("command -p tail -c %d | sh -c %s", stdinBytes, mewosftp.ShellQuotePOSIX(script))
		}
		input = io.MultiReader(strings.NewReader(password), strings.NewReader("\n"))
	}
	if user != "" {
		prefix += " -u " + mewosftp.ShellQuotePOSIX(user)
	}
	script = "printf '%s\\n' " + marker + " >&2\n" + script
	return prefix + " -- sh -c " + mewosftp.ShellQuotePOSIX(script), input
}

type outputCapture struct {
	mu        sync.Mutex
	stdout    bytes.Buffer
	stderr    bytes.Buffer
	remaining int
	truncated bool
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func (c *outputCapture) writer(dst *bytes.Buffer) io.Writer {
	return writerFunc(func(p []byte) (int, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		n := min(c.remaining, len(p))
		_, _ = dst.Write(p[:n])
		c.remaining -= n
		c.truncated = c.truncated || n != len(p)
		return len(p), nil // Keep draining the SSH channel after reaching the cap.
	})
}

// Strip the sudo startup marker before applying the output budget. Keep only a
// short suffix between writes so a marker split across SSH packets still works.
type sudoStatusWriter struct {
	dst     io.Writer
	marker  []byte
	tail    []byte
	started bool
}

func (w *sudoStatusWriter) Write(p []byte) (int, error) {
	n := len(p)
	if w.started {
		return w.dst.Write(p)
	}
	p = append(w.tail, p...)
	if i := bytes.Index(p, w.marker); i >= 0 {
		w.started = true
		_, _ = w.dst.Write(p[:i])
		_, _ = w.dst.Write(p[i+len(w.marker):])
		w.tail = nil
		return n, nil
	}
	split := max(0, len(p)-len(w.marker)+1)
	_, _ = w.dst.Write(p[:split])
	w.tail = append(w.tail[:0], p[split:]...)
	return n, nil
}

func (w *sudoStatusWriter) flush() {
	_, _ = w.dst.Write(w.tail)
	w.tail = nil
}

type FileListRequest struct {
	Source          string
	SessionRef      string
	OnlyMCP         bool
	AllowSavedCreds bool
	RemotePath      string
}

type ReadFileRequest struct {
	Source          string
	SessionRef      string
	OnlyMCP         bool
	AllowSavedCreds bool
	RemotePath      string
	MaxBytes        int
	MaxLines        int
}

type ReadFileResult struct {
	RemotePath string `json:"remote_path"`
	Content    string `json:"content"`
	Bytes      int    `json:"bytes"`
	Lines      int    `json:"lines"`
	Truncated  bool   `json:"truncated"`
}

// TransferFileRequest uses a source file and a destination directory. For
// uploads LocalPath is the file; for downloads RemotePath is the file.
type TransferFileRequest struct {
	Source          string
	SessionRef      string
	OnlyMCP         bool
	AllowSavedCreds bool
	LocalPath       string
	RemotePath      string
	Overwrite       bool // Download only.
}

type TransferFileResult struct {
	LocalPath  string `json:"local_path"`
	RemotePath string `json:"remote_path"`
	Bytes      int64  `json:"bytes"`
}

func (s *Service) withSFTP(ctx context.Context, op *operation, ref string, onlyMCP, allowSaved bool, preflight func() error, run func(*mewosftp.Service) error) error {
	route, err := s.planRoute(ctx, op, ref, onlyMCP)
	if err != nil {
		return err
	}
	if preflight != nil {
		if err := preflight(); err != nil {
			return err
		}
	}
	dialed, cleanup, _, err := s.dial(ctx, op, route, allowSaved)
	if err != nil {
		return err
	}
	defer cleanup()
	ftp, err := mewosftp.NewService(dialed.Client)
	if err != nil {
		return contextError(ctx, err)
	}
	defer ftp.Close()
	if err := run(ftp); err != nil {
		return contextError(ctx, err)
	}
	return nil
}

func (s *Service) ListRemoteFiles(ctx context.Context, req FileListRequest) (files []mewosftp.FileEntry, err error) {
	op := newOperation(req.Source, "list_remote_files", "列出远端目录")
	defer s.finishOperation(op, &err)
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, nil, func(ftp *mewosftp.Service) error {
		entries, err := ftp.ListRemoteDir(req.RemotePath)
		if err != nil {
			return err
		}
		for i := range entries {
			entries[i].Name = op.redact(entries[i].Name)
			entries[i].FullPath = op.redact(entries[i].FullPath)
		}
		files = entries
		return nil
	})
	return files, err
}

func (s *Service) ReadRemoteTextFile(ctx context.Context, req ReadFileRequest) (result ReadFileResult, err error) {
	op := newOperation(req.Source, "read_remote_text_file", "读取远端文本")
	defer s.finishOperation(op, &err)
	if req.RemotePath == "" {
		return result, errors.New("请提供远端文件路径")
	}
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, nil, func(ftp *mewosftp.Service) error {
		// Reuse the editor's regular-file, UTF-8, symlink and snapshot checks.
		// MaxBytes limits the returned preview; the SFTP snapshot loader caps input at 10 MiB.
		snap, err := ftp.LoadRemoteTextFile(req.RemotePath)
		if err != nil {
			return err
		}
		text := op.redact(snap.Content)
		limit := bounded(req.MaxBytes, defaultReadBytes, maxReadBytes)
		preview := cutUTF8(text, min(len(text), limit))
		maxLines := req.MaxLines
		if maxLines <= 0 {
			maxLines = defaultReadLines
		}
		lines, end := 0, 0
		for end < len(preview) && lines < maxLines {
			if offset := strings.IndexByte(preview[end:], '\n'); offset >= 0 {
				end += offset + 1
			} else {
				end = len(preview)
			}
			lines++
		}
		result = ReadFileResult{
			RemotePath: op.redact(snap.RemotePath), Content: strings.Clone(preview[:end]),
			Bytes: end, Lines: lines, Truncated: end < len(text),
		}
		return nil
	})
	return result, err
}

func (s *Service) UploadFile(ctx context.Context, req TransferFileRequest) (result TransferFileResult, err error) {
	op := newOperation(req.Source, "upload_file", "上传文件")
	defer s.finishOperation(op, &err)
	if req.RemotePath == "" {
		return result, errors.New("请提供远端目录")
	}
	remote := path.Join(req.RemotePath, filepath.Base(req.LocalPath))
	preflight := func() error {
		info, err := os.Stat(req.LocalPath)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return mewosftp.ErrNotRegular
		}
		return nil
	}
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, preflight, func(ftp *mewosftp.Service) error {
		var transferred int64
		if err := ftp.UploadFile(ctx, req.LocalPath, remote, func(done, _ int64) { transferred = done }); err != nil {
			return err
		}
		result = TransferFileResult{LocalPath: op.redact(req.LocalPath), RemotePath: op.redact(remote), Bytes: transferred}
		return nil
	})
	return result, err
}

func (s *Service) DownloadFile(ctx context.Context, req TransferFileRequest) (result TransferFileResult, err error) {
	op := newOperation(req.Source, "download_file", "下载文件")
	defer s.finishOperation(op, &err)
	base := path.Base(req.RemotePath)
	if base == "." || !filepath.IsLocal(base) || filepath.Base(base) != base {
		return result, errors.New("远端文件名无效")
	}
	local := filepath.Join(req.LocalPath, base)
	preflight := func() error {
		dir, err := os.Stat(req.LocalPath)
		if err != nil {
			return err
		}
		if !dir.IsDir() {
			return errors.New("请选择已存在的本地目录")
		}
		if info, err := os.Lstat(local); err == nil {
			if !req.Overwrite {
				return fmt.Errorf("本地目标已存在: %w", os.ErrExist)
			}
			if !info.Mode().IsRegular() {
				return mewosftp.ErrNotRegular
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, preflight, func(ftp *mewosftp.Service) error {
		// Isolate SFTP's .mewopart path from existing local files and downloads.
		stage, err := os.MkdirTemp(req.LocalPath, ".mewossh-download-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
		staged := filepath.Join(stage, "download")
		var transferred int64
		if _, err := ftp.DownloadFileOpts(ctx, req.RemotePath, staged, mewosftp.TransferOptions{}, func(done, _ int64) { transferred = done }); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if req.Overwrite {
			err = os.Rename(staged, local)
		} else {
			// Link commits the complete file without replacing any concurrent creator.
			if err = os.Link(staged, local); errors.Is(err, os.ErrExist) {
				return fmt.Errorf("本地目标已存在: %w", err)
			}
		}
		if err != nil {
			return err
		}
		result = TransferFileResult{LocalPath: op.redact(local), RemotePath: op.redact(req.RemotePath), Bytes: transferred}
		return nil
	})
	return result, err
}

type WriteFileRequest struct {
	Source          string `json:"-"`
	SessionRef      string `json:"session"`
	OnlyMCP         bool   `json:"-"`
	AllowSavedCreds bool   `json:"-"`
	RemotePath      string `json:"remote_path"`
	Content         string `json:"content"`
	CreateDirs      bool   `json:"create_dirs"`
	Overwrite       bool   `json:"overwrite"`
}

type WriteFileResult struct {
	RemotePath string `json:"remote_path"`
	Bytes      int    `json:"bytes"`
	Created    bool   `json:"created"`
}

func validateRemotePath(p string) error {
	if p == "" || strings.IndexByte(p, 0) >= 0 {
		return errors.New("请提供有效的远端路径")
	}
	return nil
}

func (s *Service) WriteRemoteTextFile(ctx context.Context, req WriteFileRequest) (result WriteFileResult, err error) {
	op := newOperation(req.Source, "write_remote_text_file", "写入远端文本")
	defer s.finishOperation(op, &err)
	if err := validateRemotePath(req.RemotePath); err != nil {
		return result, err
	}
	if len(req.Content) > MaxWriteTextBytes || !utf8.ValidString(req.Content) {
		return result, errors.New("请提供不超过 4 MiB 的 UTF-8 文本")
	}
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, nil, func(ftp *mewosftp.Service) error {
		if req.CreateDirs {
			if err := ftp.MkdirAllRemote(path.Dir(req.RemotePath)); err != nil {
				return err
			}
		}
		created, err := ftp.WriteRemoteBytes(req.RemotePath, []byte(req.Content), req.Overwrite)
		if errors.Is(err, os.ErrExist) && !req.Overwrite {
			return fmt.Errorf("远端文件已存在: %w", os.ErrExist)
		}
		if err == nil {
			result = WriteFileResult{RemotePath: op.safeText(req.RemotePath), Bytes: len(req.Content), Created: created}
		}
		return err
	})
	return result, err
}

type StatPathRequest struct {
	Source          string `json:"-"`
	SessionRef      string `json:"session"`
	OnlyMCP         bool   `json:"-"`
	AllowSavedCreds bool   `json:"-"`
	RemotePath      string `json:"remote_path"`
}

type StatPathResult struct {
	RemotePath string `json:"remote_path"`
	Name       string `json:"name"`
	Mode       string `json:"mode"`
	ModTime    string `json:"mod_time"`
	Size       int64  `json:"size"`
	IsDir      bool   `json:"is_dir"`
}

func (s *Service) StatRemotePath(ctx context.Context, req StatPathRequest) (result StatPathResult, err error) {
	op := newOperation(req.Source, "stat_remote_path", "读取远端路径属性")
	defer s.finishOperation(op, &err)
	if err := validateRemotePath(req.RemotePath); err != nil {
		return result, err
	}
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, nil, func(ftp *mewosftp.Service) error {
		info, err := ftp.StatRemote(req.RemotePath)
		if err == nil {
			result = StatPathResult{
				RemotePath: op.safeText(req.RemotePath), Name: op.safeText(info.Name()), Mode: info.Mode().String(),
				ModTime: info.ModTime().UTC().Format(time.RFC3339), Size: info.Size(), IsDir: info.IsDir(),
			}
		}
		return err
	})
	return result, err
}

type MkdirRequest struct {
	Source          string `json:"-"`
	SessionRef      string `json:"session"`
	OnlyMCP         bool   `json:"-"`
	AllowSavedCreds bool   `json:"-"`
	RemotePath      string `json:"remote_path"`
	Parents         bool   `json:"parents"`
}

type MkdirResult struct {
	RemotePath string `json:"remote_path"`
	Created    bool   `json:"created"`
}

func (s *Service) MkdirRemote(ctx context.Context, req MkdirRequest) (result MkdirResult, err error) {
	op := newOperation(req.Source, "mkdir_remote", "创建远端目录")
	defer s.finishOperation(op, &err)
	if err := validateRemotePath(req.RemotePath); err != nil {
		return result, err
	}
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, nil, func(ftp *mewosftp.Service) error {
		info, err := ftp.StatRemote(req.RemotePath)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("远端路径已存在且非目录: %w", os.ErrExist)
			}
			result = MkdirResult{RemotePath: op.safeText(req.RemotePath)}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if req.Parents {
			err = ftp.MkdirAllRemote(req.RemotePath)
		} else {
			err = ftp.MkdirRemote(req.RemotePath)
		}
		if err == nil {
			result = MkdirResult{RemotePath: op.safeText(req.RemotePath), Created: true}
		}
		return err
	})
	return result, err
}

type RenamePathRequest struct {
	Source          string `json:"-"`
	SessionRef      string `json:"session"`
	OnlyMCP         bool   `json:"-"`
	AllowSavedCreds bool   `json:"-"`
	OldPath         string `json:"old_path"`
	NewPath         string `json:"new_path"`
}

type RenamePathResult struct {
	OldPath string `json:"old_path"`
	NewPath string `json:"new_path"`
}

func (s *Service) RenameRemotePath(ctx context.Context, req RenamePathRequest) (result RenamePathResult, err error) {
	op := newOperation(req.Source, "rename_remote_path", "重命名远端路径")
	defer s.finishOperation(op, &err)
	for _, p := range []string{req.OldPath, req.NewPath} {
		if err := validateRemotePath(p); err != nil {
			return result, err
		}
	}
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, nil, func(ftp *mewosftp.Service) error {
		if err := ftp.RenameRemote(req.OldPath, req.NewPath); err != nil {
			return err
		}
		result = RenamePathResult{OldPath: op.safeText(req.OldPath), NewPath: op.safeText(req.NewPath)}
		return nil
	})
	return result, err
}

type DeletePathRequest struct {
	Source          string `json:"-"`
	SessionRef      string `json:"session"`
	OnlyMCP         bool   `json:"-"`
	AllowSavedCreds bool   `json:"-"`
	RemotePath      string `json:"remote_path"`
	Recursive       bool   `json:"recursive"`
}

type DeletePathResult struct {
	RemotePath string `json:"remote_path"`
	Deleted    bool   `json:"deleted"`
}

func protectedDeletePath(p string) bool {
	p = path.Clean(strings.ReplaceAll(p, "\\", "/"))
	switch p {
	case "/", ".", "..", "~", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64",
		"/var", "/root", "/home", "/boot", "/dev", "/proc", "/sys", "/opt", "/srv", "/tmp":
		return true
	}
	// Windows SFTP servers can represent a drive root as C:/ or /C:/.
	p = strings.Trim(p, "/")
	return len(p) == 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))
}

func (s *Service) DeleteRemotePath(ctx context.Context, req DeletePathRequest) (result DeletePathResult, err error) {
	op := newOperation(req.Source, "delete_remote_path", "删除远端路径")
	defer s.finishOperation(op, &err)
	if err := validateRemotePath(req.RemotePath); err != nil {
		return result, err
	}
	remote := path.Clean(req.RemotePath)
	refusal := errors.New("拒绝删除远端根路径或受保护的系统目录")
	if protectedDeletePath(remote) {
		return result, refusal
	}
	if strings.ContainsRune(remote, '\\') {
		return result, errors.New("删除远端路径时请使用 / 作为路径分隔符")
	}
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, nil, func(ftp *mewosftp.Service) error {
		// Check relative paths and aliases against the server's working directory.
		// Resolve only the parent: deleting a terminal symlink removes the link.
		parent, err := ftp.RealPathRemote(path.Dir(remote))
		if err != nil {
			return err
		}
		canonical := path.Join(parent, path.Base(remote))
		if protectedDeletePath(canonical) {
			return refusal
		}
		if req.Recursive {
			err = ftp.RemoveRemoteRecursive(canonical)
		} else {
			err = ftp.RemoveRemote(canonical)
		}
		if err == nil {
			result = DeletePathResult{RemotePath: op.safeText(remote), Deleted: true}
		}
		return err
	})
	return result, err
}

type SearchRemoteFilesRequest struct {
	Source          string `json:"-"`
	SessionRef      string `json:"session"`
	OnlyMCP         bool   `json:"-"`
	AllowSavedCreds bool   `json:"-"`
	RemotePath      string `json:"remote_path"`
	NamePattern     string `json:"name_pattern"`
	ContentQuery    string `json:"content_query"`
	MaxDepth        int    `json:"max_depth"`
	MaxResults      int    `json:"max_results"`
	CaseSensitive   bool   `json:"case_sensitive"`
}

type RemoteSearchMatch struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	Line    int    `json:"line,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

type SearchRemoteFilesResult struct {
	Root      string              `json:"root"`
	Matches   []RemoteSearchMatch `json:"matches"`
	Truncated bool                `json:"truncated"`
}

func (s *Service) SearchRemoteFiles(ctx context.Context, req SearchRemoteFilesRequest) (result SearchRemoteFilesResult, err error) {
	op := newOperation(req.Source, "search_remote_files", "搜索远端文件")
	defer s.finishOperation(op, &err)
	if err := validateRemotePath(req.RemotePath); err != nil {
		return result, err
	}
	if req.MaxDepth < 0 || req.MaxResults < 0 {
		return result, errors.New("搜索深度和结果上限须为非负整数")
	}
	fold := func(value string) string {
		if req.CaseSensitive {
			return value
		}
		return strings.ToLower(value)
	}
	pattern, query := fold(req.NamePattern), fold(req.ContentQuery)
	glob := strings.ContainsAny(pattern, "*?[\\")
	if glob {
		if _, err := path.Match(pattern, ""); err != nil {
			return result, errors.New("文件名通配模式无效")
		}
	}
	nameMatches := func(name string) bool {
		name = fold(name)
		if glob {
			matched, _ := path.Match(pattern, name)
			return matched
		}
		return strings.Contains(name, pattern)
	}
	maxDepth, maxResults := bounded(req.MaxDepth, 4, 8), bounded(req.MaxResults, 100, 500)
	ctx, cancel := context.WithTimeout(ctx, defaultTimeoutSec*time.Second)
	defer cancel()
	err = s.withSFTP(ctx, op, req.SessionRef, req.OnlyMCP, req.AllowSavedCreds, nil, func(ftp *mewosftp.Service) error {
		root := path.Clean(req.RemotePath)
		info, err := ftp.LstatRemote(root)
		if err != nil {
			return err
		}
		result = SearchRemoteFilesResult{Root: op.safeText(root), Matches: []RemoteSearchMatch{}}
		redactLines := op.secretReplacer(true)
		full := false
		var visit func(string, os.FileInfo, int) error
		visit = func(remote string, info os.FileInfo, depth int) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := op.safeText(info.Name())
			if (depth > 0 || !info.IsDir()) && nameMatches(name) {
				match := RemoteSearchMatch{
					Path: op.safeText(remote), Name: name, IsDir: info.IsDir(), Size: info.Size(),
				}
				if query != "" && info.Mode().IsRegular() && info.Size() <= maxSearchText {
					text, err := ftp.ReadSmallRemoteText(remote, maxSearchText)
					switch {
					case err == nil:
						visible := vault.SanitizeLogText(redactLines.Replace(text))
						folded := fold(visible)
						if index := strings.Index(folded, query); index >= 0 {
							match.Line, match.Snippet = searchSnippet(visible, folded[:index])
						}
					case errors.Is(err, mewosftp.ErrNotRegular), errors.Is(err, mewosftp.ErrBinaryFile),
						errors.Is(err, mewosftp.ErrFileTooLarge), errors.Is(err, os.ErrNotExist):
						// The file is not searchable text, or vanished after listing.
					default:
						return err
					}
				}
				if query == "" || match.Line > 0 {
					if len(result.Matches) == maxResults {
						full, result.Truncated = true, true
						return nil
					}
					result.Matches = append(result.Matches, match)
				}
			}
			if !info.IsDir() {
				return nil
			}
			if depth == maxDepth {
				result.Truncated = true
				return nil
			}
			children, err := ftp.ReadRemoteDir(ctx, remote)
			if err != nil {
				return err
			}
			slices.SortFunc(children, func(a, b os.FileInfo) int { return strings.Compare(a.Name(), b.Name()) })
			for _, child := range children {
				name := child.Name()
				if name == "." || name == ".." || path.Base(name) != name || validateRemotePath(name) != nil {
					continue
				}
				if err := visit(path.Join(remote, name), child, depth+1); err != nil || full {
					return err
				}
			}
			return nil
		}
		return visit(root, info, 0)
	})
	return result, err
}

func searchSnippet(text, prefix string) (int, string) {
	line := strings.Count(prefix, "\n") + 1
	column := utf8.RuneCountInString(prefix[strings.LastIndexByte(prefix, '\n')+1:])
	n := 0
	for snippet := range strings.Lines(text) {
		n++
		if n == line {
			snippet = strings.TrimRight(snippet, "\r\n")
			clean, _ := safety.SanitizeContext(snippet, false)
			start := 0
			// Keep some context even if the match is far into a long line.
			if cutoff := column - maxSearchSnippet/8; cutoff > 0 && len(clean) > maxSearchSnippet {
				for offset := range clean {
					if cutoff == 0 {
						start = offset
						break
					}
					cutoff--
				}
			}
			return line, cutUTF8(clean[start:], min(maxSearchSnippet, len(clean)-start))
		}
	}
	return line, ""
}

type TestConnectionRequest struct {
	Source          string `json:"-"`
	SessionRef      string `json:"session"`
	OnlyMCP         bool   `json:"-"`
	AllowSavedCreds bool   `json:"-"`
}

type TestConnectionResult struct {
	SessionID     string `json:"session_id"`
	Name          string `json:"name"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Reachable     bool   `json:"reachable"`
	LatencyMs     int64  `json:"latency_ms"`
	ServerVersion string `json:"server_version"`
}

func (s *Service) TestConnection(ctx context.Context, req TestConnectionRequest) (result TestConnectionResult, err error) {
	op := newOperation(req.Source, "test_connection", "测试 SSH 连接")
	defer s.finishOperation(op, &err)
	ctx, cancel := context.WithTimeout(ctx, defaultTimeoutSec*time.Second)
	defer cancel()
	route, err := s.planRoute(ctx, op, req.SessionRef, req.OnlyMCP)
	if err != nil {
		return result, err
	}
	start := time.Now()
	dialed, cleanup, _, err := s.dial(ctx, op, route, req.AllowSavedCreds)
	target := route[len(route)-1]
	result = TestConnectionResult{
		SessionID: op.safeText(target.ID), Name: op.safeText(target.Name), Host: op.safeText(target.Host),
		Port: target.Port, Reachable: err == nil, LatencyMs: time.Since(start).Milliseconds(),
	}
	if err != nil {
		return result, contextError(ctx, err)
	}
	defer cleanup()
	result.ServerVersion = op.safeText(string(dialed.Client.ServerVersion()))
	return result, nil
}

type HostMetricsRequest struct {
	Source          string `json:"-"`
	SessionRef      string `json:"session"`
	OnlyMCP         bool   `json:"-"`
	AllowSavedCreds bool   `json:"-"`
	IncludeDetail   bool   `json:"include_detail"`
}

type HostMetricsResult struct {
	SessionID string                     `json:"session_id"`
	Host      string                     `json:"host"`
	Metrics   core.HostMetricsSnapshot   `json:"metrics"`
	Detail    *core.ServerDetailSnapshot `json:"detail,omitempty"`
}

func (s *Service) GetHostMetrics(ctx context.Context, req HostMetricsRequest) (result HostMetricsResult, err error) {
	op := newOperation(req.Source, "get_host_metrics", "采集远端主机指标")
	defer s.finishOperation(op, &err)
	ctx, cancel := context.WithTimeout(ctx, defaultTimeoutSec*time.Second)
	defer cancel()
	route, err := s.planRoute(ctx, op, req.SessionRef, req.OnlyMCP)
	if err != nil {
		return result, err
	}
	dialed, cleanup, _, err := s.dial(ctx, op, route, req.AllowSavedCreds)
	if err != nil {
		return result, contextError(ctx, err)
	}
	defer cleanup()
	metrics, err := monitor.CollectOnce(ctx, dialed.Client, nil)
	if err != nil {
		return result, contextError(ctx, err)
	}
	result = HostMetricsResult{SessionID: op.SessionID, Host: op.Host, Metrics: metrics}
	if req.IncludeDetail {
		if detail, detailErr := monitor.CollectServerDetail(ctx, dialed.Client); detailErr == nil {
			result.Detail = &detail
		}
	}
	redactMetricStrings(reflect.ValueOf(&result).Elem(), op.safeText)
	return result, nil
}

// Telemetry has nested process names, service names, and other remote text.
// Walk the snapshot's exported strings without touching numeric measurements.
func redactMetricStrings(v reflect.Value, redact func(string) string) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			redactMetricStrings(v.Elem(), redact)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			redactMetricStrings(v.Field(i), redact)
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			redactMetricStrings(v.Index(i), redact)
		}
	case reflect.String:
		if v.CanSet() {
			v.SetString(redact(v.String()))
		}
	}
}

// SafePortForward includes saved rule metadata, without credentials or runtime state.
type SafePortForward struct {
	ID           string `json:"id"`
	ConnectionID string `json:"connection_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	BindAddr     string `json:"bind_addr"`
	BindPort     int    `json:"bind_port"`
	TargetHost   string `json:"target_host"`
	TargetPort   int    `json:"target_port"`
	AutoStart    bool   `json:"auto_start"`
	Standalone   bool   `json:"standalone"`
}

func (s *Service) ListPortForwards(ctx context.Context, sessionRef string, onlyMCP bool) (out []SafePortForward, err error) {
	source := "cli"
	if onlyMCP {
		source = "mcp"
	}
	op := newOperation(source, "list_port_forwards", "读取已保存的端口转发")
	defer s.finishOperation(op, &err)
	if sessionRef != "" {
		session, err := s.ResolveSession(ctx, sessionRef, onlyMCP)
		if err != nil {
			return nil, err
		}
		op.SessionID, op.Host = session.ID, session.Host
	}
	allowed := map[string]bool{}
	if onlyMCP && op.SessionID == "" {
		sessions, err := s.ListSessions(ctx, true)
		if err != nil {
			return nil, err
		}
		for _, session := range sessions {
			allowed[session.ID] = true
		}
	}
	rules, err := s.store.ListPortForwards(ctx)
	if err != nil {
		return nil, err
	}
	out = make([]SafePortForward, 0, len(rules))
	for _, rule := range rules {
		if op.SessionID != "" && rule.ConnectionID != op.SessionID || onlyMCP && op.SessionID == "" && !allowed[rule.ConnectionID] {
			continue
		}
		out = append(out, SafePortForward{
			ID: rule.ID, ConnectionID: rule.ConnectionID, Name: op.safeText(rule.Name), Kind: rule.Kind,
			BindAddr: op.safeText(rule.BindAddr), BindPort: rule.BindPort, TargetHost: op.safeText(rule.TargetHost),
			TargetPort: rule.TargetPort, AutoStart: rule.AutoStart, Standalone: rule.Standalone,
		})
	}
	return out, nil
}

type SafeSnippet struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Command        string `json:"command"`
	Category       string `json:"category"`
	RequireConfirm bool   `json:"require_confirm"`
	Favorite       bool   `json:"favorite"`
}

func (s *Service) ListSnippets(ctx context.Context, query string) (out []SafeSnippet, err error) {
	op := newOperation("mcp", "list_snippets", "读取已保存的运维片段")
	defer s.finishOperation(op, &err)
	snippets, err := s.store.ListSnippets(ctx)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(query)
	clean := func(text string) string {
		text, _ = safety.SanitizeContext(safety.StripANSI(text), false)
		return text
	}
	out = make([]SafeSnippet, 0, len(snippets))
	for _, snippet := range snippets {
		item := SafeSnippet{
			ID: snippet.ID, Title: clean(snippet.Title), Command: clean(snippet.Template), Category: clean(snippet.Category),
			RequireConfirm: snippet.RequireConfirm, Favorite: snippet.Favorite,
		}
		if strings.Contains(strings.ToLower(item.Title), query) || strings.Contains(strings.ToLower(item.Command), query) ||
			strings.Contains(strings.ToLower(item.Category), query) {
			out = append(out, item)
		}
	}
	return out, nil
}

func (s *Service) ReadAuditLog(ctx context.Context, host string, limit int, onlyMCP bool) ([]map[string]any, error) {
	var allowed map[string]bool
	if onlyMCP {
		sessions, err := s.ListSessions(ctx, true)
		if err != nil {
			return nil, err
		}
		allowed = make(map[string]bool, len(sessions))
		for _, session := range sessions {
			allowed[session.ID] = true
		}
	}
	rows, err := readAudit(s.auditReader, host, limit)
	if err != nil || !onlyMCP {
		return rows, err
	}
	visible := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if id, ok := row["session_id"].(string); ok && allowed[id] {
			visible = append(visible, row)
		}
	}
	return visible, nil
}

func readAudit(reader AuditReader, host string, limit int) ([]map[string]any, error) {
	if reader == nil {
		return nil, errors.New("尚未配置审计日志读取器")
	}
	if limit <= 0 {
		limit = defaultAuditLimit
	}
	rows, err := reader.Read(host, limit)
	if err != nil {
		return nil, errors.New("读取审计日志失败")
	}
	if rows == nil {
		return []map[string]any{}, nil
	}
	return rows, nil
}

func bounded(value, fallback, ceiling int) int {
	if value <= 0 {
		return fallback
	}
	return min(value, ceiling)
}

func cutUTF8(s string, n int) string {
	s = s[:n]
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

func contextError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
