package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func appendEntry(t *testing.T, l *Logger, e Entry) Entry {
	t.Helper()
	got, err := l.Append(e)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAppendReopenAndQuery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp-audit.jsonl")
	logger := NewLogger(path)
	input := Entry{
		Seq: 20, Hash: "caller-hash", PrevHash: "caller-prev", Timestamp: "caller-time",
		Source: "mcp", Action: "exec", SessionID: "s1", Host: "db",
		Summary:    "connect socks5://user:proxy-secret@example.invalid:1080",
		EnvKeys:    []string{"TOKEN=private=value", "PATH", " TZ=Asia/Tokyo ", "=empty-name"},
		StdinBytes: 12, ExitCode: 7, Error: "error https://user:error-secret@example.invalid",
	}
	first := appendEntry(t, logger, input)
	if first.Seq != 1 || first.PrevHash != genesisHash || len(first.Hash) != 64 ||
		first.SessionID != input.SessionID || first.StdinBytes != input.StdinBytes || first.ExitCode != input.ExitCode {
		t.Fatalf("first entry = %+v", first)
	}
	parsed, err := time.Parse(time.RFC3339Nano, first.Timestamp)
	if err != nil || parsed.Location() != time.UTC || !strings.HasSuffix(first.Timestamp, "Z") {
		t.Errorf("timestamp = %q, %v", first.Timestamp, err)
	}
	if !slices.Equal(first.EnvKeys, []string{"TOKEN", "PATH", "TZ"}) || input.EnvKeys[0] != "TOKEN=private=value" {
		t.Errorf("keys = %q, original keys = %q", first.EnvKeys, input.EnvKeys)
	}
	if first.Summary != "connect socks5://user:[REDACTED]@example.invalid:1080" ||
		first.Error != "error https://user:[REDACTED]@example.invalid" {
		t.Errorf("URL sanitization: %+v", first)
	}
	// Derive the hash from the persisted fields and exclude only Hash.
	payload := first
	payload.Hash = ""
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if first.Hash != hex.EncodeToString(sum[:]) || bytes.Contains(body, []byte(`"hash":`)) {
		t.Errorf("noncanonical entry hash: %s", first.Hash)
	}

	second := appendEntry(t, logger, Entry{Source: "cli", Host: "web"})
	reopened := NewLogger(path)
	third := appendEntry(t, reopened, Entry{Source: "mcp", Host: "db"})
	fourth := appendEntry(t, reopened, Entry{Source: "ai", Host: "db"})
	fifth := appendEntry(t, reopened, Entry{Source: "mcp", Host: "db"})
	if third.Seq != 3 || third.PrevHash != second.Hash || fifth.PrevHash != fourth.Hash {
		t.Fatalf("chain after reopen: third %+v, fifth %+v", third, fifth)
	}
	for _, tc := range []struct {
		filter QueryFilter
		want   []uint64
	}{
		{QueryFilter{}, []uint64{5, 4, 3, 2, 1}},
		{QueryFilter{Host: "db", Source: "mcp", Limit: 2}, []uint64{5, 3}},
		{QueryFilter{Host: "db", Limit: 1}, []uint64{5}},
		{QueryFilter{Source: "cli"}, []uint64{2}},
		{QueryFilter{Host: "other"}, nil},
	} {
		got, err := Query(path, tc.filter)
		var seqs []uint64
		for _, e := range got {
			seqs = append(seqs, e.Seq)
		}
		if err != nil || !slices.Equal(seqs, tc.want) {
			t.Errorf("Query(%+v) = %v, %v; want %v", tc.filter, seqs, err, tc.want)
		}
	}
	result, err := VerifyChain(path)
	if err != nil || result != (VerifyResult{Valid: true, Count: 5}) {
		t.Fatalf("VerifyChain = %+v, %v", result, err)
	}
	persisted, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private=value", "Asia/Tokyo", "empty-name", "proxy-secret", "error-secret"} {
		if bytes.Contains(persisted, []byte(secret)) {
			t.Errorf("persisted secret %q", secret)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("audit file permissions = %o, want 600", got)
		}
	}
}

func TestVerifyMissingChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp-audit.jsonl")
	got, err := VerifyChain(path)
	if err != nil || got != (VerifyResult{Valid: true}) {
		t.Errorf("VerifyChain absent log = %+v, %v", got, err)
	}
	entries, err := Query(path, QueryFilter{})
	if err != nil || len(entries) != 0 {
		t.Errorf("Query absent log = %+v, %v", entries, err)
	}
}

func TestVerifyDetectsTampering(t *testing.T) {
	origin := filepath.Join(t.TempDir(), "mcp-audit.jsonl")
	l := NewLogger(origin)
	appendEntry(t, l, Entry{Source: "mcp", Summary: "first"})
	appendEntry(t, l, Entry{Source: "cli", Summary: "second"})
	appendEntry(t, l, Entry{Source: "ai", Summary: "third"})
	data, err := os.ReadFile(origin)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	for _, tc := range []struct {
		name string
		body []byte
		seq  uint64
	}{
		{"one-byte edit", bytes.Replace(data, []byte(`"summary":"second"`), []byte(`"summary":"Second"`), 1), 2},
		{"middle line removed", bytes.Join([][]byte{lines[0], lines[2]}, nil), 2},
		{"second and third swapped", bytes.Join([][]byte{lines[0], lines[2], lines[1]}, nil), 2},
		{"truncated JSON", data[:len(data)-5], 3},
		{"malformed JSON line", bytes.Join([][]byte{lines[0], []byte("{\"seq\":2\n"), lines[2]}, nil), 2},
		{"unknown field added", bytes.Replace(data, []byte(`"summary":"second"`), []byte(`"summary":"second","unhashed":"extra"`), 1), 2},
		{"previous hash mismatch", bytes.Replace(data, []byte(genesisHash), []byte("f"+genesisHash[1:]), 1), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mcp-audit.jsonl")
			if err := os.WriteFile(path, tc.body, 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := VerifyChain(path)
			if err != nil || result.Valid || result.Count != int(tc.seq)-1 || result.BrokenAtSeq != tc.seq || result.Reason == "" {
				t.Fatalf("VerifyChain = %+v, %v; want a break at %d", result, err, tc.seq)
			}
			if _, err := NewLogger(path).Append(Entry{Source: "mcp"}); err == nil {
				t.Error("append accepted a broken chain")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, tc.body) {
				t.Fatalf("failed append changed the audit file: %v", err)
			}
		})
	}
}

func TestConcurrentAppends(t *testing.T) {
	const n = 16
	path := filepath.Join(t.TempDir(), "mcp-audit.jsonl")
	writers := []*Logger{NewLogger(path), NewLogger(path), NewLogger(path)}
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			_, err := writers[i%len(writers)].Append(Entry{Source: "ai", Summary: "concurrent event"})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	result, err := VerifyChain(path)
	if err != nil || result != (VerifyResult{Valid: true, Count: n}) {
		t.Fatalf("VerifyChain after concurrent appends = %+v, %v", result, err)
	}
}

func TestLargeAuditLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp-audit.jsonl")
	long := strings.Repeat("日志", 16000)
	appendEntry(t, NewLogger(path), Entry{Summary: long})
	if reopened := appendEntry(t, NewLogger(path), Entry{Summary: "next"}); reopened.Seq != 2 {
		t.Fatalf("unexpected reopen sequence: %d", reopened.Seq)
	}
	got, err := Query(path, QueryFilter{})
	if err != nil || len(got) != 2 || got[1].Summary != long {
		t.Fatalf("large line query: %d entries, %v", len(got), err)
	}
}

func TestCachedAppendDetectsTamperingAndValidatesOtherWriters(t *testing.T) {
	file := filepath.Join(t.TempDir(), FileName)
	l := NewLogger(file)
	appendEntry(t, l, Entry{Summary: "first"})
	appendEntry(t, NewLogger(file), Entry{Summary: "other"})
	if got := appendEntry(t, l, Entry{Summary: "third"}); got.Seq != 3 {
		t.Fatal(got.Seq)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Replace(data, []byte("first"), []byte("First"), 1)
	if err = os.WriteFile(file, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Append(Entry{Summary: "rejected"}); err == nil {
		t.Fatal("trusted altered prefix")
	}
	if err = os.WriteFile(file, append(data, []byte("{bad}\\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Append(Entry{}); err == nil || !strings.Contains(err.Error(), "entry 4") {
		t.Fatalf("invalid tail: %v", err)
	}
}
