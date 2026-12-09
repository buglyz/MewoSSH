package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mewossh/internal/core"
)

const (
	routeTimeout        = 3 * time.Second
	primaryRouteTimeout = routeTimeout / 2
	routeCacheTTL       = time.Hour
	purityCacheTTL      = 30 * time.Minute
)

type routeCacheEntry struct {
	info    core.NetworkRouteInfo
	expires time.Time
}

var (
	ipRouteCache  sync.Map // netip.Addr -> routeCacheEntry
	routeSweepAt  atomic.Int64
	ipPurityCache sync.Map // the zero address is the local egress lookup
	puritySweepAt atomic.Int64
	cgnatPrefix   = netip.MustParsePrefix("100.64.0.0/10")
	nonPublic     = [...]netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
)

func parseRouteAddr(ip string) netip.Addr {
	ip = strings.TrimSpace(ip)
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		if endpoint, e := netip.ParseAddrPort(ip); e == nil {
			addr = endpoint.Addr()
		} else if strings.HasPrefix(ip, "[") && strings.HasSuffix(ip, "]") {
			addr, _ = netip.ParseAddr(ip[1 : len(ip)-1])
		}
	}
	return addr.WithZone("").Unmap()
}

func classifyRoute(addr netip.Addr) core.NetworkRouteInfo {
	if !addr.IsValid() {
		return core.NetworkRouteInfo{LookupNote: "未识别到 IP 地址"}
	}
	info := core.NetworkRouteInfo{PeerIP: addr.String(), IPVersion: "IPv4"}
	if addr.Is6() {
		info.IPVersion = "IPv6"
	}

	switch {
	case addr.IsLoopback():
		info.LineSummary, info.LookupNote = "本机回环", "回环地址"
	case addr.IsLinkLocalUnicast():
		info.LineSummary, info.LookupNote = "内网直连 · 链路本地", "链路本地地址"
	case addr.IsPrivate():
		info.LineSummary, info.LookupNote = "内网直连 · 局域网", "内网地址"
	case cgnatPrefix.Contains(addr):
		info.LineSummary, info.LookupNote = "内网地址 · CGNAT", "运营商共享地址"
	case !addr.IsGlobalUnicast():
		info.LineSummary, info.LookupNote = "非公网地址", "特殊用途地址"
	default:
		for _, prefix := range nonPublic {
			if prefix.Contains(addr) {
				info.LineSummary, info.LookupNote = "非公网地址", "特殊用途地址"
				break
			}
		}
	}
	if info.LookupNote == "" {
		info.PublicIP = info.PeerIP
	}
	return info
}

func loadRouteCache(cache *sync.Map, sweepAt *atomic.Int64, addr netip.Addr, ttl time.Duration) (core.NetworkRouteInfo, bool) {
	now := time.Now()
	if raw, ok := cache.Load(addr); ok {
		entry := raw.(routeCacheEntry)
		if now.Before(entry.expires) {
			return entry.info, true
		}
		cache.CompareAndDelete(addr, entry)
	}
	if sweep := sweepAt.Load(); now.Unix() >= sweep && sweepAt.CompareAndSwap(sweep, now.Add(ttl).Unix()) {
		cache.Range(func(key, value any) bool {
			entry := value.(routeCacheEntry)
			if !now.Before(entry.expires) {
				cache.CompareAndDelete(key, entry)
			}
			return true
		})
	}
	return core.NetworkRouteInfo{}, false
}

// LookupIPRoute classifies IP literals (also accepting a TCP address with a port).
// It keeps the geolocation-only fast path. PublicIP identifies the queried IP,
// not a measurement of the server's egress.
func LookupIPRoute(ctx context.Context, ip string, client *http.Client) core.NetworkRouteInfo {
	addr := parseRouteAddr(ip)
	info := classifyRoute(addr)
	if info.PublicIP == "" {
		return info
	}
	if cached, ok := loadRouteCache(&ipRouteCache, &routeSweepAt, addr, routeCacheTTL); ok {
		return cached
	}
	ctx, cancel := context.WithTimeout(ctx, routeTimeout)
	defer cancel()
	hc := routeHTTPClient(client)

	primary, stop := context.WithTimeout(ctx, primaryRouteTimeout)
	who, ok := lookupWho(primary, hc, defaultWhoEndpoint, addr)
	stop()
	if ok {
		mergeRouteAttribution(&info, who.route())
	}
	if info.ASN == "" && cleanRouteParts(info.ISP, info.Organization, info.City, info.Country) == nil {
		if fallback, ok := lookupInfo(ctx, hc, defaultInfoEndpoint, addr); ok {
			mergeRouteAttribution(&info, fallback.route())
		}
	}
	finishRouteAttribution(&info)
	if info.ASN == "" && info.ISP == "" && info.Location == "" {
		info.LookupNote = "归属地暂不可用"
		if ctx.Err() == context.Canceled {
			info.LookupNote = "已取消 IP 查询"
		}
		return info
	}
	ipRouteCache.Store(addr, routeCacheEntry{info, time.Now().Add(routeCacheTTL)})
	return info
}

