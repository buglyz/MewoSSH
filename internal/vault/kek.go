package vault

import (
	"errors"
	"os"
)

func checkedDeviceKEK(kek []byte) ([]byte, error) {
	if len(kek) != 32 {
		clear(kek)
		return nil, errors.New("设备密钥损坏")
	}
	return kek, nil
}

func saveNewDeviceKEK(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
