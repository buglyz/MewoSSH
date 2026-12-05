package ssh

import (
	"errors"
	"io"
	"sync"

	gossh "golang.org/x/crypto/ssh"
)

type windowChangeMsg struct {
	Columns uint32
	Rows    uint32
	WidthPx uint32
	HeightPx uint32
}

// PTYConn bridges an *gossh.Session PTY to mygo/plugins/terminal.Options.Conn
// with bounded write queueing (preventing UI main-thread stalls) and pixel-accurate resize.
type PTYConn struct {
	session *gossh.Session
	stdout  io.Reader
	stdin   io.WriteCloser

	writeCh chan []byte
	closed  chan struct{}
	once    sync.Once
}

func OpenPTYSession(client *gossh.Client, cols, rows int, initialDir string) (*PTYConn, error) {
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 30
	}

	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}

	modes := gossh.TerminalModes{
		gossh.ECHO:          1,
		gossh.TTY_OP_ISPEED: 115200,
		gossh.TTY_OP_OSPEED: 115200,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		_ = sess.Close()
		return nil, err
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}

	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		return nil, err
	}

	p := &PTYConn{
		session: sess,
		stdout:  io.MultiReader(stdout, stderr),
		stdin:   stdin,
		writeCh: make(chan []byte, 256),
		closed:  make(chan struct{}),
	}
	go p.pumpWrites()

	if initialDir != "" && initialDir != "~" {
		_, _ = p.Write([]byte("cd " + shellQuote(initialDir) + "\r"))
	}
	return p, nil
}

func (p *PTYConn) pumpWrites() {
	for {
		select {
		case <-p.closed:
			return
		case chunk := <-p.writeCh:
			if len(chunk) > 0 {
				_, _ = p.stdin.Write(chunk)
			}
		}
	}
}

func (p *PTYConn) Read(b []byte) (int, error) {
	return p.stdout.Read(b)
}

func (p *PTYConn) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	select {
	case <-p.closed:
		return 0, errors.New("pty session closed")
	case p.writeCh <- cp:
		return len(b), nil
	}
}

func (p *PTYConn) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	return p.session.WindowChange(rows, cols)
}

func (p *PTYConn) ResizePixels(cols, rows, cellW, cellH int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	_, err := p.session.SendRequest("window-change", false, gossh.Marshal(&windowChangeMsg{
		Columns:  uint32(cols),
		Rows:     uint32(rows),
		WidthPx:  uint32(cols * max(cellW, 1)),
		HeightPx: uint32(rows * max(cellH, 1)),
	}))
	return err
}

func (p *PTYConn) Close() error {
	var err error
	p.once.Do(func() {
		close(p.closed)
		_ = p.stdin.Close()
		err = p.session.Close()
	})
	return err
}

func shellQuote(s string) string {
	return "'" + replaceSingleQuotes(s) + "'"
}

func replaceSingleQuotes(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			out = append(out, '\'', '\\', '\'', '\'')
		} else {
			out = append(out, s[i])
		}
	}
	return string(out)
}