const (
	defaultIPAPIEndpoint    = "https://api.ipapi.is/"
	defaultIPAPIComEndpoint = "http://ip-api.com/json/"
	defaultWhoEndpoint      = "https://ipwho.is/"
	defaultInfoEndpoint     = "https://ipinfo.io/"
)

type ipPuritySources struct {
	primary, ipapiCom, who, info string
	ptr                          func(context.Context, string) ([]string, error)
	dnsbl                        func(context.Context, string, string) ([]net.IP, error)
}

var pureGoDNSBLResolver = &net.Resolver{PreferGo: true}

// LookupIPPurity looks up public IP intelligence and DNSBL evidence.
// An empty IP asks the providers to identify this machine's public egress.
func LookupIPPurity(ctx context.Context, ip string, client *http.Client, forceRefresh bool) core.NetworkRouteInfo {
	return lookupIPPurity(ctx, ip, client, forceRefresh, ipPuritySources{
		primary: defaultIPAPIEndpoint, ipapiCom: defaultIPAPIComEndpoint,
		who: defaultWhoEndpoint, info: defaultInfoEndpoint,
		ptr: net.DefaultResolver.LookupAddr, dnsbl: pureGoDNSBLResolver.LookupIP,
	})
}

func lookupIPPurity(ctx context.Context, ip string, client *http.Client, forceRefresh bool, s ipPuritySources) core.NetworkRouteInfo {
	self := strings.TrimSpace(ip) == ""
	key := parseRouteAddr(ip)
	info := classifyRoute(key)
	report := &core.IPPurityReport{TargetIP: info.PeerIP, UsageType: "未知"}
	info.Purity = report
	switch {
	case ctx.Err() != nil:
		report.ErrorNote = "IP 查询已取消"
		return info
	case !self && !key.IsValid():
		report.ErrorNote = info.LookupNote
		return info
	case !self && info.PublicIP == "":
		report.IsBogon, report.UsageType = true, "内网/特殊"
		report.ErrorNote, report.Source = info.LookupNote, "地址范围"
		report.CheckedAt = time.Now().Unix()
		return info
	}

	cached, ok := loadRouteCache(&ipPurityCache, &puritySweepAt, key, purityCacheTTL)
	if ok && !forceRefresh {
		return copyPurityRoute(cached)
	}
	// For explicit IPs, PTR and DNSBL run while the providers respond. The
	// self-lookup starts those checks as soon as a provider identifies its IP.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addr := key
	var diagnostics <-chan ipDiagnostics
	setTarget := func(found netip.Addr) bool {
		if addr.IsValid() {
			return !found.IsValid() || addr == found
		}
		if !found.IsValid() || classifyRoute(found).PublicIP == "" {
			return false
		}
		addr = found
		info = classifyRoute(addr)
		info.Purity = report
		if addr.Is4() {
			info.EgressIPv4 = info.PublicIP
		} else {
			info.EgressIPv6 = info.PublicIP
		}
		report.TargetIP = addr.String()
		diagnostics = startIPDiagnostics(ctx, addr, s)
		return true
	}
	if addr.IsValid() {
		diagnostics = startIPDiagnostics(ctx, addr, s)
	}
	hc := routeHTTPClient(client)
	var (
		sources []string
		flags   = make(map[string]bool)
		abuse   = -1.0
	)
	if s.primary != "" {
		main, stop := context.WithTimeout(ctx, primaryRouteTimeout)
		var primary ipAPIResponse
		endpoint := s.primary
		if addr.IsValid() {
			endpoint += "?" + url.Values{"q": {addr.String()}}.Encode()
		}
		ok := readRouteJSON(main, hc, endpoint, &primary)
		stop()
		if ok && primary.Error == "" && setTarget(parseRouteAddr(primary.IP)) {
			attr := primary.route(report)
			primary.addRisks(flags)
			abuse = primary.abuserScore()
			if mergeRouteAttribution(&info, attr) || len(flags) > 0 || abuse >= 0 {
				sources = append(sources, "ipapi.is")
			}
		}
	}
	if s.ipapiCom != "" && (!addr.IsValid() || needsRiskFlags(flags) || needsRouteAttribution(info)) && !flags["bogon"] {
		next, stop := context.WithTimeout(ctx, 1500*time.Millisecond)
		com, ok := lookupIPAPICom(next, hc, s.ipapiCom, addr)
		stop()
		if ok && setTarget(parseRouteAddr(com.Query)) {
			addedRisks := com.addRisks(flags)
			if mergeRouteAttribution(&info, com.route()) || addedRisks || len(sources) == 0 {
				sources = append(sources, "ip-api.com")
			}
		}
	}
	if s.who != "" && (!addr.IsValid() || needsRouteAttribution(info)) && !flags["bogon"] {
		next, stop := context.WithTimeout(ctx, time.Second)
		who, ok := lookupWho(next, hc, s.who, addr)
		stop()
		if ok && setTarget(parseRouteAddr(who.IP)) {
			addedRisks := who.addRisks(flags)
			if mergeRouteAttribution(&info, who.route()) || addedRisks {
				sources = append(sources, "ipwho.is")
			} else if who.IP != "" && len(sources) == 0 {
				sources = append(sources, "ipwho.is")
			}
		}
	}
	if s.info != "" && (!addr.IsValid() || needsRouteAttribution(info)) && !flags["bogon"] {
		next, stop := context.WithTimeout(ctx, time.Second)
		fallback, ok := lookupInfo(next, hc, s.info, addr)
		stop()
		if ok && setTarget(parseRouteAddr(fallback.IP)) {
			if mergeRouteAttribution(&info, fallback.route()) || len(sources) == 0 {
				sources = append(sources, "ipinfo.io")
			}
		}
	}
	if diagnostics != nil && !flags["bogon"] {
		select {
		case result := <-diagnostics:
			if result.ptr != "" {
				info.ReverseDNS = result.ptr
			}
			report.DNSBLResults = result.lists
			for _, list := range result.lists {
				if list.Checked {
					report.DNSBLChecked++
					if list.Listed {
						report.DNSBLListed++
					}
				}
			}
		case <-ctx.Done():
		}
	}
	finishRouteAttribution(&info)
	if report.DNSBLChecked > 0 {
		sources = append(sources, "DNSBL")
	}
	report.Source = strings.Join(sources, " · ")
	report.CheckedAt = time.Now().Unix()
	if info.PublicIP == "" {
		info.LookupNote = "暂未获取本机公网出口"
		report.ErrorNote = info.LookupNote
		return info
	}
	gradePurity(report, flags, info.CountryCode, abuse)
	if ctx.Err() == context.Canceled {
		report.ErrorNote = "IP 查询已取消"
	} else if info.LineSummary == "" {
		info.LookupNote = "归属地暂不可用"
	}
	if ctx.Err() == nil && len(sources) > 0 {
		ipPurityCache.Store(key, routeCacheEntry{copyPurityRoute(info), time.Now().Add(purityCacheTTL)})
	}
	return info
}

