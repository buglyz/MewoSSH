package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mewossh/internal/core"
)

type routeTransport func(*http.Request) (*http.Response, error)

func (f routeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func routeFixture(t *testing.T, handler http.HandlerFunc) *http.Client {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	target, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: routeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || (r.URL.Host != "ipwho.is" && r.URL.Host != "ipinfo.io") {
			t.Errorf("unexpected lookup endpoint %s", r.URL)
			return nil, fmt.Errorf("unexpected route endpoint")
		}
		req := r.Clone(r.Context())
		req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
		req.Header.Set("X-Fixture-Origin", r.URL.Host)
		return s.Client().Transport.RoundTrip(req)
	})}
}

func TestLookupIPRoutePrivateSkip(t *testing.T) {
	client := &http.Client{Transport: routeTransport(func(r *http.Request) (*http.Response, error) {
		t.Errorf("private address reached network: %s", r.URL)
		return nil, fmt.Errorf("unexpected route request")
	})}
	for _, tc := range []struct{ ip, peer, version, summary string }{
		{"10.1.2.3:22", "10.1.2.3", "IPv4", "内网直连 · 局域网"},
		{"172.17.0.4", "172.17.0.4", "IPv4", "内网直连 · 局域网"},
		{"::ffff:192.168.1.2", "192.168.1.2", "IPv4", "内网直连 · 局域网"},
		{"fdfe::5", "fdfe::5", "IPv6", "内网直连 · 局域网"},
		{"[::1]:2222", "::1", "IPv6", "本机回环"},
		{"127.0.0.1", "127.0.0.1", "IPv4", "本机回环"},
		{"fe80::1%eth0", "fe80::1", "IPv6", "内网直连 · 链路本地"},
		{"169.254.1.1", "169.254.1.1", "IPv4", "内网直连 · 链路本地"},
		{"100.127.255.1", "100.127.255.1", "IPv4", "内网地址 · CGNAT"},
		{"203.0.113.1", "203.0.113.1", "IPv4", "非公网地址"},
		{"[::1", "", "", ""},
		{"example.test", "", "", ""},
	} {
		got := LookupIPRoute(t.Context(), tc.ip, client)
		if got.PeerIP != tc.peer || got.IPVersion != tc.version || got.LineSummary != tc.summary ||
			got.PublicIP != "" || got.LookupPending || got.LookupNote == "" {
			t.Errorf("%s = %+v", tc.ip, got)
		}
	}
}

