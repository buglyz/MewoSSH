//go:build windows

package vault

import (
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

const cryptProtectUIForbidden = 0x1

type dataBlob struct {
	cbData uint32
	pbData *byte
}

var (
	modCrypt32             = syscall.NewLazyDLL("crypt32.dll")
	modKernel32            = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
	procLocalFree          = modKernel32.NewProc("LocalFree")
)

func dpapiProtect(plain []byte) ([]byte, error) {
	var inBlob, outBlob dataBlob
	if len(plain) > 0 {
		inBlob.cbData = uint32(len(plain))
		inBlob.pbData = &plain[0]
	}
	r, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r == 0 {
		return nil, err
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(outBlob.pbData)))

	out := make([]byte, outBlob.cbData)
	copy(out, unsafe.Slice(outBlob.pbData, outBlob.cbData))
	return out, nil
}

func dpapiUnprotect(cipherBytes []byte) ([]byte, error) {
	var inBlob, outBlob dataBlob
	if len(cipherBytes) > 0 {
		inBlob.cbData = uint32(len(cipherBytes))
		inBlob.pbData = &cipherBytes[0]
	}
	r, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r == 0 {
		return nil, err
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(outBlob.pbData)))

	out := make([]byte, outBlob.cbData)
	copy(out, unsafe.Slice(outBlob.pbData, outBlob.cbData))
	return out, nil
}

func deviceKEKPath(dir string) string {
	return filepath.Join(dir, "device.kek.dpapi")
}

func loadDeviceKEK(dir string) ([]byte, error) {
	enc, err := os.ReadFile(deviceKEKPath(dir))
	if err != nil {
		return nil, err
	}
	kek, err := dpapiUnprotect(enc)
	if err != nil {
		return nil, err
	}
	return checkedDeviceKEK(kek)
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
	enc, err := dpapiProtect(kek)
	if err != nil {
		clear(kek)
		return nil, err
	}
	if err := saveNewDeviceKEK(deviceKEKPath(dir), enc); err != nil {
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