func copyPurityRoute(info core.NetworkRouteInfo) core.NetworkRouteInfo {
	report := *info.Purity
	report.KnownRisks = slices.Clone(report.KnownRisks)
	report.DNSBLResults = slices.Clone(report.DNSBLResults)
	info.Purity = &report
	return info
}

func routeHTTPClient(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	hc := *client
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &hc
}

type ipAPICompany struct {
	Name, Type, Domain, Network string
	AbuserScore                 json.RawMessage `json:"abuser_score"`
}

type ipAPIASN struct {
	ASN                       json.RawMessage
	Route, Org, Type, Country string
	AbuserScore               json.RawMessage `json:"abuser_score"`
}

type ipAPIResponse struct {
	IP, RIR, Hostname, Error        string
	Company, ASN                    json.RawMessage       // object on full responses, string on anonymous responses
	City, Region, Country, Timezone string                // anonymous response location
	Bogon                           *bool                 `json:"is_bogon"`
	Mobile                          *bool                 `json:"is_mobile"`
	Crawler                         json.RawMessage       `json:"is_crawler"`
	Datacenter                      *bool                 `json:"is_datacenter"`
	Tor                             *bool                 `json:"is_tor"`
	Proxy                           *bool                 `json:"is_proxy"`
	VPN                             *bool                 `json:"is_vpn"`
	Abuser                          *bool                 `json:"is_abuser"`
	Relay                           *bool                 `json:"is_relay"`
	EgressService                   struct{ Type string } `json:"egress_service"`
	Location                        struct {
		Country, State, City, Timezone string
		CountryCode                    string `json:"country_code"`
	}
}

