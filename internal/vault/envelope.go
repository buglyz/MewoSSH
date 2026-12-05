package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"mewossh/internal/core"

	"golang.org/x/crypto/argon2"
)

type Mode string

const (
	ModeDeviceSilent   Mode = "device"
	ModeMasterPassword Mode = "password"
)

var (
	ErrVaultLocked      = errors.New("vault: 凭据保险箱处于锁定状态")
	ErrInvalidPass      = errors.New("vault: 主密码错误或密文已损坏")
	ErrCorruptSecretAAD = errors.New("vault: 密文完整性或 AAD 校验失败")
	ErrVaultCooldown    = errors.New("vault: 主密码连续错误次数过多，处于退避冷却中")
)

type Meta struct {
	Mode           Mode
	WrappedDEK     []byte
	DEKNonce       []byte
	Argon2Salt     []byte
	Argon2Time     uint32
	Argon2Memory   uint32 // in KiB
	Argon2Threads  uint8
	LockTimeoutSec int
}

type EnvelopeVault struct {
	mu             sync.RWMutex
	mode           Mode
	dek            []byte // 32-byte Data Encryption Key; nil when locked
	lastActivity   time.Time
	failedAttempts int
	cooldownUntil  time.Time
	nowFn          func() time.Time
}

func New() *EnvelopeVault {
	return &EnvelopeVault{
		mode:         ModeDeviceSilent,
		lastActivity: time.Now(),
		nowFn:        time.Now,
	}
}

func (v *EnvelopeVault) SetClock(fn func() time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if fn == nil {
		fn = time.Now
	}
	v.nowFn = fn
	v.lastActivity = fn()
}

func (v *EnvelopeVault) now() time.Time {
	if v.nowFn != nil {
		return v.nowFn()
	}
	return time.Now()
}

// TouchActivity refreshes the idle auto-lock timestamp on user interaction.
func (v *EnvelopeVault) TouchActivity() {
	v.mu.Lock()
	v.lastActivity = v.now()
	v.mu.Unlock()
}

// CheckIdleTimeout locks the in-memory DEK when master-password mode exceeds timeout.
func (v *EnvelopeVault) CheckIdleTimeout(timeout time.Duration) bool {
	if timeout <= 0 {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.mode != ModeMasterPassword || len(v.dek) != 32 {
		return false
	}
	if v.now().Sub(v.lastActivity) < timeout {
		return false
	}
	clear(v.dek)
	v.dek = nil
	return true
}

func (v *EnvelopeVault) IsLocked() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.dek) != 32
}

func (v *EnvelopeVault) Mode() Mode {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.mode
}

// Lock explicitly zeroes the in-memory DEK slice before releasing it.
func (v *EnvelopeVault) Lock() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dek != nil {
		clear(v.dek)
		v.dek = nil
	}
}

func (v *EnvelopeVault) InitDeviceMode(deviceDir string) (Meta, error) {
	dek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return Meta{}, err
	}
	kek, err := loadOrCreateDeviceKEK(deviceDir)
	if err != nil {
		clear(dek)
		return Meta{}, err
	}
	defer clear(kek)

	nonce, wrapped, err := aeadSeal(kek, dek, []byte("mewossh:dek:device"))
	if err != nil {
		clear(dek)
		return Meta{}, err
	}

	v.mu.Lock()
	if v.dek != nil {
		clear(v.dek)
	}
	v.dek = dek
	v.mode = ModeDeviceSilent
	v.mu.Unlock()

	return Meta{
		Mode:       ModeDeviceSilent,
		WrappedDEK: wrapped,
		DEKNonce:   nonce,
	}, nil
}

func (v *EnvelopeVault) UnlockWithDevice(meta Meta, deviceDir string) error {
	kek, err := loadDeviceKEK(deviceDir)
	if err != nil {
		return err
	}
	defer clear(kek)

	dek, err := aeadOpen(kek, meta.DEKNonce, meta.WrappedDEK, []byte("mewossh:dek:device"))
	if err != nil {
		return fmt.Errorf("设备密钥解封失败: %w", err)
	}

	v.mu.Lock()
	if v.dek != nil {
		clear(v.dek)
	}
	v.dek = dek
	v.mode = ModeDeviceSilent
	v.mu.Unlock()
	return nil
}

