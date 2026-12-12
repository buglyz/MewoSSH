package sync

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

func systemProxyForRequest(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if u, err := http.ProxyFromEnvironment(req); u != nil || err != nil {
		return u, err
	}
	if isLoopbackHost(req.URL.Hostname()) {
		return nil, nil
	}
	return osSystemProxy(req.URL)
}

func isLoopbackHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return addr.IsLoopback()
	}
	return false
}

// resolveWindowsProxy resolves a target URL against Windows Internet Settings
// ProxyServer and ProxyOverride values.
func resolveWindowsProxy(target *url.URL, proxyServer, proxyOverride string) (*url.URL, error) {
	if target == nil {
		return nil, nil
	}
	proxyServer = strings.TrimSpace(proxyServer)
	if proxyServer == "" {
		return nil, nil
	}
	if windowsProxyBypassed(target.Hostname(), proxyOverride) {
		return nil, nil
	}

	scheme := strings.ToLower(target.Scheme)
	var chosen string
	if strings.Contains(proxyServer, "=") {
		byScheme := make(map[string]string, 4)
		for _, part := range strings.Split(proxyServer, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			k, v, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			k = strings.ToLower(strings.TrimSpace(k))
			v = strings.TrimSpace(v)
			if k != "" && v != "" {
				byScheme[k] = v
			}
		}
		switch {
		case byScheme[scheme] != "":
			chosen = byScheme[scheme]
		case scheme == "https" && byScheme["http"] != "":
			chosen = byScheme["http"]
		case byScheme["socks"] != "":
			chosen = byScheme["socks"]
			if !strings.Contains(chosen, "://") {
				chosen = "socks5://" + chosen
			}
		}
	} else {
		chosen = proxyServer
	}

	if chosen == "" {
		return nil, nil
	}
	if !strings.Contains(chosen, "://") {
		chosen = "http://" + chosen
	}
	u, err := url.Parse(chosen)
	if err != nil || u.Host == "" {
		return nil, nil
	}
	return u, nil
}

func windowsProxyBypassed(host, override string) bool {
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if host == "" {
		return false
	}
	for _, raw := range strings.Split(override, ";") {
		rule := strings.ToLower(strings.TrimSpace(raw))
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if !strings.Contains(host, ".") && !strings.Contains(host, ":") {
				return true
			}
			continue
		}
		// Strip optional scheme or port from Windows bypass entries.
		if _, after, ok := strings.Cut(rule, "://"); ok {
			rule = after
		}
		if idx := strings.LastIndex(rule, ":"); idx > 0 && !strings.Contains(rule[idx+1:], "]") && !strings.Contains(rule, "::") {
			rule = rule[:idx]
		}
		if wildcardMatch(rule, host) {
			return true
		}
	}
	return false
}

func wildcardMatch(pattern, s string) bool {
	if pattern == "*" {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return pattern == s
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		idx := strings.Index(s, parts[i])
		if idx < 0 {
			return false
		}
		s = s[idx+len(parts[i]):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}