func (p ipAPIResponse) route(report *core.IPPurityReport) core.NetworkRouteInfo {
	var company ipAPICompany
	if json.Unmarshal(p.Company, &company) != nil {
		_ = json.Unmarshal(p.Company, &company.Name)
	}
	var asn ipAPIASN
	var asnNumber string
	if json.Unmarshal(p.ASN, &asn) == nil {
		asnNumber = normalizeASN(strings.Trim(string(asn.ASN), `"`))
	} else {
		var anonymous string
		_ = json.Unmarshal(p.ASN, &anonymous)
		asnNumber, asn.Org = splitProviderASN(anonymous)
	}
	report.CompanyType, report.ASNType, report.ASNCountry = company.Type, asn.Type, strings.ToUpper(strings.TrimSpace(asn.Country))
	return core.NetworkRouteInfo{
		ASN: asnNumber, ISP: asn.Org, Organization: firstRoutePart(company.Name, asn.Org), BGPPrefix: asn.Route,
		RIR: p.RIR, ReverseDNS: strings.TrimSuffix(strings.TrimSpace(p.Hostname), "."),
		Country: firstRoutePart(p.Location.Country, p.Country), CountryCode: strings.ToUpper(p.Location.CountryCode),
		Region: firstRoutePart(p.Location.State, p.Region), City: firstRoutePart(p.Location.City, p.City),
		Timezone: firstRoutePart(p.Location.Timezone, p.Timezone),
	}
}

func (p ipAPIResponse) addRisks(flags map[string]bool) {
	mergeRisk(flags, "bogon", p.Bogon)
	mergeRisk(flags, "mobile", p.Mobile)
	mergeRisk(flags, "datacenter", p.Datacenter)
	mergeRisk(flags, "tor", p.Tor)
	mergeRisk(flags, "proxy", p.Proxy)
	mergeRisk(flags, "vpn", p.VPN)
	mergeRisk(flags, "abuser", p.Abuser)
	relay := strings.EqualFold(p.EgressService.Type, "private_relay")
	if relay {
		p.Relay = &relay
	} else if p.Relay == nil && p.Abuser != nil && p.Proxy != nil {
		// Full responses omit egress_service when no managed egress is known.
		p.Relay = &relay
	}
	mergeRisk(flags, "relay", p.Relay)
	var crawler *bool
	if json.Unmarshal(p.Crawler, &crawler) != nil {
		var name string
		if json.Unmarshal(p.Crawler, &name) == nil {
			active := name != "" && !strings.EqualFold(name, "false")
			crawler = &active
		}
	}
	mergeRisk(flags, "crawler", crawler)
}

func (p ipAPIResponse) abuserScore() float64 {
	var company ipAPICompany
	var asn ipAPIASN
	_ = json.Unmarshal(p.Company, &company)
	_ = json.Unmarshal(p.ASN, &asn)
	return max(parseAbuseScore(company.AbuserScore), parseAbuseScore(asn.AbuserScore))
}

func parseAbuseScore(raw json.RawMessage) float64 {
	parts := strings.Fields(strings.Trim(string(raw), `"`))
	if len(parts) > 0 {
		first, _, _ := strings.Cut(parts[0], "(")
		if n, err := strconv.ParseFloat(first, 64); err == nil && n >= 0 && n <= 1 {
			return n
		}
	}
	return -1
}

