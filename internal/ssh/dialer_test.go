package ssh

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
)

func listenLoopback(t *testing.T) *net.TCPListener {
	t.Helper()
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func TestHopAddressKeepsExplicitPort(t *testing.T) {
	if got, err := hopAddress(core.Connection{Host: "::1", Port: 19}); err != nil || got != "[::1]:19" {
		t.Fatalf("explicit SSH port changed: %q (%v)", got, err)
	}
	if got, err := hopAddress(core.Connection{Host: "localhost"}); err != nil || got != "localhost:22" {
		t.Fatalf("default SSH port changed: %q (%v)", got, err)
	}
}

func TestDialChainCancelsAnEstablishedSocketWaitingForSSH(t *testing.T) {
	ln := listenLoopback(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		addr := ln.Addr().(*net.TCPAddr)
		_, err := DialChain(ctx, []ResolvedHop{{
			Conn:     core.Connection{Name: "silent SSH", Host: addr.IP.String(), Port: addr.Port, Username: "fixture", AuthType: core.AuthPassword},
			Password: "fixture-password",
		}}, nil, nil)
		result <- err
	}()
	_ = ln.SetDeadline(time.Now().Add(3 * time.Second))
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	if greeting, err := bufio.NewReader(peer).ReadString('\n'); err != nil || !strings.HasPrefix(greeting, "SSH-2.0-") {
		t.Fatalf("bad SSH greeting %q (%v)", greeting, err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("handshake did not report cancellation: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSH handshake remained blocked after cancellation")
	}
}

func TestHTTPConnectKeepsGreetingAndHonorsCancellation(t *testing.T) {
	for _, complete := range []bool{true, false} {
		name := "read-greeting"
		if !complete {
			name = "cancel-before-headers"
		}
		t.Run(name, func(t *testing.T) {
			ln := listenLoopback(t)
			proxyAddr := ln.Addr().(*net.TCPAddr)
			reqRead := make(chan error, 1)
			const greeting = "SSH-2.0-ProxyFixture\r\n"
			go func() {
				peer, err := ln.Accept()
				if err != nil {
					reqRead <- err
					return
				}
				defer peer.Close()
				_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
				req, err := http.ReadRequest(bufio.NewReader(peer))
				if err == nil && (req.Method != "CONNECT" || req.Host != "example.invalid:19") {
					err = errors.New("proxy received the wrong target")
				}
				if err == nil && complete {
					_, err = io.WriteString(peer, "HTTP/1.1 200 Connection Established\r\n\r\n"+greeting)
				}
				reqRead <- err
				_, _ = io.Copy(io.Discard, peer)
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				conn, err := dialBaseTransport(ctx, "example.invalid:19", &core.ProxyConfig{Protocol: "http", Host: proxyAddr.IP.String(), Port: proxyAddr.Port}, "")
				if err == nil {
					defer conn.Close()
					data := make([]byte, len(greeting))
					_ = conn.SetReadDeadline(time.Now().Add(time.Second))
					_, err = io.ReadFull(conn, data)
					if err == nil && string(data) != greeting {
						err = errors.New("proxy lost buffered greeting bytes")
					}
				}
				result <- err
			}()
			select {
			case err := <-reqRead:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if !complete {
				cancel()
			}
			select {
			case err := <-result:
				if (complete && err != nil) || (!complete && !errors.Is(err, context.Canceled)) {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("proxy negotiation did not finish")
			}
		})
	}
	if _, err := dialBaseTransport(context.Background(), "127.0.0.1:19", &core.ProxyConfig{Protocol: "unsupported", Host: "localhost", Port: 8080}, ""); err == nil || !strings.Contains(err.Error(), "代理协议") {
		t.Fatalf("unsupported proxy unexpectedly tried a direct connection: %v", err)
	}
}
