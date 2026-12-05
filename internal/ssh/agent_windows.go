//go:build windows

package ssh

import (
	"errors"
	"io"
	"net"
	"os"
	"time"

	"golang.org/x/crypto/ssh/agent"
)

const windowsOpenSSHPipe = `\\.\pipe\openssh-ssh-agent`

// serialPipeRW intentionally omits io.Closer so golang.org/x/crypto/ssh/agent.NewClient
// runs in synchronous single-flight request mode, avoiding Win32 synchronous pipe deadlocks.
type serialPipeRW struct {
	r io.Reader
	w io.Writer
}

func (s serialPipeRW) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s serialPipeRW) Write(p []byte) (int, error) { return s.w.Write(p) }

func openLocalSSHAgent() (agent.ExtendedAgent, func(), error) {
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if conn, err := net.DialTimeout("unix", sock, 2*time.Second); err == nil {
			return agent.NewClient(conn), func() { _ = conn.Close() }, nil
		}
	}

	f, err := os.OpenFile(windowsOpenSSHPipe, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, errors.New("未检测到 Windows OpenSSH Agent 命名管道 (\\\\.\\pipe\\openssh-ssh-agent)，请在系统服务中启动 OpenSSH Authentication Agent")
	}
	cli := agent.NewClient(serialPipeRW{r: f, w: f})
	return cli, func() { _ = f.Close() }, nil
}