type ipWhoResponse struct {
	Success                   *bool
	IP, City, Region, Country string
	CountryCode               string `json:"country_code"`
	Connection                struct {
		ASN      json.RawMessage
		ISP, Org string
	}
	Timezone struct{ ID string }
	Security struct{ Proxy, VPN, Tor, Hosting, Relay, Mobile *bool }
}

func (w ipWhoResponse) route() core.NetworkRouteInfo {
	return core.NetworkRouteInfo{
		ASN: normalizeASN(strings.Trim(string(w.Connection.ASN), `"`)), ISP: w.Connection.ISP, Organization: w.Connection.Org,
		City: w.City, Region: w.Region, Country: w.Country, CountryCode: strings.ToUpper(w.CountryCode), Timezone: w.Timezone.ID,
	}
}

func (w ipWhoResponse) addRisks(flags map[string]bool) bool {
	before := len(flags)
	mergeRisk(flags, "proxy", w.Security.Proxy)
	mergeRisk(flags, "vpn", w.Security.VPN)
	mergeRisk(flags, "tor", w.Security.Tor)
	mergeRisk(flags, "datacenter", w.Security.Hosting)
	mergeRisk(flags, "relay", w.Security.Relay)
	mergeRisk(flags, "mobile", w.Security.Mobile)
	return len(flags) > before
}

func mergeRisk(flags map[string]bool, name string, match *bool) {
	if _, already := flags[name]; !already && match != nil {
		flags[name] = *match
	}
}

func lookupWho(ctx context.Context, client *http.Client, endpoint string, addr netip.Addr) (ipWhoResponse, bool) {
	var data ipWhoResponse
	ok := readRouteJSON(ctx, client, routeEndpoint(endpoint, addr, ""), &data)
	return data, ok && data.Success != nil && *data.Success && matchesRouteTarget(addr, data.IP)
}

type ipInfoResponse struct {
	IP, Org, City, Region, Country, Timezone, Hostname string
	Bogon                                              bool
}

func (i ipInfoResponse) route() core.NetworkRouteInfo {
	asn, org := splitProviderASN(i.Org)
	code := ""
	if len(i.Country) == 2 {
		code = strings.ToUpper(i.Country)
	}
	return core.NetworkRouteInfo{ASN: asn, ISP: org, Organization: org, City: i.City, Region: i.Region,
		Country: i.Country, CountryCode: code, Timezone: i.Timezone, ReverseDNS: strings.TrimSuffix(i.Hostname, ".")}
}

func lookupInfo(ctx context.Context, client *http.Client, endpoint string, addr netip.Addr) (ipInfoResponse, bool) {
	var data ipInfoResponse
	ok := readRouteJSON(ctx, client, routeEndpoint(endpoint, addr, "json"), &data)
	return data, ok && !data.Bogon && matchesRouteTarget(addr, data.IP)
}

func routeEndpoint(base string, addr netip.Addr, suffix string) string {
	base = strings.TrimRight(base, "/") + "/"
	if addr.IsValid() {
		base += addr.String()
		if suffix != "" {
			base += "/"
		}
	}
	return base + suffix
}

func matchesRouteTarget(target netip.Addr, result string) bool {
	if result == "" {
		return target.IsValid()
	}
	actual := parseRouteAddr(result)
	return actual.IsValid() && (!target.IsValid() || actual == target)
}

func splitProviderASN(s string) (string, string) {
	s = strings.TrimSpace(s)
	prefix, name, _ := strings.Cut(s, " ")
	asn := normalizeASN(prefix)
	if asn != "" && strings.HasPrefix(strings.ToUpper(prefix), "AS") {
		return asn, strings.TrimSpace(name)
	}
	return "", s
}

func mergeRouteAttribution(dst *core.NetworkRouteInfo, src core.NetworkRouteInfo) bool {
	changed := false
	fill := func(field *string, value string) {
		if value = firstRoutePart(value); *field == "" && value != "" {
			*field, changed = value, true
		}
	}
	fill(&dst.ASN, src.ASN)
	fill(&dst.ISP, src.ISP)
	fill(&dst.Organization, src.Organization)
	fill(&dst.ReverseDNS, src.ReverseDNS)
	fill(&dst.BGPPrefix, src.BGPPrefix)
	fill(&dst.RIR, src.RIR)
	if dst.CountryCode == "" || src.CountryCode == "" || strings.EqualFold(dst.CountryCode, src.CountryCode) {
		fill(&dst.Country, src.Country)
		fill(&dst.CountryCode, src.CountryCode)
		fill(&dst.Region, src.Region)
		fill(&dst.City, src.City)
		fill(&dst.Timezone, src.Timezone)
	}
	return changed
}

