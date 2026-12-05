package ssh

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

// GenerateTOTP computes a 6-digit RFC 6238 TOTP code from a raw Base32 seed or otpauth:// URI.
func GenerateTOTP(seedOrURI string, now time.Time) (string, error) {
	secret := strings.TrimSpace(seedOrURI)
	if strings.HasPrefix(strings.ToLower(secret), "otpauth://") {
		u, err := url.Parse(secret)
		if err != nil {
			return "", fmt.Errorf("解析 otpauth URI 失败: %w", err)
		}
		secret = u.Query().Get("secret")
	}
	secret = strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(secret))
	if secret == "" {
		return "", fmt.Errorf("TOTP 密钥为空")
	}

	enc := base32.StdEncoding.WithPadding(base32.NoPadding)
	key, err := enc.DecodeString(strings.TrimRight(secret, "="))
	if err != nil {
		return "", fmt.Errorf("Base32 解码失败: %w", err)
	}

	counter := uint64(now.Unix() / 30)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)

	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(buf[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	binCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])

	otp := binCode % 1_000_000
	return fmt.Sprintf("%06d", otp), nil
}

// GenerateTOTPWithWindowGuard waits into the next 30s TOTP window when less than minRemaining
// remains in the current window, preventing mid-RTT token expiration over multi-hop chains.
func GenerateTOTPWithWindowGuard(ctx context.Context, seedOrURI string, now time.Time, minRemaining time.Duration) (string, error) {
	if minRemaining > 0 {
		const stepNs = int64(30 * time.Second)
		rem := time.Duration(stepNs - (now.UnixNano() % stepNs))
		if rem > 0 && rem < minRemaining {
			waitDur := rem + 40*time.Millisecond
			timer := time.NewTimer(waitDur)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", ctx.Err()
			case <-timer.C:
				now = now.Add(waitDur)
			}
		}
	}
	return GenerateTOTP(seedOrURI, now)
}

// BuildKeyboardInteractive constructs a safe single-shot TOTP + password responder
// that refuses to loop if the TOTP code is rejected, preventing PAM account lockouts.
func BuildKeyboardInteractive(password, totpSeed, totpHint string, fallback func(question string, echo bool) (string, error)) gossh.KeyboardInteractiveChallenge {
	return BuildKeyboardInteractiveContext(context.Background(), password, totpSeed, totpHint, fallback)
}

func BuildKeyboardInteractiveContext(ctx context.Context, password, totpSeed, totpHint string, fallback func(question string, echo bool) (string, error)) gossh.KeyboardInteractiveChallenge {
	var usedTOTP atomic.Bool
	var usedPass atomic.Bool

	return func(name, instruction string, questions []string, echos []bool) ([]string, error) {
		answers := make([]string, len(questions))
		for i, q := range questions {
			lq := strings.ToLower(q)
			isOTP := (totpHint != "" && strings.Contains(lq, strings.ToLower(totpHint))) ||
				strings.Contains(lq, "verification") ||
				strings.Contains(lq, "otp") ||
				strings.Contains(lq, "totp") ||
				strings.Contains(lq, "authenticator") ||
				strings.Contains(lq, "token") ||
				strings.Contains(lq, "动态") ||
				strings.Contains(lq, "验证码")

			if isOTP && totpSeed != "" && !usedTOTP.Swap(true) {
				code, err := GenerateTOTPWithWindowGuard(ctx, totpSeed, time.Now(), 2*time.Second)
				if err == nil {
					answers[i] = code
					continue
				}
			}

			if strings.Contains(lq, "password") || strings.Contains(lq, "密码") {
				if password != "" && !usedPass.Swap(true) {
					answers[i] = password
					continue
				}
			}

			if fallback != nil {
				echo := i < len(echos) && echos[i]
				ans, err := fallback(q, echo)
				if err != nil {
					return nil, err
				}
				answers[i] = ans
			}
		}
		return answers, nil
	}
}
