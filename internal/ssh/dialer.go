package ssh

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"mewossh/internal/core"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/net/proxy"
)

const maxJumpHops = 8

type ResolvedHop struct {
	Conn       core.Connection
	Password   string
	PrivateKey []byte
	Passphrase []byte
	TOTPSeed   string
	Proxy      *core.ProxyConfig
	ProxyPass  string
}

type DialResult struct {
	Client   *gossh.Client
	JumpClients []*gossh.Client
	HandshakeRTT time.Duration
}

func (r *DialResult) CloseAll() error {
	var firstErr error
	if r.Client != nil {
		if err := r.Client.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for i := len(r.JumpClients) - 1; i >= 0; i-- {
		if err := r.JumpClients[i].Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DialChain dials a direct or multi-hop (up to 8 ProxyJump hops) SSH connection with SOCKS5/HTTP proxy and TOTP support.
func DialChain(ctx context.Context, chain []ResolvedHop, verifier *HostKeyVerifier, interactiveFallback func(host, q string, echo bool) (string, error)) (*DialResult, error) {
	if len(chain) == 0 {
		return nil, errors.New("ssh: 连接链为空")
	}
	if len(chain) > maxJumpHops {
		return nil, fmt.Errorf("ssh: 跳板级数超过安全上限 (%d 级)", maxJumpHops)
	}

	start := time.Now()
	var currentClient *gossh.Client
	var jumpClients []*gossh.Client

	cleanup := func() {
		if currentClient != nil {
			_ = currentClient.Close()
		}
		for i := len(jumpClients) - 1; i >= 0; i-- {
			_ = jumpClients[i].Close()
		}
	}

	for idx, hop := range chain {
		addr := net.JoinHostPort(hop.Conn.Host, fmt.Sprintf("%d", max(hop.Conn.Port, 22)))
		cfg, hopCleanup, err := buildClientConfig(ctx, hop, verifier, interactiveFallback)
		if hopCleanup != nil {
			defer hopCleanup()
		}
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("组装 %s 认证参数失败: %w", hop.Conn.Name, err)
		}

		var rawConn net.Conn
		if idx == 0 {
			rawConn, err = dialBaseTransport(ctx, addr, hop.Proxy, hop.ProxyPass)
		} else {
			rawConn, err = dialOverSSHClient(ctx, currentClient, addr)
		}
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("连接 %s (%s) 网络层失败: %w", hop.Conn.Name, addr, err)
		}

		cConn, chans, reqs, err := gossh.NewClientConn(rawConn, addr, cfg)
		if err != nil {
			_ = rawConn.Close()
			cleanup()
			return nil, fmt.Errorf("SSH 握手 %s 失败: %w", hop.Conn.Name, err)
		}
		nextClient := gossh.NewClient(cConn, chans, reqs)
		if currentClient != nil {
			jumpClients = append(jumpClients, currentClient)
		}
		currentClient = nextClient
	}

	rtt := time.Since(start)
	targetHop := chain[len(chain)-1]
	if targetHop.Conn.KeepAliveSec > 0 {
		go runKeepAlive(currentClient, time.Duration(targetHop.Conn.KeepAliveSec)*time.Second)
	}

	return &DialResult{
		Client:       currentClient,
		JumpClients:  jumpClients,
		HandshakeRTT: rtt,
	}, nil
}

func buildClientConfig(ctx context.Context, hop ResolvedHop, verifier *HostKeyVerifier, fallback func(host, q string, echo bool) (string, error)) (*gossh.ClientConfig, func(), error) {
	var methods []gossh.AuthMethod
	var cleanups []func()
	runCleanup := func() {
		for _, fn := range cleanups {
			fn()
		}
	}

	// 1. Private key if provided
	if len(hop.PrivateKey) > 0 {
		signer, _, _, _, err := ParsePrivateKeyAny(hop.PrivateKey, hop.Passphrase)
		if err != nil {
			return nil, nil, fmt.Errorf("解析私钥失败: %w", err)
		}
		methods = append(methods, gossh.PublicKeys(signer))
	}

	// 2. Cross-platform SSH Agent (Windows OpenSSH Named Pipe or Unix SSH_AUTH_SOCK)
	var agentErr error
	if hop.Conn.AuthType == core.AuthAgent {
		agClient, agClose, err := openLocalSSHAgent()
		if err == nil {
			cleanups = append(cleanups, agClose)
			methods = append(methods, gossh.PublicKeysCallback(agClient.Signers))
		} else {
			agentErr = err
		}
	}

	// 3. Password & single-shot TOTP Keyboard-Interactive
	if hop.Password != "" {
		methods = append(methods, gossh.Password(hop.Password))
	}
	if hop.TOTPSeed != "" || hop.Password != "" || (fallback != nil && hop.Conn.AuthType != core.AuthAgent) {
		var fb func(q string, echo bool) (string, error)
		if fallback != nil {
			hostLabel := hop.Conn.Name
			fb = func(q string, echo bool) (string, error) {
				return fallback(hostLabel, q, echo)
			}
		}
		methods = append(methods, gossh.KeyboardInteractive(BuildKeyboardInteractiveContext(ctx, hop.Password, hop.TOTPSeed, hop.Conn.TOTPPromptHint, fb)))
	}

	if len(methods) == 0 {
		if agentErr != nil {
			return nil, nil, agentErr
		}
		return nil, nil, errors.New("未提供可用的密钥、密码或 SSH Agent 凭据")
	}

	var hkCallback gossh.HostKeyCallback
	if verifier != nil {
		hkCallback = verifier.Callback(ctx)
	} else {
		hkCallback = func(hostname string, remote net.Addr, key gossh.PublicKey) error {
			return errors.New("未配置主机指纹校验器")
		}
	}

	cfg := &gossh.ClientConfig{
		User:            hop.Conn.Username,
		Auth:            methods,
		HostKeyCallback: hkCallback,
		Timeout:         15 * time.Second,
	}

	// Explicit per-host legacy device crypto opt-in (R-02 risk mitigation)
	if hop.Conn.AllowLegacyCrypto {
		cfg.Config.SetDefaults()
		cfg.Config.KeyExchanges = append(cfg.Config.KeyExchanges,
			"diffie-hellman-group14-sha1",
			"diffie-hellman-group1-sha1",
		)
		cfg.HostKeyAlgorithms = append(cfg.HostKeyAlgorithms,
			gossh.KeyAlgoED25519,
			gossh.KeyAlgoECDSA256,
			gossh.KeyAlgoRSASHA512,
			gossh.KeyAlgoRSASHA256,
			gossh.KeyAlgoRSA,
		)
	}
	return cfg, runCleanup, nil
}

func dialBaseTransport(ctx context.Context, targetAddr string, prx *core.ProxyConfig, prxPass string) (net.Conn, error) {
	var baseDialer net.Dialer
	baseDialer.Timeout = 12 * time.Second
	if prx == nil || prx.Host == "" {
		return baseDialer.DialContext(ctx, "tcp", targetAddr)
	}

	proxyAddr := net.JoinHostPort(prx.Host, fmt.Sprintf("%d", prx.Port))
	switch prx.Protocol {
	case "socks5", "SOCKS5":
		var auth *proxy.Auth
		if prx.Username != "" {
			auth = &proxy.Auth{User: prx.Username, Password: prxPass}
		}
		sd, err := proxy.SOCKS5("tcp", proxyAddr, auth, &baseDialer)
		if err != nil {
			return nil, err
		}
		if cd, ok := sd.(proxy.ContextDialer); ok {
			return cd.DialContext(ctx, "tcp", targetAddr)
		}
		return sd.Dial("tcp", targetAddr)

	case "http", "HTTP CONNECT":
		conn, err := baseDialer.DialContext(ctx, "tcp", proxyAddr)
		if err != nil {
			return nil, err
		}
		req := &http.Request{
			Method: http.MethodConnect,
			URL:    &url.URL{Opaque: targetAddr},
			Host:   targetAddr,
			Header: make(http.Header),
		}
		if prx.Username != "" {
			cred := base64.StdEncoding.EncodeToString([]byte(prx.Username + ":" + prxPass))
			req.Header.Set("Proxy-Authorization", "Basic "+cred)
		}
		if err := req.Write(conn); err != nil {
			_ = conn.Close()
			return nil, err
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, req)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			_ = conn.Close()
			return nil, fmt.Errorf("HTTP CONNECT 代理返回 %s", resp.Status)
		}
		return conn, nil

	default:
		return baseDialer.DialContext(ctx, "tcp", targetAddr)
	}
}

func dialOverSSHClient(ctx context.Context, client *gossh.Client, addr string) (net.Conn, error) {
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := client.Dial("tcp", addr)
		ch <- res{c, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.c, r.err
	}
}

func runKeepAlive(client *gossh.Client, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
		if err != nil {
			return
		}
	}
}