type ipAPIComResponse struct {
	Status      string `json:"status"`
	Query       string `json:"query"`
	Country     string `json:"country"`
	CountryCode string `json:"countryCode"`
	RegionName  string `json:"regionName"`
	City        string `json:"city"`
	Timezone    string `json:"timezone"`
	ISP         string `json:"isp"`
	Org         string `json:"org"`
	AS          string `json:"as"`
	Mobile      *bool  `json:"mobile"`
	Proxy       *bool  `json:"proxy"`
	Hosting     *bool  `json:"hosting"`
}

func (c ipAPIComResponse) route() core.NetworkRouteInfo {
	asn, asOrg := splitProviderASN(c.AS)
	return core.NetworkRouteInfo{
		ASN:          asn,
		ISP:          firstRoutePart(c.ISP, c.Org, asOrg),
		Organization: firstRoutePart(c.Org, c.ISP, asOrg),
		City:         c.City,
		Region:       c.RegionName,
		Country:      c.Country,
		CountryCode:  strings.ToUpper(strings.TrimSpace(c.CountryCode)),
		Timezone:     c.Timezone,
	}
}

func (c ipAPIComResponse) addRisks(flags map[string]bool) bool {
	before := len(flags)
	addMissing := func(name string, v *bool) {
		if _, exists := flags[name]; !exists && v != nil {
			flags[name] = *v
		}
	}
	addMissing("proxy", c.Proxy)
	addMissing("datacenter", c.Hosting)
	addMissing("mobile", c.Mobile)
	return len(flags) > before
}

func lookupIPAPICom(ctx context.Context, client *http.Client, endpoint string, addr netip.Addr) (ipAPIComResponse, bool) {
	var data ipAPIComResponse
	target := routeEndpoint(endpoint, addr, "") + "?fields=status,country,countryCode,regionName,city,timezone,isp,org,as,proxy,hosting,mobile,query"
	ok := readRouteJSON(ctx, client, target, &data)
	return data, ok && strings.EqualFold(data.Status, "success") && matchesRouteTarget(addr, data.Query)
}

func needsRiskFlags(flags map[string]bool) bool {
	for _, key := range []string{"proxy", "datacenter", "mobile"} {
		if _, ok := flags[key]; !ok {
			return true
		}
	}
	return false
}

func needsRouteAttribution(r core.NetworkRouteInfo) bool {
	return r.ASN == "" || r.ISP == "" || r.Organization == "" || r.Country == "" ||
		r.CountryCode == "" || r.Region == "" || r.City == "" || r.Timezone == ""
}

func finishRouteAttribution(r *core.NetworkRouteInfo) {
	line := routeLineName(r.ASN, r.ISP, r.Organization)
	r.ISP = firstRoutePart(r.ISP, r.Organization)
	r.Location = strings.Join(cleanRouteParts(r.City, r.Country), ", ")
	r.LineSummary = strings.Join(cleanRouteParts(r.ASN, line, r.Location), " · ")
}

type ipDiagnostics struct {
	ptr   string
	lists []core.DNSBLResult
}

func startIPDiagnostics(ctx context.Context, ip netip.Addr, s ipPuritySources) <-chan ipDiagnostics {
	done := make(chan ipDiagnostics, 1)
	go func() {
		ptr := make(chan string, 1)
		go func() {
			value := ""
			if s.ptr != nil {
				sub, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				names, err := s.ptr(sub, ip.String())
				cancel()
				if err == nil && len(names) > 0 {
					value = strings.TrimSuffix(strings.TrimSpace(names[0]), ".")
				}
			}
			ptr <- value
		}()
		var lists []core.DNSBLResult
		if ip.Is4() && s.dnsbl != nil {
			lists = checkDNSBLs(ctx, ip, s.dnsbl)
		}
		done <- ipDiagnostics{ptr: <-ptr, lists: lists}
	}()
	return done
}

var dnsblZones = [...]core.DNSBLResult{
	{Zone: "zen.spamhaus.org", Label: "Spamhaus ZEN"},
	{Zone: "b.barracudacentral.org", Label: "Barracuda"},
	{Zone: "bl.spamcop.net", Label: "SpamCop"},
	{Zone: "psbl.surriel.com", Label: "PSBL"},
	{Zone: "dnsbl.dronebl.org", Label: "DroneBL"},
}