// SwitchToMasterPassword commits the new DEK wrapping before retiring the old
// device key. A nonempty returned Meta means the mode was committed, including
// when device-key cleanup needs attention.
func (v *EnvelopeVault) SwitchToMasterPassword(passphrase, deviceDir string, idleSec int, persist func(Meta) error) (Meta, error) {
	if passphrase == "" {
		return Meta{}, errors.New("主密码不能为空")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.dek) != 32 {
		return Meta{}, ErrVaultLocked
	}

	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return Meta{}, err
	}
	const (
		tCost = uint32(3)
		mCost = uint32(64 * 1024) // 64 MiB
		pCost = uint8(4)
	)
	kek := argon2.IDKey([]byte(passphrase), salt, tCost, mCost, pCost, 32)
	defer clear(kek)

	nonce, wrapped, err := aeadSeal(kek, v.dek, []byte("mewossh:dek:password"))
	if err != nil {
		return Meta{}, err
	}

	meta := Meta{
		Mode:           ModeMasterPassword,
		WrappedDEK:     wrapped,
		DEKNonce:       nonce,
		Argon2Salt:     salt,
		Argon2Time:     tCost,
		Argon2Memory:   mCost,
		Argon2Threads:  pCost,
		LockTimeoutSec: idleSec,
	}
	if err := persist(meta); err != nil {
		return Meta{}, fmt.Errorf("保存主密码保护失败: %w", err)
	}
	v.mode = ModeMasterPassword
	v.lastActivity = v.now()
	if err := removeDeviceKEK(deviceDir); err != nil {
		return meta, fmt.Errorf("已启用主密码，但清理旧设备密钥失败: %w", err)
	}
	return meta, nil
}

func (v *EnvelopeVault) SwitchToDeviceMode(deviceDir string, persist func(Meta) error) (Meta, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.dek) != 32 {
		return Meta{}, ErrVaultLocked
	}

	kek, err := loadOrCreateDeviceKEK(deviceDir)
	if err != nil {
		return Meta{}, err
	}
	defer clear(kek)

	nonce, wrapped, err := aeadSeal(kek, v.dek, []byte("mewossh:dek:device"))
	if err != nil {
		return Meta{}, err
	}
	meta := Meta{
		Mode:       ModeDeviceSilent,
		WrappedDEK: wrapped,
		DEKNonce:   nonce,
	}
	if err := persist(meta); err != nil {
		return Meta{}, fmt.Errorf("保存设备保护失败: %w", err)
	}
	v.mode = ModeDeviceSilent
	return meta, nil
}

func (v *EnvelopeVault) UnlockWithPassword(meta Meta, passphrase string) error {
	v.mu.Lock()
	now := v.now()
	if now.Before(v.cooldownUntil) {
		rem := max(1, int(v.cooldownUntil.Sub(now).Seconds()+0.9))
		v.mu.Unlock()
		return fmt.Errorf("%w（请等待 %d 秒后重试）", ErrVaultCooldown, rem)
	}
	v.mu.Unlock()

	tCost := meta.Argon2Time
	if tCost == 0 {
		tCost = 3
	}
	mCost := meta.Argon2Memory
	if mCost == 0 {
		mCost = 64 * 1024
	}
	pCost := meta.Argon2Threads
	if pCost == 0 {
		pCost = 4
	}
	if len(meta.Argon2Salt) < 8 || tCost > 12 || mCost < 8*uint32(pCost) || mCost > 256*1024 || pCost > 16 {
		return errors.New("保险箱的主密码保护参数无效")
	}

	kek := argon2.IDKey([]byte(passphrase), meta.Argon2Salt, tCost, mCost, pCost, 32)
	defer clear(kek)

	dek, err := aeadOpen(kek, meta.DEKNonce, meta.WrappedDEK, []byte("mewossh:dek:password"))
	if err != nil {
		v.mu.Lock()
		v.failedAttempts++
		if v.failedAttempts >= 3 {
			shift := min(v.failedAttempts-3, 4)
			sec := min(1<<shift, 15)
			v.cooldownUntil = v.now().Add(time.Duration(sec) * time.Second)
		}
		v.mu.Unlock()
		return ErrInvalidPass
	}

	v.mu.Lock()
	if v.dek != nil {
		clear(v.dek)
	}
	v.dek = dek
	v.mode = ModeMasterPassword
	v.failedAttempts = 0
	v.cooldownUntil = time.Time{}
	v.lastActivity = v.now()
	v.mu.Unlock()
	return nil
}

// Seal encrypts a secret with AES-256-GCM binding secretID + kind as AAD.
func (v *EnvelopeVault) Seal(secretID string, kind core.SecretKind, plaintext []byte) (nonce, ciphertext []byte, err error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if len(v.dek) != 32 {
		return nil, nil, ErrVaultLocked
	}
	aad := []byte(secretID + ":" + string(kind))
	return aeadSeal(v.dek, plaintext, aad)
}

// Open decrypts a secret verifying secretID + kind AAD integrity.
func (v *EnvelopeVault) Open(secretID string, kind core.SecretKind, nonce, ciphertext []byte) ([]byte, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if len(v.dek) != 32 {
		return nil, ErrVaultLocked
	}
	aad := []byte(secretID + ":" + string(kind))
	pt, err := aeadOpen(v.dek, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrCorruptSecretAAD
	}
	return pt, nil
}

func aeadSeal(key, plaintext, aad []byte) (nonce, ciphertext []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	ciphertext = gcm.Seal(nil, nonce, plaintext, aad)
	return nonce, ciphertext, nil
}

func aeadOpen(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, errors.New("invalid nonce length")
	}
	return gcm.Open(nil, nonce, ciphertext, aad)
}
