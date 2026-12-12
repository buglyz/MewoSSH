// Package audit writes and verifies the local, hash-chained JSONL audit log.
package audit

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"mewossh/internal/vault"
)

const (
	FileName    = "mcp-audit.jsonl"
	genesisHash = "0000000000000000000000000000000000000000000000000000000000000000"
)

type Entry struct {
	Seq        uint64   `json:"seq"`
	Timestamp  string   `json:"timestamp"`
	Source     string   `json:"source"`
	Action     string   `json:"action"`
	SessionID  string   `json:"session_id"`
	Host       string   `json:"host"`
	Summary    string   `json:"summary"`
	EnvKeys    []string `json:"env_keys"`
	StdinBytes int      `json:"stdin_bytes"`
	ExitCode   int      `json:"exit_code"`
	Error      string   `json:"error"`
	PrevHash   string   `json:"prev_hash"`
	Hash       string   `json:"hash,omitempty"`
}

// Logger appends under a file lock shared by the desktop, CLI and MCP processes.
type Logger struct {
	path     string
	mu       sync.Mutex
	verified verifiedPrefix
}

func NewLogger(path string) *Logger {
	return &Logger{path: path}
}

// A process-local checkpoint is published only after the locked file was
// verified and synced. Re-read every prefix byte before trusting it: length
// or timestamps alone would allow an in-place edit to evade verification.
type verifiedPrefix struct {
	size   int64
	digest []byte
	count  int
	last   string
}

func (l *Logger) verifyForAppend(f *os.File, h hash.Hash) (VerifyResult, string, error) {
	start, last := 0, genesisHash
	if cached := l.verified; cached.size > 0 {
		n, err := io.CopyN(h, f, cached.size)
		if err != nil && err != io.EOF {
			return VerifyResult{}, "", err
		}
		if n == cached.size && bytes.Equal(h.Sum(nil), cached.digest) {
			start, last = cached.count, cached.last
		} else {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return VerifyResult{}, "", err
			}
			h.Reset()
		}
	}
	return verifyFrom(io.TeeReader(f, h), start, last, nil)
}

// Append verifies and extends the chain while holding the same exclusive lock.
func (l *Logger) Append(entry Entry) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return Entry{}, err
	}
	defer f.Close() // The OS also releases the file lock on close.
	if err := lockAuditFile(f, true); err != nil {
		return Entry{}, err
	}
	prefix := sha256.New()
	result, lastHash, err := l.verifyForAppend(f, prefix)
	if err != nil {
		return Entry{}, err
	}
	if !result.Valid {
		return Entry{}, &chainIssue{result.BrokenAtSeq, result.Reason}
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return Entry{}, err
	}

	entry.Seq = uint64(result.Count) + 1
	entry.PrevHash = lastHash
	entry.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	entry.Summary = vault.SanitizeLogText(entry.Summary)
	entry.Error = vault.SanitizeLogText(entry.Error)
	var keys []string
	for _, raw := range entry.EnvKeys {
		key, _, _ := strings.Cut(raw, "=")
		if key = strings.TrimSpace(key); key != "" {
			keys = append(keys, key)
		}
	}
	entry.EnvKeys = keys
	hash, err := entryHash(entry)
	if err != nil {
		return Entry{}, err
	}
	entry.Hash = hash
	line, err := json.Marshal(entry)
	if err != nil {
		return Entry{}, err
	}

	line = append(line, '\n')
	if _, err := f.Write(line); err != nil {
		return Entry{}, err
	}
	if err := f.Sync(); err != nil {
		return Entry{}, err
	}
	_, _ = prefix.Write(line)
	l.verified = verifiedPrefix{size: size + int64(len(line)), digest: prefix.Sum(nil), count: result.Count + 1, last: entry.Hash}
	return entry, nil
}

