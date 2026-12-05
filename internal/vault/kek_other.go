//go:build !windows

package vault

import (
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
)

func deviceKEKPath(dir string) string {
	return filepath.Join(dir, "device.kek")
}

func loadOrCreateDeviceKEK(dir string) ([]byte, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := deviceKEKPath(dir)
	if raw, err := os.ReadFile(p); err == nil && len(raw) == 32 {
		return raw, nil
	}
	kek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, kek); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, kek, 0o600); err != nil {
		clear(kek)
		return nil, err
	}
	return kek, nil
}

func removeDeviceKEK(dir string) error {
	err := os.Remove(deviceKEKPath(dir))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
