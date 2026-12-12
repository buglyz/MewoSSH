package sftp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"
	"unicode/utf8"
)

const tailWindow = 128 << 10
const tailOverlap = 96

// Reopen the path at each sample, not just at startup: a log may be
// replaced under the same name. Verify a small overlap before appending.
type tailCursor struct {
	offset  int64
	anchor  []byte
	started bool
}

func (cur *tailCursor) read(s *Service, path string) (data []byte, reset bool, err error) {
	st, err := s.LstatRemote(path)
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() || st.Size() < 0 {
		return nil, false, ErrNotRegular
	}
	f, err := s.client.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	size := st.Size()
	reset = !cur.started || size < cur.offset || size-cur.offset > tailWindow
	start := cur.offset - int64(len(cur.anchor))
	if reset {
		start = max(0, size-tailWindow)
	}
	read := func() ([]byte, error) {
		buf := make([]byte, size-start)
		if len(buf) > 0 {
			n, err := f.ReadAt(buf, start)
			if n != len(buf) {
				return nil, io.ErrUnexpectedEOF
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
		}
		return buf, nil
	}
	raw, err := read()
	if err != nil {
		return nil, false, err
	}
	if !reset && !bytes.HasPrefix(raw, cur.anchor) {
		reset = true
		start = max(0, size-tailWindow)
		raw, err = read()
		if err != nil {
			return nil, false, err
		}
	}
	data = raw
	if !reset {
		data = raw[len(cur.anchor):]
	} else if start > 0 {
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			data = raw[i+1:]
		} else {
			for len(data) > 0 && !utf8.RuneStart(data[0]) {
				data = data[1:]
			}
		}
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, false, ErrBinaryFile
	}
	// Complete a partial UTF-8 character with bytes from the next poll.
	for i := max(0, len(data)-3); i < len(data); i++ {
		if utf8.RuneStart(data[i]) && !utf8.FullRune(data[i:]) {
			missing := len(data) - i
			data = data[:i]
			size -= int64(missing)
			raw = raw[:len(raw)-missing]
			break
		}
	}
	if !utf8.Valid(data) {
		return nil, false, ErrBinaryFile
	}
	cur.offset, cur.started = size, true
	cur.anchor = bytes.Clone(raw[max(0, len(raw)-tailOverlap):])
	return data, reset, nil
}

func (s *Service) FollowText(ctx context.Context, path string, receive func(text string, reset bool)) error {
	return s.WithTransfer(ctx, func(ctx context.Context, ftp *Service) error {
		var cursor tailCursor
		missing := 0
		for {
			chunk, reset, err := cursor.read(ftp, path)
			switch {
			case err == nil:
				missing = 0
				if reset || len(chunk) > 0 {
					receive(string(chunk), reset)
				}
			case cursor.started && missing < 5 && (errors.Is(err, os.ErrNotExist) || errors.Is(err, io.ErrUnexpectedEOF)):
				missing++
			default:
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	})
}