func checkDNSBLs(ctx context.Context, ip netip.Addr, lookup func(context.Context, string, string) ([]net.IP, error)) []core.DNSBLResult {
	a := ip.As4()
	reversed := fmt.Sprintf("%d.%d.%d.%d.", a[3], a[2], a[1], a[0])
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	results := dnsblZones
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			result := &results[i]
			answers, err := lookup(ctx, "ip4", reversed+result.Zone+".")
			if err != nil {
				var dnsErr *net.DNSError
				result.Checked = errors.As(err, &dnsErr) && dnsErr.IsNotFound
				return
			}
			for _, answer := range answers {
				if v4 := answer.To4(); v4 != nil && v4[0] == 127 && !(v4[1] == 255 && v4[2] == 255) {
					result.Checked, result.Listed = true, true
					break
				}
			}
		})
	}
	wg.Wait()
	return results[:]
}

func gradePurity(report *core.IPPurityReport, flags map[string]bool, geoCountry string, abuse float64) {
	// A provider's explicit classification takes priority over ownership type.
	if _, known := flags["datacenter"]; !known && isHostingType(report.ASNType, report.CompanyType) {
		flags["datacenter"] = true
	}
	risks := []struct {
		label     string
		out       *bool
		deduction int
	}{
		{"proxy", &report.IsProxy, 25}, {"vpn", &report.IsVPN, 20}, {"tor", &report.IsTor, 40},
		{"datacenter", &report.IsDatacenter, 10}, {"abuser", &report.IsAbuser, 25},
		{"crawler", &report.IsCrawler, 10}, {"relay", &report.IsRelay, 0},
		{"mobile", &report.IsMobile, 0}, {"bogon", &report.IsBogon, 0},
	}
	score, measured, missing := 100, false, false
	for _, risk := range risks {
		if value, ok := flags[risk.label]; ok {
			*risk.out = value
			report.KnownRisks = append(report.KnownRisks, risk.label)
			measured = measured || risk.deduction > 0
			if value {
				score -= risk.deduction
			}
		} else if risk.deduction > 0 {
			missing = true
		}
	}
	report.UsageType = usageType(report)
	if report.IsBogon {
		report.ErrorNote = "内网或特殊用途地址"
		return
	}
	if report.ASNCountry != "" && geoCountry != "" {
		if strings.EqualFold(report.ASNCountry, geoCountry) {
			report.NativeIPHint = "原生 IP"
		} else {
			report.NativeIPHint = fmt.Sprintf("广播 IP（AS 归属 %s / 定位 %s）", report.ASNCountry, geoCountry)
			score -= 8
			measured = true
		}
	}
	if abuse >= 0 {
		level := "极低"
		switch {
		case abuse > 0.01:
			level = "高"
			score -= 15
		case abuse > 0.002:
			level = "偏高"
			score -= 6
		case abuse > 0.001:
			level = "低"
		}
		report.AbuseScore = strconv.FormatFloat(abuse, 'f', -1, 64) + " · " + level
	}
	if !measured && report.DNSBLListed == 0 && abuse < 0 {
		report.ErrorNote = "风险数据未提供"
		return
	}
	if missing {
		report.ErrorNote = "风险数据不完整"
	}
	report.Score = max(0, score-min(report.DNSBLListed*15, 45))
	switch {
	case report.Score >= 85:
		report.Grade = "纯净"
	case report.Score >= 65:
		report.Grade = "良好"
	case report.Score >= 45:
		report.Grade = "注意"
	default:
		report.Grade = "高风险"
	}
}

func isHostingType(types ...string) bool {
	for _, value := range types {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "hosting", "datacenter", "data center":
			return true
		}
	}
	return false
}

func usageType(report *core.IPPurityReport) string {
	switch {
	case report.IsBogon:
		return "内网/特殊"
	case report.IsMobile:
		return "移动网络"
	case report.IsDatacenter:
		return "数据中心"
	}
	for _, value := range []string{report.CompanyType, report.ASNType} {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "mobile", "cellular":
			return "移动网络"
		case "education", "educational", "research", "university":
			return "教育科研"
		case "residential", "isp":
			return "住宅宽带"
		case "business", "enterprise", "commercial":
			return "商业宽带"
		}
	}
	return "未知"
}

