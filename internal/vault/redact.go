package vault

import (
	"crypto/sha256"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// SecretString prevents accidental logging of passwords, private keys, or TOTP seeds.
type SecretString string

func (SecretString) LogValue() slog.Value {
	return slog.StringValue("[REDACTED]")
}

func (SecretString) String() string {
	return "[REDACTED]"
}

func (s SecretString) Reveal() string {
	return string(s)
}

var (
	ipv4MaskPattern = regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b`)
	uriCredPattern  = regexp.MustCompile(`([a-zA-Z0-9+.-]+://[^:/\s]+:)([^@\s]+)(@)`)
)

// RedactDisplay masks business IPv4s and usernames with equal-width bullets
// while preserving 127.x.x.x loopback addresses for local port debugging.
func RedactDisplay(s string, mask bool, usernames ...string) string {
	if !mask || s == "" {
		return s
	}
	out := ipv4MaskPattern.ReplaceAllStringFunc(s, func(ip string) string {
		parts := strings.Split(ip, ".")
		if len(parts) != 4 || parts[0] == "127" {
			return ip
		}
		return parts[0] + "." + strings.Repeat("•", len(parts[1])) + "." + strings.Repeat("•", len(parts[2])) + "." + parts[3]
	})
	for _, u := range usernames {
		u = strings.TrimSpace(strings.TrimSuffix(u, "@"))
		if u == "" {
			continue
		}
		out = strings.ReplaceAll(out, u+"@", strings.Repeat("•", len(u))+"@")
	}
	return out
}

// SanitizeLogText strips embedded URL credentials (e.g. socks5://user:pass@host) before logging.
func SanitizeLogText(s string) string {
	return uriCredPattern.ReplaceAllString(s, "${1}[REDACTED]${3}")
}

// ScheduleClipboardClear clears the clipboard after ttl ONLY if its SHA-256 digest still matches secretText.
func ScheduleClipboardClear(secretText string, ttl time.Duration, readFn func() string, clearFn func()) {
	if secretText == "" || ttl <= 0 {
		return
	}
	targetHash := sha256.Sum256([]byte(secretText))
	time.AfterFunc(ttl, func() {
		curr := readFn()
		if curr != "" && sha256.Sum256([]byte(curr)) == targetHash {
			clearFn()
		}
	})
}