func entryHash(entry Entry) (string, error) {
	entry.Hash = "" // omitted from the canonical, struct-ordered JSON payload
	payload, err := json.Marshal(entry)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

type QueryFilter struct {
	Host, Source string
	Limit        int // Nonpositive means no limit.
}

// Query returns matching entries newest-first in append order.
func Query(path string, f QueryFilter) ([]Entry, error) {
	rows := entryWindow{filter: f}
	err := readAuditFile(path, func(r io.Reader) error {
		return walkEntries(r, rows.add)
	})
	if err != nil {
		return nil, err
	}
	return rows.newest(), nil
}

type entryWindow struct {
	filter  QueryFilter
	entries []Entry
	next    int
}

func (w *entryWindow) add(e Entry) error {
	f := w.filter
	if (f.Host != "" && e.Host != f.Host) || (f.Source != "" && e.Source != f.Source) {
		return nil
	}
	if f.Limit <= 0 || len(w.entries) < f.Limit {
		w.entries = append(w.entries, e)
	} else {
		w.entries[w.next] = e
		w.next = (w.next + 1) % len(w.entries)
	}
	return nil
}

func (w *entryWindow) newest() []Entry {
	n := len(w.entries)
	newest := make([]Entry, 0, n)
	for i := n - 1; i >= 0; i-- {
		newest = append(newest, w.entries[(w.next+i)%n])
	}
	return newest
}

type VerifyResult struct {
	Valid       bool
	Count       int    // Number of verified entries before the first break.
	BrokenAtSeq uint64 // Expected sequence at the first break; zero if valid.
	Reason      string
}

// VerifyChain checks sequence, linkage, and the canonical hash of every entry.
// A missing file is a valid empty chain.
func VerifyChain(path string) (VerifyResult, error) {
	var result VerifyResult
	err := readAuditFile(path, func(r io.Reader) (err error) {
		result, _, err = verify(r, nil)
		return err
	})
	return result, err
}

// VerifyAndQuery returns rows from the same locked snapshot as the chain
// status. On tampering, only entries preceding the break are returned.
func VerifyAndQuery(path string, f QueryFilter) (VerifyResult, []Entry, error) {
	rows := entryWindow{filter: f}
	var result VerifyResult
	err := readAuditFile(path, func(r io.Reader) (err error) {
		result, _, err = verify(r, rows.add)
		return err
	})
	return result, rows.newest(), err
}

func verify(r io.Reader, visit func(Entry) error) (VerifyResult, string, error) {
	return verifyFrom(r, 0, genesisHash, visit)
}

func verifyFrom(r io.Reader, start int, lastHash string, visit func(Entry) error) (VerifyResult, string, error) {
	result := VerifyResult{Count: start}
	err := walkEntriesFrom(r, uint64(start)+1, func(e Entry) error {
		seq := uint64(result.Count) + 1
		if e.Seq != seq {
			return &chainIssue{seq, "sequence discontinuity"}
		}
		if e.PrevHash != lastHash {
			return &chainIssue{seq, "previous hash mismatch"}
		}
		hash, err := entryHash(e)
		if err != nil {
			return err
		}
		if e.Hash != hash {
			return &chainIssue{seq, "entry hash mismatch"}
		}
		result.Count++
		lastHash = e.Hash
		if visit != nil {
			return visit(e)
		}
		return nil
	})
	var issue *chainIssue
	switch {
	case err == nil:
		result.Valid = true
	case errors.As(err, &issue):
		result.BrokenAtSeq, result.Reason = issue.seq, issue.reason
		err = nil
	}
	return result, lastHash, err
}

type chainIssue struct {
	seq    uint64
	reason string
}

func (e *chainIssue) Error() string {
	return fmt.Sprintf("audit entry %d: %s", e.seq, e.reason)
}

func readAuditFile(path string, read func(io.Reader) error) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return read(strings.NewReader(""))
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockAuditFile(f, false); err != nil {
		return err
	}
	return read(f)
}

func walkEntries(r io.Reader, visit func(Entry) error) error {
	return walkEntriesFrom(r, 1, visit)
}

func walkEntriesFrom(r io.Reader, seq uint64, visit func(Entry) error) error {
	reader := bufio.NewReaderSize(r, 64*1024)
	for ; ; seq++ {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			if len(line) != 0 {
				return &chainIssue{seq, "truncated JSONL record"}
			}
			return nil
		}
		if err != nil {
			return err
		}
		var entry *Entry
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&entry); err != nil || entry == nil ||
			len(bytes.TrimSpace(line[dec.InputOffset():])) != 0 {
			return &chainIssue{seq, "invalid JSONL entry"}
		}
		if err := visit(*entry); err != nil {
			return err
		}
	}
}
