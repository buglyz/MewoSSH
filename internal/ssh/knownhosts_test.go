package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mewossh/internal/storage"

	gossh "golang.org/x/crypto/ssh"
)

type observedHostKeyWait struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *observedHostKeyWait) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestCanceledHostKeyPromptDoesNotCancelAnIndependentWaiter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	first, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	firstPrompt := make(chan struct{})
	var firstCall sync.Once
	verifier := NewHostKeyVerifier(nil, func(promptCtx context.Context, _ HostKeyPrompt) (HostKeyDecision, error) {
		leader := false
		firstCall.Do(func() {
			leader = true
			close(firstPrompt)
		})
		if leader {
			<-promptCtx.Done()
			return HostKeyReject, promptCtx.Err()
		}
		return HostKeyTrustOnce, nil
	})
	firstDone := make(chan error, 1)
	go func() { firstDone <- verifier.Callback(first)("fixture:22", nil, key) }()
	select {
	case <-firstPrompt:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	other := &observedHostKeyWait{Context: ctx, waiting: make(chan struct{})}
	otherDone := make(chan error, 1)
	go func() { otherDone <- verifier.Callback(other)("fixture:22", nil, key) }()
	select {
	case <-other.waiting:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancelFirst()
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("original request should stop: %v", err)
	}
	select {
	case err := <-otherDone:
		if err != nil {
			t.Fatalf("another connection should get its own verification after the canceled prompt: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestConcurrentHostKeyDecisionsStayBoundToPresentedKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st, err := storage.Open(ctx, filepath.Join(t.TempDir(), "known_hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	genKey := func() gossh.PublicKey {
		t.Helper()
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		key, err := gossh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	first, second := genKey(), genKey()
	firstPrompt, differentPrompt := make(chan HostKeyPrompt, 1), make(chan HostKeyPrompt, 1)
	allowFirst := make(chan struct{})
	verifier := NewHostKeyVerifier(st, func(ctx context.Context, prompt HostKeyPrompt) (HostKeyDecision, error) {
		if prompt.Fingerprint == gossh.FingerprintSHA256(first) {
			firstPrompt <- prompt
			select {
			case <-allowFirst:
				return HostKeyTrustPersist, nil
			case <-ctx.Done():
				return HostKeyReject, ctx.Err()
			}
		}
		differentPrompt <- prompt
		return HostKeyReject, nil
	})
	verify := verifier.Callback(ctx)
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() { firstDone <- verify("fixture:22", nil, first) }()
	select {
	case <-firstPrompt:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { secondDone <- verify("fixture:22", nil, second) }()
	select {
	case <-differentPrompt:
		t.Fatal("a concurrent key was checked before the decision for this host committed")
	case <-time.After(30 * time.Millisecond):
	}
	close(allowFirst)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err == nil {
		t.Fatal("the second key inherited trust for the first key")
	}
	select {
	case prompt := <-differentPrompt:
		if !prompt.Mismatch || prompt.OldFingerprint != gossh.FingerprintSHA256(first) {
			t.Fatalf("different key was not checked as a mismatch: %+v", prompt)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
