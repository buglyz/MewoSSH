package tunnel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"mewossh/internal/core"

	gossh "golang.org/x/crypto/ssh"
)

type RuntimeStats struct {
	Active       bool
	ActiveConns  int64
	TotalBytes   int64
	BytesPerSec  int64
	BoundAddr    string
	LastError    string
}

type runningTunnel struct {
	rule       core.PortForwardRule
	listener   net.Listener
	stopCh     chan struct{}
	conns      atomic.Int64
	totalBytes atomic.Int64
	lastBytes  int64
	lastTick   time.Time
	bps        atomic.Int64
	lastErr    string
}

type Manager struct {
	mu      sync.Mutex
	active  map[string]*runningTunnel
	errMemo map[string]string
}

func NewManager() *Manager {
	return &Manager{
		active:  make(map[string]*runningTunnel),
		errMemo: make(map[string]string),
	}
}

func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, rt := range m.active {
		close(rt.stopCh)
		if rt.listener != nil {
			_ = rt.listener.Close()
		}
		delete(m.active, id)
	}
}

func (m *Manager) Stop(ruleID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt, ok := m.active[ruleID]; ok {
		close(rt.stopCh)
		if rt.listener != nil {
			_ = rt.listener.Close()
		}
		delete(m.active, ruleID)
	}
}

func (m *Manager) Start(rule core.PortForwardRule, sshClient *gossh.Client) error {
	if sshClient == nil {
		return errors.New("未关联活跃 SSH 连接")
	}
	m.Stop(rule.ID)

	bindHost := rule.BindAddr
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	bindAddr := net.JoinHostPort(bindHost, fmt.Sprintf("%d", rule.BindPort))

	var ln net.Listener
	var err error

	switch rule.Kind {
	case "L", "D":
		ln, err = net.Listen("tcp", bindAddr)
	case "R":
		ln, err = sshClient.Listen("tcp", bindAddr)
	default:
		err = fmt.Errorf("未知转发类型: %s", rule.Kind)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err != nil {
		m.errMemo[rule.ID] = fmt.Sprintf("端口 :%d 监听失败 (%v)", rule.BindPort, err)
		return err
	}
	delete(m.errMemo, rule.ID)

	rt := &runningTunnel{
		rule:     rule,
		listener: ln,
		stopCh:   make(chan struct{}),
		lastTick: time.Now(),
	}
	m.active[rule.ID] = rt

	go m.acceptLoop(rt, sshClient)
	return nil
}

func (m *Manager) Stats(ruleID string) RuntimeStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt, ok := m.active[ruleID]
	if !ok {
		return RuntimeStats{
			Active:    false,
			LastError: m.errMemo[ruleID],
		}
	}
	now := time.Now()
	curBytes := rt.totalBytes.Load()
	if dt := now.Sub(rt.lastTick).Seconds(); dt >= 0.5 {
		rt.bps.Store(int64(float64(curBytes-rt.lastBytes) / dt))
		rt.lastBytes = curBytes
		rt.lastTick = now
	}
	return RuntimeStats{
		Active:      true,
		ActiveConns: rt.conns.Load(),
		TotalBytes:  curBytes,
		BytesPerSec: rt.bps.Load(),
		BoundAddr:   rt.listener.Addr().String(),
	}
}

func (m *Manager) acceptLoop(rt *runningTunnel, sshClient *gossh.Client) {
	for {
		conn, err := rt.listener.Accept()
		if err != nil {
			select {
			case <-rt.stopCh:
				return
			default:
			}
			return
		}
		rt.conns.Add(1)
		go func(c net.Conn) {
			defer func() {
				_ = c.Close()
				rt.conns.Add(-1)
			}()
			switch rt.rule.Kind {
			case "L":
				target := net.JoinHostPort(rt.rule.TargetHost, fmt.Sprintf("%d", rt.rule.TargetPort))
				up, err := sshClient.Dial("tcp", target)
				if err != nil {
					return
				}
				defer up.Close()
				pipeBidirectional(c, up, &rt.totalBytes)
			case "R":
				target := net.JoinHostPort(rt.rule.TargetHost, fmt.Sprintf("%d", rt.rule.TargetPort))
				up, err := net.DialTimeout("tcp", target, 8*time.Second)
				if err != nil {
					return
				}
				defer up.Close()
				pipeBidirectional(c, up, &rt.totalBytes)
			case "D":
				handleSOCKS5Conn(c, sshClient, &rt.totalBytes)
			}
		}(conn)
	}
}

// Built-in pure-Go RFC 1928 SOCKS5 dynamic port-forwarding handler over SSH.
func handleSOCKS5Conn(clientConn net.Conn, sshClient *gossh.Client, byteCounter *atomic.Int64) {
	_ = clientConn.SetDeadline(time.Now().Add(15 * time.Second))
	var hdr [2]byte
	if _, err := io.ReadFull(clientConn, hdr[:]); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(clientConn, methods); err != nil {
		return
	}
	// Reply: SOCKS5, No Auth (0x00)
	if _, err := clientConn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	var req [4]byte
	if _, err := io.ReadFull(clientConn, req[:]); err != nil || req[0] != 0x05 || req[1] != 0x01 {
		_, _ = clientConn.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}

	var host string
	switch req[3] {
	case 0x01: // IPv4
		var ip [4]byte
		if _, err := io.ReadFull(clientConn, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	case 0x03: // Domain
		var dlen [1]byte
		if _, err := io.ReadFull(clientConn, dlen[:]); err != nil {
			return
		}
		dom := make([]byte, int(dlen[0]))
		if _, err := io.ReadFull(clientConn, dom); err != nil {
			return
		}
		host = string(dom)
	case 0x04: // IPv6
		var ip [16]byte
		if _, err := io.ReadFull(clientConn, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	default:
		return
	}

	var portBuf [2]byte
	if _, err := io.ReadFull(clientConn, portBuf[:]); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(portBuf[:])
	target := net.JoinHostPort(host, fmt.Sprintf("%d", port))

	remoteConn, err := sshClient.Dial("tcp", target)
	if err != nil {
		_, _ = clientConn.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer remoteConn.Close()

	_ = clientConn.SetDeadline(time.Time{})
	if _, err := clientConn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	pipeBidirectional(clientConn, remoteConn, byteCounter)
}

func pipeBidirectional(a, b net.Conn, counter *atomic.Int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	copySide := func(dst, src net.Conn) {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		for {
			nr, err := src.Read(buf)
			if nr > 0 {
				nw, wErr := dst.Write(buf[:nr])
				counter.Add(int64(nw))
				if wErr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}
	go copySide(a, b)
	go copySide(b, a)
	wg.Wait()
}
