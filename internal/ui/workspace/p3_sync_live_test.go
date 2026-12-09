package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	mewosync "mewossh/internal/sync"
	"mewossh/internal/vault"
)

// Opt in with MEWOCLOUD_API_EXE set to the sibling repository's built API.
// All server and client state lives in this test's disposable TMP directory.
func TestP3LiveMewoCloudAPI(t *testing.T) {
	exe := os.Getenv("MEWOCLOUD_API_EXE")
	if exe == "" {
		t.Skip("set MEWOCLOUD_API_EXE to run the real cross-repo API test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	endpoint := p3StartAPI(t, ctx, exe)
	a, err := mewosync.NewMewoCloudProvider(endpoint, nil)
	p3Must(t, err)
	b, err := mewosync.NewMewoCloudProvider(endpoint, nil)
	p3Must(t, err)
	const email, password = "p3-live@example.test", "Live-MewoCloud-account-fixture"
	sa, err := a.Register(ctx, email, password, "P3 Live", "Client A", "windows")
	p3Must(t, err)
	sb, err := b.Login(ctx, email, password, "Client B", "darwin")
	p3Must(t, err)
	if sa.DeviceID == sb.DeviceID || sa.User.ID != sb.User.ID {
		t.Fatal("expected two devices under the same registered account")
	}

	storeA, vaultA := p3Store(t)
	storeB, vaultB := p3Store(t)
	ea := mewosync.NewEngine(storeA, vaultA, mewosync.SyncConfig{Backend: mewosync.BackendMewoCloud, DeviceID: sa.DeviceID}, a)
	eb := mewosync.NewEngine(storeB, vaultB, mewosync.SyncConfig{Backend: mewosync.BackendMewoCloud, DeviceID: sb.DeviceID}, b)
	const passphrase, secret, host = "Live E2EE passphrase fixture", "Live-SSH-secret-fixture", "198.51.100.67"
	recovery, err := ea.Initialize(ctx, passphrase)
	p3Must(t, err)
	if recovery == "" {
		t.Fatal("envelope initialization did not produce a recovery key")
	}
	p3Must(t, eb.UnlockWithPassphrase(ctx, passphrase))
	id, err := storeA.PutSecret(ctx, vaultA, "", core.SecretPassword, []byte(secret))
	p3Must(t, err)
	conn, err := storeA.SaveConnection(ctx, core.Connection{Name: "P3 gateway", Host: host,
		Port: 22, Username: "ops", AuthType: core.AuthPassword, CredentialSecretID: id})
	p3Must(t, err)
	p3Must(t, ea.SyncOnce(ctx))
	wire, err := b.Pull(ctx, 0, 200)
	p3Must(t, err)
	wireKinds := map[string]bool{}
	for _, data := range wire.Records {
		ciphertext, err := base64.StdEncoding.DecodeString(data.CiphertextB64)
		p3Must(t, err)
		if len(ciphertext) < 16 || bytes.Contains(ciphertext, []byte(secret)) ||
			bytes.Contains(ciphertext, []byte(host)) || data.EntityID == id || data.EntityID == conn.ID {
			t.Fatal("the API returned plaintext or a local record identifier")
		}
		wireKinds[data.EntityType] = true
	}
	if !wireKinds["connection"] || !wireKinds["secret"] {
		t.Fatal("real API missing the encrypted connection or credential record")
	}
	p3Must(t, eb.SyncOnce(ctx))
	pulled := p3Connection(t, storeB, conn.ID)
	if pulled.Host != host || pulled.CredentialSecretID != id {
		t.Fatal("client B did not pull the matching connection and credential reference")
	}
	p3AssertSecret(t, storeB, vaultB, id, core.SecretPassword, secret)

	pulled.Port = 2222
	_, err = storeB.SaveConnection(ctx, pulled)
	p3Must(t, err)
	conn.Port = 2201
	_, err = storeA.SaveConnection(ctx, conn)
	p3Must(t, err)
	events, err := b.SubscribeEvents(ctx)
	p3Must(t, err)
	p3Must(t, ea.SyncOnce(ctx))
	select {
	case event := <-events:
		if event.ServerRev <= 0 || event.OriginDeviceID != sa.DeviceID {
			t.Fatal("the real API sent the wrong SSE revision or origin")
		}
	case <-ctx.Done():
		t.Fatal("the real API did not notify the other device")
	}
	p3Must(t, eb.SyncOnce(ctx))
	conflicts, err := eb.ListConflicts(ctx)
	p3Must(t, err)
	if len(conflicts) != 1 || conflicts[0].EntityID != conn.ID || conflicts[0].EntityType != "connection" {
		t.Fatal("divergent edits did not produce a real connection conflict")
	}
	p3Must(t, eb.ResolveConflict(ctx, conflicts[0].ID, mewosync.ResolveUseRemote))
	conflicts, err = eb.ListConflicts(ctx)
	p3Must(t, err)
	if len(conflicts) != 0 || p3Connection(t, storeB, conn.ID).Port != 2201 {
		t.Fatal("accepting the cloud version did not resolve the conflict")
	}

	const label = "P3 live encrypted snapshot"
	snap, err := ea.CreateSnapshot(ctx, label)
	p3Must(t, err)
	raw, err := b.GetSnapshot(ctx, snap.ID)
	p3Must(t, err)
	if raw.Snapshot.Label == label || raw.NonceB64 == "" || raw.CiphertextB64 == "" {
		t.Fatal("snapshot label or contents were sent without encryption")
	}
	views, err := eb.ListSnapshots(ctx)
	p3Must(t, err)
	if len(views) != 1 || views[0].Label != label || views[0].ID != snap.ID {
		t.Fatal("client B did not decrypt the snapshot label")
	}
	pulled.Port = 2299
	_, err = storeB.SaveConnection(ctx, pulled)
	p3Must(t, err)
	_, err = storeB.PutSecret(ctx, vaultB, id, core.SecretPassword, []byte("changed locally"))
	p3Must(t, err)
	p3Must(t, eb.RestoreSnapshot(ctx, snap.ID))
	if p3Connection(t, storeB, conn.ID).Port != 2201 {
		t.Fatal("restoring the encrypted snapshot did not restore the host")
	}
	p3AssertSecret(t, storeB, vaultB, id, core.SecretPassword, secret)
}

func p3StartAPI(t *testing.T, ctx context.Context, bin string) string {
	t.Helper()
	exe, err := filepath.Abs(bin)
	p3Must(t, err)
	dir := t.TempDir()
	processCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(processCtx, exe)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "MEWOCLOUD_ADDR=127.0.0.1:0", "MEWOCLOUD_DATA_DIR="+dir,
		"MEWOCLOUD_JWT_SECRET=", "MEWOCLOUD_CORS_ORIGINS=")
	cmd.Stderr = io.Discard
	output, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}

	listening, drained := make(chan string, 1), make(chan struct{})
	go func() {
		defer close(listening)
		defer close(drained)
		s := bufio.NewScanner(output)
		sent := false
		for s.Scan() {
			var entry struct {
				Msg, Addr string
			}
			if !sent && json.Unmarshal(s.Bytes(), &entry) == nil && entry.Msg == "MewoCloud API listening" {
				listening <- entry.Addr
				sent = true
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-drained
		_ = cmd.Wait() // wait for the isolated process and release its SQLite files
	})
	var address string
	select {
	case address = <-listening:
	case <-time.After(12 * time.Second):
		t.Fatal("isolated MewoCloud API did not start")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" || port == "0" || port == "" {
		t.Fatal("expected the actual ephemeral loopback API address")
	}
	endpoint := "http://" + address
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/v1/health", nil)
	p3Must(t, err)
	res, err := http.DefaultClient.Do(req)
	p3Must(t, err)
	defer res.Body.Close()
	var health struct{ OK bool }
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&health) != nil || !health.OK {
		t.Fatal("isolated MewoCloud API health check failed")
	}
	return endpoint
}