func TestLookupIPRouteCacheAndFallback(t *testing.T) {
	const ip4, ip6 = "146.235.231.50", "2606:4700::1111"
	t.Cleanup(func() {
		ipRouteCache.Delete(netip.MustParseAddr(ip4))
		ipRouteCache.Delete(netip.MustParseAddr(ip6))
	})
	var calls atomic.Int32
	client := routeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.Header.Get("X-Fixture-Origin") + r.URL.Path {
		case "ipwho.is/" + ip4:
			_, _ = fmt.Fprint(w, `{"success":true,"city":"San Jose","country":"United States","connection":{"asn":31898,"isp":"Oracle Corporation","org":"Oracle Cloud"}}`)
		case "ipwho.is/" + ip6:
			_, _ = fmt.Fprint(w, `{"success":false,"message":"unavailable"}`)
		case "ipinfo.io/" + ip6 + "/json":
			_, _ = fmt.Fprint(w, `{"ip":"2606:4700::1111","city":"Sydney","country":"AU","org":"AS13335 Cloudflare, Inc."}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Header.Get("X-Fixture-Origin"), r.URL.Path)
			http.NotFound(w, r)
		}
	})
	first := LookupIPRoute(t.Context(), ip4, client)
	if first.PeerIP != ip4 || first.PublicIP != ip4 || first.IPVersion != "IPv4" || first.ASN != "AS31898" ||
		first.ISP != "Oracle Corporation" || first.Location != "San Jose, United States" ||
		first.LineSummary != "AS31898 · Oracle Cloud · San Jose, United States" || first.LookupNote != "" {
		t.Fatalf("IPv4 route = %+v", first)
	}
	if got := LookupIPRoute(t.Context(), "::ffff:"+ip4, client); got != first || calls.Load() != 1 {
		t.Fatalf("cache hit = %+v, requests = %d", got, calls.Load())
	}
	fallback := LookupIPRoute(t.Context(), "[2606:4700:0:0:0:0:0:1111]:22", client)
	if fallback.PublicIP != ip6 || fallback.IPVersion != "IPv6" || fallback.ISP != "Cloudflare, Inc." ||
		fallback.LineSummary != "AS13335 · Cloudflare · Sydney, AU" || calls.Load() != 3 {
		t.Fatalf("IPv6 fallback = %+v, requests = %d", fallback, calls.Load())
	}
	ipRouteCache.Store(netip.MustParseAddr(ip4), routeCacheEntry{first, time.Now().Add(-time.Second)})
	if got := LookupIPRoute(t.Context(), ip4, client); got != first || calls.Load() != 4 {
		t.Fatalf("expired report = %+v, requests = %d", got, calls.Load())
	}
}

func TestLookupIPRouteTimeout(t *testing.T) {
	t.Run("fallback within shared deadline", func(t *testing.T) {
		const address = "9.9.9.9"
		t.Cleanup(func() { ipRouteCache.Delete(netip.MustParseAddr(address)) })
		client := routeFixture(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Fixture-Origin") == "ipwho.is" {
				<-r.Context().Done()
				return
			}
			_, _ = fmt.Fprint(w, `{"org":"AS19281 Quad9"}`)
		})
		if got := LookupIPRoute(t.Context(), address, client); got.ASN != "AS19281" || got.LookupNote != "" {
			t.Fatalf("primary timeout and fallback = %+v", got)
		}
	})
	t.Run("parent deadline", func(t *testing.T) {
		client := routeFixture(t, func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		})
		ctx, cancel := context.WithTimeout(t.Context(), 75*time.Millisecond)
		defer cancel()
		got := LookupIPRoute(ctx, "1.1.1.1", client)
		if ctx.Err() != context.DeadlineExceeded || got.PublicIP != "1.1.1.1" || got.ASN != "" || got.LookupPending ||
			got.LookupNote != "归属地暂不可用" {
			t.Fatalf("timed-out route = %+v (context: %v)", got, ctx.Err())
		}
	})
}

func TestFormatConnectionPath(t *testing.T) {
	conn := core.Connection{Name: "target", Host: "example.test", ProxyID: "proxy"}
	if got := FormatConnectionPath(core.Connection{}, ""); got != "直连" {
		t.Fatal(got)
	}
	if got := FormatConnectionPath(conn, "SOCKS5"); got != "经代理：SOCKS5" {
		t.Fatal(got)
	}
	conn.JumpChain = []string{"bastion", "relay"}
	if got := FormatConnectionPath(conn, ""); got != "经跳板机：bastion → relay → target" {
		t.Fatal(got)
	}
	if got := FormatConnectionPath(conn, "SOCKS5"); got != "经跳板机：bastion → relay → target（代理：SOCKS5）" {
		t.Fatal(got)
	}
}

func TestRouteLineNames(t *testing.T) {
	for _, tc := range []struct{ asn, isp, org, want string }{
		{"AS4809", "", "", "China Telecom CN2"},
		{"AS58453", "", "", "China Mobile CMI"},
		{"AS9929", "", "", "China Unicom CUII"},
		{"AS16509", "", "", "AWS"},
		{"AS396982", "", "", "Google Cloud"},
		{"", "ISP", "Alibaba Cloud LLC", "Alibaba Cloud"},
		{"AS45090", "", "", "Tencent Cloud"},
		{"AS4809", "", "premium CN2 GIA", "China Telecom CN2 GIA"},
		{"AS58807", "", "China Mobile International", "China Mobile CMIN2"},
		{"AS4134", "", "", "China Telecom"},
		{"AS4837", "", "", "China Unicom"},
		{"AS9808", "", "", "China Mobile"},
		{"AS8075", "", "", "Microsoft Azure"},
		{"AS14061", "", "", "DigitalOcean"},
		{"AS20473", "", "", "Vultr"},
		{"AS63949", "", "", "Linode / Akamai"},
		{"AS24940", "", "", "Hetzner"},
		{"AS16276", "", "", "OVH"},
		{"AS906", "", "", "DMIT"},
		{"", "", "IT7 Networks", "BandwagonHost"},
		{"AS12345", "Example ISP", "Example Org", "Example ISP"},
	} {
		if got := routeLineName(tc.asn, tc.isp, tc.org); got != tc.want {
			t.Errorf("%s %s label = %s, want %s", tc.asn, tc.org, got, tc.want)
		}
	}
}

func TestLookupIPPurityFullReportAndDNSBL(t *testing.T) {
	const ip = "8.9.10.11"
	key := netip.MustParseAddr(ip)
	t.Cleanup(func() { ipPurityCache.Delete(key) })
	var requests, dnsCalls atomic.Int32
	ptrStarted, allDNS := make(chan struct{}), make(chan struct{})
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/primary" || r.URL.Query().Get("q") != ip {
			t.Errorf("unexpected enrichment request: %s", r.URL)
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		select {
		case <-ptrStarted:
		case <-r.Context().Done():
			t.Error("PTR lookup should start alongside HTTP enrichment")
			return
		}
		fmt.Fprint(w, `{
			"ip":"8.9.10.11","rir":"ARIN","hostname":"stale.example",
			"is_bogon":false,"is_mobile":false,"is_crawler":false,"is_datacenter":true,
			"is_tor":false,"is_proxy":false,"is_vpn":false,"is_abuser":false,
			"egress_service":{"type":"private_relay"},
			"company":{"name":"Example Hosting","abuser_score":"0.0004 (Very Low)","type":"hosting","domain":"example.net","network":"8.9.10.0 - 8.9.10.255"},
			"asn":{"asn":4809,"route":"8.9.10.0/24","org":"China Telecom CN2 GIA","type":"hosting","country":"us","abuser_score":0.003},
			"location":{"country":"Japan","country_code":"JP","state":"Tokyo","city":"Tokyo","timezone":"Asia/Tokyo"}
		}`)
	}))
	defer fixture.Close()
	s := ipPuritySources{
		primary: fixture.URL + "/primary", who: fixture.URL + "/who", info: fixture.URL + "/info",
		ptr: func(ctx context.Context, addr string) ([]string, error) {
			if addr != ip {
				t.Errorf("PTR IP = %s", addr)
			}
			if requests.Load() <= 1 {
				select {
				case <-ptrStarted:
				default:
					close(ptrStarted)
				}
			}
			return []string{"fresh.example."}, nil
		},
		dnsbl: func(ctx context.Context, network, host string) ([]net.IP, error) {
			if network != "ip4" || !strings.HasPrefix(host, "11.10.9.8.") || !strings.HasSuffix(host, ".") {
				t.Errorf("bad DNSBL request %q %q", network, host)
			}
			if dnsCalls.Add(1) == 5 {
				close(allDNS)
			}
			select {
			case <-allDNS:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			switch strings.TrimPrefix(host, "11.10.9.8.") {
			case "zen.spamhaus.org.":
				return []net.IP{net.IPv4(127, 255, 255, 252), net.IPv4(127, 255, 255, 254), net.IPv4(127, 255, 255, 255)}, nil
			case "bl.spamcop.net.":
				return []net.IP{net.IPv4(127, 0, 0, 2)}, nil
			case "dnsbl.dronebl.org.":
				return []net.IP{net.IPv4(8, 8, 8, 8)}, nil
			default:
				return nil, &net.DNSError{IsNotFound: true}
			}
		},
	}
	got := lookupIPPurity(t.Context(), ip, fixture.Client(), false, s)
	r := got.Purity
	if got.PeerIP != ip || got.PublicIP != ip || got.EgressIPv4 != "" || got.ASN != "AS4809" ||
		got.BGPPrefix != "8.9.10.0/24" || got.ReverseDNS != "fresh.example" || got.Organization != "Example Hosting" ||
		got.LineSummary != "AS4809 · China Telecom CN2 GIA · Tokyo, Japan" || got.RIR != "ARIN" || got.Timezone != "Asia/Tokyo" {
		t.Fatalf("attribution: %+v", got)
	}
	if r == nil || r.TargetIP != ip || r.CheckedAt == 0 || r.Pending || r.Score != 61 || r.Grade != "注意" ||
		r.UsageType != "数据中心" || !r.IsDatacenter || !r.IsRelay || r.ASNCountry != "US" ||
		r.NativeIPHint != "广播 IP（AS 归属 US / 定位 JP）" || r.AbuseScore != "0.003 · 偏高" ||
		r.Source != "ipapi.is · DNSBL" || r.ErrorNote != "" || !slices.Contains(r.KnownRisks, "proxy") {
		t.Fatalf("purity: %+v", r)
	}
	if r.DNSBLChecked != 3 || r.DNSBLListed != 1 || len(r.DNSBLResults) != 5 ||
		r.DNSBLResults[0].Checked || r.DNSBLResults[0].Listed || !r.DNSBLResults[1].Checked ||
		!r.DNSBLResults[2].Listed || !r.DNSBLResults[3].Checked || r.DNSBLResults[4].Checked {
		t.Fatalf("unexpected DNSBL interpretation: %+v", r)
	}
	r.DNSBLResults[2].Listed = false
	r.KnownRisks[0] = "fixture mutation"
	cached := lookupIPPurity(t.Context(), "::ffff:"+ip, fixture.Client(), false, s)
	if requests.Load() != 1 || !cached.Purity.DNSBLResults[2].Listed || !slices.Contains(cached.Purity.KnownRisks, "proxy") {
		t.Fatalf("cached report was mutated or cache missed: %+v", cached.Purity)
	}
	lookupIPPurity(t.Context(), ip, fixture.Client(), true, s)
	if requests.Load() != 2 || dnsCalls.Load() != 10 {
		t.Fatalf("force refresh did not rerun HTTP and DNSBL: %d/%d", requests.Load(), dnsCalls.Load())
	}
	ipPurityCache.Store(key, routeCacheEntry{cached, time.Now().Add(-time.Second)})
	lookupIPPurity(t.Context(), ip, fixture.Client(), false, s)
	if requests.Load() != 3 || dnsCalls.Load() != 15 {
		t.Fatal("expired report should be collected again")
	}
}

func TestLookupIPPurityAnonymousEnrichmentKeepsRiskUnknown(t *testing.T) {
	const ip = "82.66.115.249"
	t.Cleanup(func() { ipPurityCache.Delete(netip.MustParseAddr(ip)) })
	var fallbackCalls atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary":
			fmt.Fprint(w, `{"ip":"82.66.115.249","hostname":"anonymous.example","is_bogon":false,"company":"Free SAS","asn":"AS12322 Free SAS","city":"Rennes","region":"Brittany","country":"France","timezone":"Europe/Paris","docs":"https://ipapi.is/free-tier.html"}`)
		case "/who/" + ip:
			fallbackCalls.Add(1)
			fmt.Fprint(w, `{"ip":"82.66.115.249","success":true,"country_code":"FR","country":"France","city":"Other City","connection":{"asn":12322,"org":"Other Company"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	s := ipPuritySources{primary: fixture.URL + "/primary", who: fixture.URL + "/who",
		dnsbl: func(context.Context, string, string) ([]net.IP, error) { return nil, &net.DNSError{IsNotFound: true} }}
	got := lookupIPPurity(t.Context(), ip, fixture.Client(), false, s)
	if got.ASN != "AS12322" || got.Organization != "Free SAS" || got.City != "Rennes" || got.CountryCode != "FR" || fallbackCalls.Load() != 1 {
		t.Fatalf("anonymous attribution: %+v, fallback calls %d", got, fallbackCalls.Load())
	}
	r := got.Purity
	if r.Grade != "" || r.ErrorNote != "风险数据未提供" || r.DNSBLChecked != 5 || r.DNSBLListed != 0 ||
		r.Source != "ipapi.is · ipwho.is · DNSBL" || slices.Contains(r.KnownRisks, "vpn") {
		t.Fatalf("anonymous response should retain unknown risk flags: %+v", r)
	}
}

func TestLookupIPPurityIPAPIComRiskEnrichment(t *testing.T) {
	const ip = "146.235.231.50"
	t.Cleanup(func() { ipPurityCache.Delete(netip.MustParseAddr(ip)) })
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary":
			fmt.Fprint(w, `{"ip":"146.235.231.50","is_bogon":false,"company":"Oracle Corporation","asn":"AS31898 Oracle Corporation","city":"Seven Trees","region":"California","country":"United States","timezone":"America/Los_Angeles"}`)
		case "/com/" + ip:
			fmt.Fprint(w, `{"status":"success","country":"United States","countryCode":"US","regionName":"California","city":"San Jose","timezone":"America/Los_Angeles","isp":"Oracle Corporation","org":"Oracle Cloud Infrastructure","as":"AS31898 Oracle Corporation","mobile":false,"proxy":false,"hosting":true,"query":"146.235.231.50"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	s := ipPuritySources{primary: fixture.URL + "/primary", ipapiCom: fixture.URL + "/com",
		dnsbl: func(context.Context, string, string) ([]net.IP, error) { return nil, &net.DNSError{IsNotFound: true} }}
	got := lookupIPPurity(t.Context(), ip, fixture.Client(), true, s)
	r := got.Purity
	if r == nil || r.Score != 90 || r.Grade != "纯净" || !r.IsDatacenter || r.IsProxy || r.UsageType != "数据中心" ||
		r.DNSBLChecked != 5 || r.DNSBLListed != 0 || r.Source != "ipapi.is · ip-api.com · DNSBL" {
		t.Fatalf("ip-api.com enrichment: %+v", r)
	}
}

func TestLookupIPPurityLocalEgressFallsBackAndSkipsIPv6DNSBL(t *testing.T) {
	const ip = "2606:4700::1001"
	t.Cleanup(func() { ipPurityCache.Delete(netip.Addr{}) })
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary":
			if r.URL.RawQuery != "" {
				t.Errorf("local request included a query: %s", r.URL)
			}
			http.Error(w, "unavailable", http.StatusTooManyRequests)
		case "/who/":
			fmt.Fprint(w, `{"success":false,"message":"unavailable"}`)
		case "/info/json":
			fmt.Fprint(w, `{"ip":"2606:4700::1001","country":"AU","city":"Sydney","org":"AS13335 Cloudflare, Inc.","timezone":"Australia/Sydney","hostname":"self.example."}`)
		default:
			t.Errorf("unexpected local lookup endpoint %s", r.URL)
		}
	}))
	defer fixture.Close()
	s := ipPuritySources{primary: fixture.URL + "/primary", who: fixture.URL + "/who", info: fixture.URL + "/info",
		dnsbl: func(context.Context, string, string) ([]net.IP, error) {
			t.Error("IPv6 reached an IPv4 DNSBL")
			return nil, nil
		},
	}
	got := lookupIPPurity(t.Context(), "", fixture.Client(), true, s)
	if got.EgressIPv4 != "" || got.EgressIPv6 != ip || got.ASN != "AS13335" || got.ReverseDNS != "self.example" || got.Purity.TargetIP != ip ||
		got.Purity.Source != "ipinfo.io" || got.Purity.DNSBLChecked != 0 || len(got.Purity.DNSBLResults) != 0 {
		t.Fatalf("local egress from fallback: %+v; %+v", got, got.Purity)
	}
}

func TestLookupIPPurityPrivateAndCanceled(t *testing.T) {
	client := &http.Client{Transport: routeTransport(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request %s", r.URL)
		return nil, context.Canceled
	})}
	got := LookupIPPurity(t.Context(), "192.168.15.21", client, true)
	if got.PublicIP != "" || got.Purity == nil || !got.Purity.IsBogon || got.Purity.UsageType != "内网/特殊" || got.Purity.Grade != "" {
		t.Fatalf("private IP result: %+v; %+v", got, got.Purity)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got = LookupIPPurity(ctx, "8.8.8.8", client, true)
	if got.Purity == nil || got.Purity.ErrorNote != "IP 查询已取消" {
		t.Fatalf("cancelled report: %+v", got.Purity)
	}
}

func TestPurityScoreThresholdsAndRiskTypes(t *testing.T) {
	for _, tt := range []struct {
		flags  map[string]bool
		abuse  float64
		listed int
		score  int
		grade  string
	}{
		{map[string]bool{"proxy": false}, 0.002, 0, 100, "纯净"},
		{map[string]bool{"proxy": false}, 0.0004, 1, 85, "纯净"},
		{map[string]bool{"datacenter": true}, 0.0021, 0, 84, "良好"},
		{map[string]bool{"proxy": true, "datacenter": true}, -1, 0, 65, "良好"},
		{map[string]bool{"vpn": true, "datacenter": true}, 0.01, 0, 64, "注意"},
		{map[string]bool{"tor": true}, 0.0101, 0, 45, "注意"},
		{map[string]bool{"tor": true, "datacenter": true}, 0.005, 0, 44, "高风险"},
		{map[string]bool{"tor": true, "abuser": true}, 0.011, 5, 0, "高风险"},
		{map[string]bool{"proxy": false}, -1, 5, 55, "注意"},
	} {
		r := &core.IPPurityReport{DNSBLListed: tt.listed, ASNCountry: "FR"}
		gradePurity(r, tt.flags, "fr", tt.abuse)
		if r.Score != tt.score || r.Grade != tt.grade || r.NativeIPHint != "原生 IP" {
			t.Errorf("flags %v, abuse %.4f, DNSBL %d: %+v", tt.flags, tt.abuse, tt.listed, r)
		}
	}
	var payload ipAPIResponse
	if err := json.Unmarshal([]byte(`{"is_crawler":"Googlebot","is_mobile":true}`), &payload); err != nil {
		t.Fatal(err)
	}
	flags := make(map[string]bool)
	payload.addRisks(flags)
	r := &core.IPPurityReport{}
	gradePurity(r, flags, "", 0.0004)
	if r.Score != 90 || !r.IsCrawler || r.UsageType != "移动网络" || r.AbuseScore != "0.0004 · 极低" {
		t.Fatalf("legacy/string crawler or mobile was lost: %+v", r)
	}
}
