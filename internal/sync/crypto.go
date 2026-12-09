package sync

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	syncDomain     = "mewossh-sync-v1:"
	keySize        = 32
	nonceSize      = 12
	recoveryBytes  = 25 // 200 bits, exactly forty base32 digits
	argonTime      = 3
	argonMemoryKiB = 64 * 1024
	argonThreads   = 4
)

var (
	ErrUnlockFailed  = errors.New("sync: 同步口令或恢复密钥错误，或密钥信封已损坏")
	ErrBadEnvelope   = errors.New("sync: 密钥信封的参数无效")
	ErrIntegrity     = errors.New("sync: 密文完整性校验失败")
	recoveryEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)
)

func DeriveKeyArgon2id(passphrase string, salt []byte, timeCost, memoryKiB uint32, threads uint8) []byte {
	if len(salt) < 8 || len(salt) > 64 || timeCost == 0 || timeCost > 12 ||
		threads == 0 || threads > 16 || memoryKiB < 8*uint32(threads) || memoryKiB > 256*1024 {
		return nil
	}
	password := []byte(passphrase)
	defer clear(password)
	return argon2.IDKey(password, salt, timeCost, memoryKiB, threads, keySize)
}

func randomBytes(size int) ([]byte, error) {
	b := make([]byte, size)
	_, err := io.ReadFull(rand.Reader, b)
	return b, err
}

func GenerateRecoveryKey() (string, error) {
	b, err := randomBytes(recoveryBytes)
	if err != nil {
		return "", err
	}
	defer clear(b)
	digits := recoveryEncoding.EncodeToString(b)
	out := strings.Builder{}
	out.WriteString("MEWO")
	for i := 0; i < len(digits); i += 4 {
		out.WriteByte('-')
		out.WriteString(digits[i : i+4])
	}
	return out.String(), nil
}

func recoveryKEK(recovery string) ([]byte, error) {
	r := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(recovery), "-", ""))
	if !strings.HasPrefix(r, "MEWO") || len(r) != 44 {
		return nil, ErrUnlockFailed
	}
	seed, err := recoveryEncoding.DecodeString(r[4:])
	if err != nil || len(seed) != recoveryBytes {
		return nil, ErrUnlockFailed
	}
	defer clear(seed)
	return keyedHash(seed, syncDomain+"recovery-kek", nil), nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != keySize {
		return nil, errors.New("sync: AES-256 密钥长度无效")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func seal(key []byte, aad string, plaintext []byte) (string, string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", "", err
	}
	nonce, err := randomBytes(nonceSize)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(nonce),
		base64.StdEncoding.EncodeToString(gcm.Seal(nil, nonce, plaintext, []byte(aad))), nil
}

func openCiphertext(key []byte, aad, nonceB64, ciphertextB64 string) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(nonceB64) != base64.StdEncoding.EncodedLen(nonceSize) {
		return nil, ErrIntegrity
	}
	nonce, err := base64.StdEncoding.DecodeString(nonceB64)
	if err != nil || len(nonce) != nonceSize {
		return nil, ErrIntegrity
	}
	ct, err := base64.StdEncoding.DecodeString(ciphertextB64)
	if err != nil {
		return nil, ErrIntegrity
	}
	pt, err := gcm.Open(nil, nonce, ct, []byte(aad))
	if err != nil {
		return nil, ErrIntegrity
	}
	return pt, nil
}

func envelopeAAD(version int64, method string) string {
	return syncDomain + "key-envelope:" + method + ":" + strconv.FormatInt(version, 10)
}

