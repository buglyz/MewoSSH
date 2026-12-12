package sync

import (
	"net/http"
	"net/url"
	"testing"
)

func TestResolveWindowsProxy(t *testing.T) {
	target, _ := url.Parse("https://ssh.mewoo.us/api/v1/sync/pull")

	for _, tc := range []struct {
		name     string
		target   string
		server   string
		override string
		want     string
	}{
		{
			name:   "single host:port",
			target: "https://ssh.mewoo.us/api/v1/sync/pull",
			server: "127.0.0.1:7890",
			want:   "http://127.0.0.1:7890",
		},
		{
			name:   "per-scheme https",
			target: "https://ssh.mewoo.us/api/v1/sync/pull",
			server: "http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:7892",
			want:   "http://127.0.0.1:7891",
		},
		{
			name:   "per-scheme fallback to http",
			target: "https://ssh.mewoo.us/api/v1/sync/pull",
			server: "http=127.0.0.1:7890",
			want:   "http://127.0.0.1:7890",
		},
		{
			name:   "per-scheme socks only",
			target: "https://ssh.mewoo.us/api/v1/sync/pull",
			server: "socks=127.0.0.1:1080",
			want:   "socks5://127.0.0.1:1080",
		},
		{
			name:     "bypass exact domain",
			target:   "https://ssh.mewoo.us/api/v1/sync/pull",
			server:   "127.0.0.1:7890",
			override: "localhost;*.mewoo.us;<local>",
			want:     "",
		},
		{
			name:     "bypass local short hostname",
			target:   "http://intranet/dav",
			server:   "127.0.0.1:7890",
			override: "<local>",
			want:     "",
		},
		{
			name:     "bypass ip wildcard",
			target:   "http://192.168.1.20:9000/bucket",
			server:   "127.0.0.1:7890",
			override: "127.*;192.168.*;10.*",
			want:     "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.target)
			if err != nil {
				t.Fatal(err)
			}
			got, err := resolveWindowsProxy(u, tc.server, tc.override)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			gotStr := ""
			if got != nil {
				gotStr = got.String()
			}
			if gotStr != tc.want {
				t.Fatalf("resolveWindowsProxy(%q) = %q, want %q", tc.target, gotStr, tc.want)
			}
		})
	}

	// Ensure loopback URLs never route through OS proxy when env is unset.
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("all_proxy", "")
	loopReq, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:12345/api/v1/health", nil)
	if got, err := systemProxyForRequest(loopReq); err != nil || got != nil {
		t.Fatalf("loopback request should bypass proxy: got=%v err=%v", got, err)
	}
	_ = target
}

func TestRemoteClientIsolatesStreamingTransport(t *testing.T) {
	rpc := remoteClient(nil, false)
	sse := remoteClient(nil, true)
	if rpc.Transport == nil || sse.Transport == nil {
		t.Fatal("default remote clients should install dedicated transports")
	}
	if rpc.Transport == sse.Transport {
		t.Fatal("RPC and SSE clients must not share the same HTTP/2 transport pool")
	}
	if rpc.Timeout == 0 || sse.Timeout != 0 {
		t.Fatalf("unexpected timeouts: rpc=%v sse=%v", rpc.Timeout, sse.Timeout)
	}
}
