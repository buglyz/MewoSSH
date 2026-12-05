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

func loadDeviceKEK(dir string) ([]byte, error) {
	raw, err := os.ReadFile(deviceKEKPath(dir))
	if err != nil {
		return nil, err
	}
	return checkedDeviceKEK(raw)
}

func loadOrCreateDeviceKEK(dir string) ([]byte, error) {
	if kek, err := loadDeviceKEK(dir); !os.IsNotExist(err) {
		return kek, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	kek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, kek); err != nil {
		return nil, err
	}
	if err := saveNewDeviceKEK(deviceKEKPath(dir), kek); err != nil {
		clear(kek)
		if os.IsExist(err) {
			return loadDeviceKEK(dir)
		}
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
