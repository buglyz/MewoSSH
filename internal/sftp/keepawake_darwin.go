//go:build darwin

package sftp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

type darwinWakeBackend struct {
	cmd *exec.Cmd
}

func newPlatformWakeBackend() wakeBackend {
	return &darwinWakeBackend{}
}

func (b *darwinWakeBackend) acquire() error {
	if b.cmd != nil {
		// The previous stop failed; keep ownership of that helper.
		return nil
	}
	// Tie the idle sleep assertion to this process, including on a crash.
	cmd := exec.Command("caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("sftp: start caffeinate: %w", err)
	}
	b.cmd = cmd
	return nil
}

func (b *darwinWakeBackend) release() error {
	cmd := b.cmd
	if cmd == nil {
		return nil
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("sftp: stop caffeinate: %w", err)
	}
	b.cmd = nil
	if err := cmd.Wait(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signal() == syscall.SIGKILL {
				return nil
			}
		}
		return fmt.Errorf("sftp: reap caffeinate: %w", err)
	}
	return nil
}

func (b *darwinWakeBackend) close() error {
	return b.release()
}
