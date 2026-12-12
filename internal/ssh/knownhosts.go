package ssh

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"

	gossh "golang.org/x/crypto/ssh"
)

type HostKeyDecision int

const (
	HostKeyReject HostKeyDecision = iota
	HostKeyTrustOnce
	HostKeyTrustPersist
)

type HostKeyPrompt struct {
	HostPort       string
	KeyType        string
	Fingerprint    string
	OldFingerprint string
	Mismatch       bool
}

type HostKeyPromptFunc func(ctx context.Context, prompt HostKeyPrompt) (HostKeyDecision, error)

type inflightCheck struct {
	done chan struct{}
	pub  string
	err  error
}

// HostKeyVerifier enforces strict TOFU & MITM key-mismatch blocking with singleflight coalescing.
type HostKeyVerifier struct {
	store       *storage.Store
	onPrompt    HostKeyPromptFunc
	OnPersisted func(core.KnownHostRecord) // installed before the first dial

	mu       sync.Mutex
	inflight map[string]*inflightCheck
}

func NewHostKeyVerifier(store *storage.Store, onPrompt HostKeyPromptFunc) *HostKeyVerifier {
	return &HostKeyVerifier{
		store:    store,
		onPrompt: onPrompt,
		inflight: make(map[string]*inflightCheck),
	}
}

func (v *HostKeyVerifier) Callback(parentCtx context.Context) gossh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key gossh.PublicKey) error {
		hostPort := normalizeHostPort(hostname, remote)
		fp := gossh.FingerprintSHA256(key)
		b64 := base64.StdEncoding.EncodeToString(key.Marshal())

		for {
			v.mu.Lock()
			call := v.inflight[hostPort]
			if call == nil {
				call = &inflightCheck{done: make(chan struct{}), pub: b64}
				v.inflight[hostPort] = call
				v.mu.Unlock()

				defer func() {
					v.mu.Lock()
					delete(v.inflight, hostPort)
					close(call.done)
					v.mu.Unlock()
				}()
				call.err = v.verifyOnce(parentCtx, hostPort, key.Type(), fp, b64)
				return call.err
			}
			v.mu.Unlock()
			select {
			case <-call.done:
				if err := parentCtx.Err(); err != nil {
					return err
				}
				if call.pub == b64 {
					// A canceled prompt/handshake belongs only to the dial that
					// led this check. A live waiter must still verify the key.
					if errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded) {
						continue
					}
					return call.err
				}
				// A different key must be checked against the committed decision.
			case <-parentCtx.Done():
				return parentCtx.Err()
			}
		}
	}
}

func (v *HostKeyVerifier) verifyOnce(parentCtx context.Context, hostPort, keyType, fp, pubB64 string) error {
	ctx, cancel := context.WithTimeout(parentCtx, 45*time.Second)
	defer cancel()

	if v.store != nil {
		rec, found, err := v.store.GetKnownHost(ctx, hostPort)
		if err != nil {
			return fmt.Errorf("查询 known_hosts 失败: %w", err)
		}
		if found {
			if rec.FingerprintSHA256 == fp && rec.PublicKeyBase64 == pubB64 {
				return nil
			}
			// Host key changed! Must block unless user explicitly acknowledges risk.
			if v.onPrompt == nil {
				return fmt.Errorf("远端主机公钥指纹不匹配 (%s: 旧 %s != 新 %s)", hostPort, rec.FingerprintSHA256, fp)
			}
			dec, err := v.onPrompt(ctx, HostKeyPrompt{
				HostPort:       hostPort,
				KeyType:        keyType,
				Fingerprint:    fp,
				OldFingerprint: rec.FingerprintSHA256,
				Mismatch:       true,
			})
			if err != nil {
				return err
			}
			if dec != HostKeyTrustOnce && dec != HostKeyTrustPersist {
				return errors.New("用户已阻断异常变更的主机指纹握手")
			}
			if dec == HostKeyTrustPersist {
				return v.persist(ctx, core.KnownHostRecord{
					HostPort:          hostPort,
					KeyType:           keyType,
					FingerprintSHA256: fp,
					PublicKeyBase64:   pubB64,
					FirstSeenAt:       rec.FirstSeenAt,
				})
			}
			return nil
		}
	}

	// First-time unknown host (TOFU)
	if v.onPrompt == nil {
		return fmt.Errorf("未知主机指纹待确认 (%s %s)", hostPort, fp)
	}
	dec, err := v.onPrompt(ctx, HostKeyPrompt{
		HostPort:    hostPort,
		KeyType:     keyType,
		Fingerprint: fp,
		Mismatch:    false,
	})
	if err != nil {
		return err
	}
	if dec != HostKeyTrustOnce && dec != HostKeyTrustPersist {
		return errors.New("已取消首次连接主机指纹授权")
	}
	if dec == HostKeyTrustPersist && v.store != nil {
		return v.persist(ctx, core.KnownHostRecord{
			HostPort:          hostPort,
			KeyType:           keyType,
			FingerprintSHA256: fp,
			PublicKeyBase64:   pubB64,
		})
	}
	return nil
}

func (v *HostKeyVerifier) persist(ctx context.Context, record core.KnownHostRecord) error {
	if err := v.store.UpsertKnownHost(ctx, record); err != nil {
		return err
	}
	if v.OnPersisted != nil {
		if saved, ok, err := v.store.GetKnownHost(ctx, record.HostPort); err == nil && ok {
			v.OnPersisted(saved)
		}
	}
	return nil
}

func normalizeHostPort(hostname string, remote net.Addr) string {
	if hostname != "" {
		if h, p, err := net.SplitHostPort(hostname); err == nil {
			if p == "22" {
				return h + ":22"
			}
			return net.JoinHostPort(h, p)
		}
		return hostname + ":22"
	}
	if remote != nil {
		return remote.String()
	}
	return "unknown:22"
}