func readRouteJSON(ctx context.Context, client *http.Client, endpoint string, out any) bool {
	if ctx.Err() != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	return err == nil && len(data) <= limit && ctx.Err() == nil && json.Unmarshal(data, out) == nil
}

func normalizeASN(raw string) string {
	number := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(raw)), "AS")
	n, err := strconv.ParseUint(number, 10, 32)
	if err != nil || n == 0 {
		return ""
	}
	return "AS" + strconv.FormatUint(n, 10)
}

func routeLineName(asn, isp, org string) string {
	label := strings.ToLower(isp + " " + org)
	has := func(names ...string) bool {
		return slices.ContainsFunc(names, func(name string) bool { return strings.Contains(label, name) })
	}
	switch {
	case has("cn2 gia", "cn2-gia"):
		return "China Telecom CN2 GIA"
	case asn == "AS4809" || has("cn2", "chinanet next carrying network"):
		return "China Telecom CN2"
	case asn == "AS9929" || has("cuii", "unicom industrial internet"):
		return "China Unicom CUII"
	case asn == "AS58807" || has("cmin2", "cmi n2", "cmi-n2"):
		return "China Mobile CMIN2"
	case asn == "AS58453" || has("china mobile international"):
		return "China Mobile CMI"
	case asn == "AS4134" || has("china telecom", "chinanet"):
		return "China Telecom"
	case asn == "AS4837" || has("china unicom", "china169"):
		return "China Unicom"
	case asn == "AS9808" || has("china mobile", "cmnet"):
		return "China Mobile"
	case asn == "AS906" || has("dmit"):
		return "DMIT"
	case has("bandwagonhost", "bandwagon host", "it7 networks"):
		return "BandwagonHost"
	case asn == "AS31898" || has("oracle"):
		return "Oracle Cloud"
	case asn == "AS16509" || asn == "AS14618" || has("amazon", "aws"):
		return "AWS"
	case asn == "AS396982" || has("google cloud"):
		return "Google Cloud"
	case asn == "AS8075" || has("azure"):
		return "Microsoft Azure"
	case asn == "AS13335" || has("cloudflare"):
		return "Cloudflare"
	case asn == "AS45102" || asn == "AS37963" || has("alibaba", "aliyun"):
		return "Alibaba Cloud"
	case asn == "AS132203" || asn == "AS45090" || has("tencent"):
		return "Tencent Cloud"
	case asn == "AS14061" || has("digitalocean", "digital ocean"):
		return "DigitalOcean"
	case asn == "AS20473" || has("vultr", "choopa"):
		return "Vultr"
	case asn == "AS63949" || has("linode", "akamai connected cloud"):
		return "Linode / Akamai"
	case asn == "AS24940" || has("hetzner"):
		return "Hetzner"
	case asn == "AS16276" || has("ovh"):
		return "OVH"
	case asn == "AS199524" || has("g-core", "gcore"):
		return "Gcore"
	case asn == "AS53667" || has("frantech", "buyvm"):
		return "BuyVM"
	default:
		return firstRoutePart(isp, org)
	}
}

func cleanRouteParts(parts ...string) []string {
	var out []string
	for _, part := range parts {
		if part = strings.Join(strings.Fields(part), " "); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func firstRoutePart(parts ...string) string {
	if clean := cleanRouteParts(parts...); len(clean) != 0 {
		return clean[0]
	}
	return ""
}

// FormatConnectionPath describes configured SSH hops. When known, proxyName is
// the name or protocol of the proxy actually used by the first hop.
func FormatConnectionPath(conn core.Connection, proxyName string) string {
	hops := cleanRouteParts(conn.JumpChain...)
	proxyName = firstRoutePart(proxyName)
	if len(hops) == 0 {
		if proxyName != "" {
			return "经代理：" + proxyName
		}
		if conn.ProxyID != "" {
			return "经代理"
		}
		return "直连"
	}
	if target := firstRoutePart(conn.Name, conn.Host); target != "" {
		hops = append(hops, target)
	}
	path := "经跳板机：" + strings.Join(hops, " → ")
	if proxyName != "" {
		path += "（代理：" + proxyName + "）"
	}
	return path
}
