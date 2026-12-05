//go:build !windows

package ssh

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"golang.org/x/crypto/ssh/agent"
)

func openLocalSSHAgent() (agent.ExtendedAgent, func(), error) {
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil, nil, errors.New("环境变量 SSH_AUTH_SOCK 未设置，无法连接本机 SSH Agent")
	}
	conn, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return nil, nil, fmt.Errorf("连接本机 SSH Agent (%s) 失败: %w", sock, err)
	}
	return agent.NewClient(conn), func() { _ = conn.Close() }, nil
}
