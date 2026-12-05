package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
	mewossh "mewossh/internal/ssh"

	gossh "golang.org/x/crypto/ssh"
)

func TestHostDraftRejectsInvalidEndpointsAndPreservesStoredFields(t *testing.T) {
	before := core.Connection{ID: "saved", Host: "example.test", MonitorEnabled: true, SortOrder: 12,
		KeepAliveSec: 30, CredentialSecretID: "existing-password"}
	catalog := dialCatalog{connections: []core.Connection{before}}
	form := HostFormState{EditingID: before.ID, Host: "[::1]", Port: "7", AuthTypeIdx: 1, KeepAlive: true}
	got, _, err := parseHostDraft(form, catalog)
	if err != nil || got.Host != "::1" || got.Port != 7 || got.KeepAliveSec != 30 ||
		got.CredentialSecretID != before.CredentialSecretID || !got.MonitorEnabled || got.SortOrder != 12 {
		t.Fatalf("parse draft = %+v, %v", got, err)
	}
	for _, mutate := range []func(*HostFormState){
		func(f *HostFormState) { f.Port = "65536" },
		func(f *HostFormState) { f.Host = "https://example.test" },
		func(f *HostFormState) { f.ProxyID = "deleted" },
		func(f *HostFormState) { f.JumpHost = "shell://bad-hop" },
		func(f *HostFormState) { f.JumpHost = "saved" },
		func(f *HostFormState) { f.TOTPSeedInput = "invalid seed,!" },
	} {
		bad := form
		mutate(&bad)
		if _, _, err := parseHostDraft(bad, catalog); err == nil {
			t.Fatalf("accepted invalid draft: %+v", bad)
		}
	}
	route := []mewossh.ResolvedHop{{Conn: core.Connection{ID: "jump", Name: "jump"}}, {Conn: core.Connection{ID: "saved", Name: "server"}}}
	if got := authConnectionID(route, "jump"); got != "jump" {
		t.Fatalf("matched interactive hop = %q", got)
	}
	route[1].Conn.Name = "jump"
	if got := authConnectionID(route, "jump"); got != "" {
		t.Fatalf("matched ambiguous credential to %q", got)
	}
}

func TestHostProbeUsesDraftCredentialsWithoutSaving(t *testing.T) {
	ctx := context.Background()
	c, err := NewController(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	callbacks := make(chan func(), 8)
	c.postUITest = func(fn func()) { callbacks <- fn }

	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &gossh.ServerConfig{PasswordCallback: func(_ gossh.ConnMetadata, value []byte) (*gossh.Permissions, error) {
		if string(value) != "probe-only" {
			return nil, errors.New("test received the wrong credential")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
		session, _, _, err := gossh.NewServerConn(raw, config)
		if err == nil {
			_ = session.Wait()
		}
	}()
	addr := listener.Addr().(*net.TCPAddr)
	pub := signer.PublicKey()
	if err := c.Store.UpsertKnownHost(ctx, core.KnownHostRecord{HostPort: addr.String(), KeyType: pub.Type(),
		FingerprintSHA256: gossh.FingerprintSHA256(pub), PublicKeyBase64: base64.StdEncoding.EncodeToString(pub.Marshal())}); err != nil {
		t.Fatal(err)
	}
	saved, err := c.Store.SaveConnectionWithCredentials(ctx, c.Vault, core.Connection{
		Name: "loopback", Host: "127.0.0.1", Port: addr.Port, Username: "tester", AuthType: core.AuthPassword,
	}, []byte("persisted"), nil)
	if err != nil {
		t.Fatal(err)
	}
	c.ReloadAllFromDB(ctx)
	c.OpenEditHostModal(saved)
	c.HostForm.PasswordInput = "probe-only"
	c.HostForm.Port = strconv.Itoa(addr.Port)
	c.runHostFormAction(true, false)
	deadline := time.After(5 * time.Second)
	for c.HostForm.Testing {
		select {
		case fn := <-callbacks:
			fn()
		case <-deadline:
			t.Fatal("SSH probe did not finish")
		}
	}
	if !c.HostForm.TestOK || !strings.Contains(c.HostForm.TestMsg, "连接成功") {
		t.Fatalf("probe failed: %s", c.HostForm.TestMsg)
	}
	data, err := c.Store.GetSecret(ctx, c.Vault, saved.CredentialSecretID, core.SecretPassword)
	if err != nil || string(data) != "persisted" {
		t.Fatalf("probe changed the saved credential (read error: %v)", err)
	}
}