func CreateKeyEnvelope(passphrase string) (KeyEnvelope, []byte, string, error) {
	if strings.TrimSpace(passphrase) == "" {
		return KeyEnvelope{}, nil, "", errors.New("sync: 请输入同步口令")
	}
	salt, err := randomBytes(16)
	if err != nil {
		return KeyEnvelope{}, nil, "", err
	}
	dek, err := randomBytes(keySize)
	if err != nil {
		return KeyEnvelope{}, nil, "", err
	}
	recovery, err := GenerateRecoveryKey()
	if err != nil {
		clear(dek)
		return KeyEnvelope{}, nil, "", err
	}
	recoveryKey, err := recoveryKEK(recovery)
	if err != nil {
		clear(dek)
		return KeyEnvelope{}, nil, "", err
	}
	defer clear(recoveryKey)
	kek := DeriveKeyArgon2id(passphrase, salt, argonTime, argonMemoryKiB, argonThreads)
	defer clear(kek)
	env := KeyEnvelope{KeyVersion: 1, KDF: "argon2id", SaltB64: base64.StdEncoding.EncodeToString(salt),
		Argon2Time: argonTime, Argon2MemoryKiB: argonMemoryKiB, Argon2Threads: argonThreads, UpdatedAt: time.Now().UTC()}
	env.DEKNonceB64, env.WrappedDEKB64, err = seal(kek, envelopeAAD(env.KeyVersion, "passphrase"), dek)
	if err == nil {
		env.RecoveryNonceB64, env.RecoveryWrappedDEKB64, err = seal(recoveryKey, envelopeAAD(env.KeyVersion, "recovery"), dek)
	}
	if err != nil {
		clear(dek)
		return KeyEnvelope{}, nil, "", err
	}
	return env, dek, recovery, nil
}

func UnlockWithPassphrase(env KeyEnvelope, passphrase string) ([]byte, error) {
	if env.KeyVersion <= 0 || env.KDF != "argon2id" || len(env.SaltB64) > base64.StdEncoding.EncodedLen(64) {
		return nil, ErrBadEnvelope
	}
	salt, err := base64.StdEncoding.DecodeString(env.SaltB64)
	if err != nil {
		return nil, ErrBadEnvelope
	}
	kek := DeriveKeyArgon2id(passphrase, salt, env.Argon2Time, env.Argon2MemoryKiB, env.Argon2Threads)
	if kek == nil {
		return nil, ErrBadEnvelope
	}
	defer clear(kek)
	return unwrapDEK(kek, envelopeAAD(env.KeyVersion, "passphrase"), env.DEKNonceB64, env.WrappedDEKB64)
}

func UnlockWithRecoveryKey(env KeyEnvelope, recoveryKey string) ([]byte, error) {
	if env.KeyVersion <= 0 {
		return nil, ErrBadEnvelope
	}
	kek, err := recoveryKEK(recoveryKey)
	if err != nil {
		return nil, err
	}
	defer clear(kek)
	return unwrapDEK(kek, envelopeAAD(env.KeyVersion, "recovery"), env.RecoveryNonceB64, env.RecoveryWrappedDEKB64)
}

func unwrapDEK(kek []byte, aad, nonce, ciphertext string) ([]byte, error) {
	if len(ciphertext) != base64.StdEncoding.EncodedLen(keySize+16) {
		return nil, ErrBadEnvelope
	}
	dek, err := openCiphertext(kek, aad, nonce, ciphertext)
	if err != nil || len(dek) != keySize {
		clear(dek)
		return nil, ErrUnlockFailed
	}
	return dek, nil
}

func keyedHash(key []byte, domain string, plaintext []byte) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = io.WriteString(h, domain)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(plaintext)
	return h.Sum(nil)
}

func entityAAD(entityType, entityID string) string {
	return syncDomain + entityType + ":" + entityID
}

func contentHash(dek []byte, entityType, entityID string, plaintext []byte) string {
	// The server treats this SHA-256 hex field as opaque. Keying it prevents
	// an offline dictionary of hostnames or low-entropy credentials.
	return hex.EncodeToString(keyedHash(dek, syncDomain+"content:"+entityType+":"+entityID, plaintext))
}

func EncryptEntity(dek []byte, entityType, entityID string, plaintext []byte) (nonceB64, ciphertextB64, hash string, err error) {
	nonceB64, ciphertextB64, err = seal(dek, entityAAD(entityType, entityID), plaintext)
	if err != nil {
		return "", "", "", err
	}
	return nonceB64, ciphertextB64, contentHash(dek, entityType, entityID, plaintext), nil
}

func DecryptEntity(dek []byte, entityType, entityID, nonceB64, ciphertextB64 string) ([]byte, error) {
	return openCiphertext(dek, entityAAD(entityType, entityID), nonceB64, ciphertextB64)
}

func GeneratePKCE() (verifier, challenge, state string, err error) {
	b, err := randomBytes(32)
	if err != nil {
		return "", "", "", err
	}
	defer clear(b)
	s, err := randomBytes(32)
	if err != nil {
		return "", "", "", err
	}
	defer clear(s)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:]), base64.RawURLEncoding.EncodeToString(s), nil
}