func p3Store(t *testing.T) (*storage.Store, *vault.EnvelopeVault) {
	t.Helper()
	dir := t.TempDir()
	st, err := storage.Open(t.Context(), filepath.Join(dir, "mewossh.db"))
	p3Must(t, err)
	t.Cleanup(func() { _ = st.Close() })
	v := vault.New()
	meta, err := v.InitDeviceMode(dir)
	p3Must(t, err)
	p3Must(t, st.SaveVaultMeta(t.Context(), meta))
	t.Cleanup(v.Lock)
	return st, v
}

func p3Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func p3Connection(t *testing.T, st *storage.Store, id string) core.Connection {
	t.Helper()
	conns, err := st.ListConnections(t.Context())
	p3Must(t, err)
	for _, cn := range conns {
		if cn.ID == id {
			return cn
		}
	}
	t.Fatal("expected connection in SQLite")
	return core.Connection{}
}

func p3AssertSecret(t *testing.T, st *storage.Store, v *vault.EnvelopeVault, id string, kind core.SecretKind, expected string) {
	t.Helper()
	got, err := st.GetSecret(t.Context(), v, id, kind)
	defer clear(got)
	if err != nil || string(got) != expected {
		t.Fatalf("Vault credential mismatch for %s: %v", kind, err)
	}
}
