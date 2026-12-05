package ssh

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
	gossh "golang.org/x/crypto/ssh"
)

func TestECDSAAndEncryptedPPKv2v3RoundTrip(t *testing.T) {
	// 1. ECDSA P-256 encrypted OpenSSH keypair generation & passphrase checks
	ecGen, err := GenerateKeyPair("ecdsa-p256", "ecdsa@mewo", "Key-Secret-1!")
	if err != nil {
		t.Fatalf("GenerateKeyPair ecdsa-p256: %v", err)
	}
	if _, _, _, _, err := ParsePrivateKeyAny(ecGen.PrivatePEM, nil); !errors.Is(err, ErrEncryptedKeyNeedsPass) {
		t.Fatalf("expected ErrEncryptedKeyNeedsPass, got %v", err)
	}
	if _, _, _, _, err := ParsePrivateKeyAny(ecGen.PrivatePEM, []byte("wrong")); !errors.Is(err, ErrInvalidKeyPassphrase) {
		t.Fatalf("expected ErrInvalidKeyPassphrase, got %v", err)
	}
	_, _, fp, bits, err := ParsePrivateKeyAny(ecGen.PrivatePEM, []byte("Key-Secret-1!"))
	if err != nil || bits != 256 || fp != ecGen.Fingerprint {
		t.Fatalf("ECDSA round-trip mismatch: bits=%d fp=%s err=%v", bits, fp, err)
	}

	// 2. Build genuine encrypted PuTTY PPK v2 & PPK v3 (Argon2id) Ed25519 keys
	pubRaw, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, _ := gossh.NewPublicKey(pubRaw)
	wantFP := gossh.FingerprintSHA256(sshPub)
	pubBlob := sshPub.Marshal()

	var privPlain bytes.Buffer
	writeSSHString(&privPlain, privKey.Seed())
	// Pad to 16-byte AES block boundary
	for privPlain.Len()%aes.BlockSize != 0 {
		privPlain.WriteByte(0)
	}
	pass := []byte("PuTTY-Strong-Pass!")

	ppkV2 := buildEncryptedPPKForTest(2, "ssh-ed25519", "v2-comment", pubBlob, privPlain.Bytes(), pass)
	if _, _, _, _, err := ParsePrivateKeyAny(ppkV2, nil); !errors.Is(err, ErrEncryptedKeyNeedsPass) {
		t.Fatalf("PPK v2 nil pass expected ErrEncryptedKeyNeedsPass, got %v", err)
	}
	if _, _, _, _, err := ParsePrivateKeyAny(ppkV2, []byte("bad")); !errors.Is(err, ErrInvalidKeyPassphrase) {
		t.Fatalf("PPK v2 wrong pass expected ErrInvalidKeyPassphrase, got %v", err)
	}
	if _, _, gotFP, _, err := ParsePrivateKeyAny(ppkV2, pass); err != nil || gotFP != wantFP {
		t.Fatalf("PPK v2 decrypt failed: fp=%s want=%s err=%v", gotFP, wantFP, err)
	}

	ppkV3 := buildEncryptedPPKForTest(3, "ssh-ed25519", "v3-argon2id", pubBlob, privPlain.Bytes(), pass)
	if _, _, _, _, err := ParsePrivateKeyAny(ppkV3, []byte("bad")); !errors.Is(err, ErrInvalidKeyPassphrase) {
		t.Fatalf("PPK v3 wrong pass expected ErrInvalidKeyPassphrase, got %v", err)
	}
	if _, _, gotFP, _, err := ParsePrivateKeyAny(ppkV3, pass); err != nil || gotFP != wantFP {
		t.Fatalf("PPK v3 decrypt failed: fp=%s want=%s err=%v", gotFP, wantFP, err)
	}
}

func TestPPKRequiresIntegrityMetadataInBothVersions(t *testing.T) {
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	var privateBlob bytes.Buffer
	writeSSHString(&privateBlob, private.Seed())
	for _, version := range []int{2, 3} {
		hashFunc := sha256.New
		var macKey []byte
		if version == 2 {
			hashFunc = sha1.New
			fixed := sha1.Sum([]byte("putty-private-key-file-mac-key"))
			macKey = fixed[:]
		}
		makeFixture := func(mac func(func() hash.Hash, []byte, []byte) string) string {
			publicBlob := public.Marshal()
			line := fmt.Sprintf("PuTTY-User-Key-File-%d: ssh-ed25519\nEncryption: none\nComment: fixture\n", version) +
				"Public-Lines: 1\n" + base64.StdEncoding.EncodeToString(publicBlob) + "\n" +
				"Private-Lines: 1\n" + base64.StdEncoding.EncodeToString(privateBlob.Bytes()) + "\n"
			if mac != nil {
				line += "Private-MAC: " + mac(hashFunc, macKey, buildPPKMACInput(version, "ssh-ed25519", "none", "fixture", publicBlob, privateBlob.Bytes())) + "\n"
			}
			return line
		}
		signed := makeFixture(func(newHash func() hash.Hash, key, data []byte) string {
			m := hmac.New(newHash, key)
			_, _ = m.Write(data)
			return hex.EncodeToString(m.Sum(nil))
		})
		if _, _, fp, _, err := ParsePrivateKeyAny([]byte(signed), nil); err != nil || fp != gossh.FingerprintSHA256(public) {
			t.Fatalf("valid unencrypted PPK v%d failed: %q (%v)", version, fp, err)
		}
		if _, _, _, _, err := ParsePrivateKeyAny([]byte(makeFixture(nil)), nil); err == nil {
			t.Fatalf("PPK v%d accepted a missing integrity field", version)
		}
		tampered := strings.Replace(signed, "Comment: fixture", "Comment: modified", 1)
		if _, _, _, _, err := ParsePrivateKeyAny([]byte(tampered), nil); err == nil {
			t.Fatalf("PPK v%d accepted corrupted integrity metadata", version)
		}
	}
}

func TestPPKDerivationBounds(t *testing.T) {
	if !validPPKCost(8192, 34, 1) || validPPKCost(8192, 0, 1) || validPPKCost(8192, 3, 0) ||
		validPPKCost(512*1024, 3, 1) || validPPKCost(256*1024, 40, 1) {
		t.Fatal("unexpected PPK derivation limits")
	}
}

func buildEncryptedPPKForTest(ver int, keyType, comment string, pubBlob, paddedPriv, pass []byte) []byte {
	var aesKey [32]byte
	var iv [16]byte
	var macKey []byte
	salt := []byte("0123456789abcdef")

	if ver == 2 {
		aesKey = derivePPKv2AESKey(pass)
		h := sha1.New()
		h.Write([]byte("putty-private-key-file-mac-key"))
		h.Write(pass)
		macKey = h.Sum(nil)
	} else {
		derived := argon2.IDKey(pass, salt, 2, 8192, 1, 80)
		copy(aesKey[:], derived[0:32])
		copy(iv[:], derived[32:48])
		macKey = derived[48:80]
	}

	block, _ := aes.NewCipher(aesKey[:])
	encPriv := make([]byte, len(paddedPriv))
	cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(encPriv, paddedPriv)

	macInput := buildPPKMACInput(ver, keyType, "aes256-cbc", comment, pubBlob, paddedPriv)
	var macHex string
	if ver == 2 {
		m := hmac.New(sha1.New, macKey)
		m.Write(macInput)
		macHex = hex.EncodeToString(m.Sum(nil))
	} else {
		m := hmac.New(sha256.New, macKey)
		m.Write(macInput)
		macHex = hex.EncodeToString(m.Sum(nil))
	}

	pubB64 := base64.StdEncoding.EncodeToString(pubBlob)
	privB64 := base64.StdEncoding.EncodeToString(encPriv)

	var sb strings.Builder
	fmt.Fprintf(&sb, "PuTTY-User-Key-File-%d: %s\n", ver, keyType)
	sb.WriteString("Encryption: aes256-cbc\n")
	fmt.Fprintf(&sb, "Comment: %s\n", comment)
	sb.WriteString("Public-Lines: 1\n")
	sb.WriteString(pubB64 + "\n")
	if ver == 3 {
		sb.WriteString("Key-Derivation: Argon2id\n")
		sb.WriteString("Argon2-Memory: 8192\n")
		sb.WriteString("Argon2-Passes: 2\n")
		sb.WriteString("Argon2-Parallelism: 1\n")
		fmt.Fprintf(&sb, "Argon2-Salt: %s\n", hex.EncodeToString(salt))
	}
	sb.WriteString("Private-Lines: 1\n")
	sb.WriteString(privB64 + "\n")
	fmt.Fprintf(&sb, "Private-MAC: %s\n", macHex)
	return []byte(sb.String())
}

func TestTOTPWindowRolloverGuard(t *testing.T) {
	seed := "JBSWY3DPEHPK3PXP"
	// 29.85s into window -> only 150ms left (< 500ms guard), must roll into next 30s counter!
	edgeTime := time.Unix(60+29, 850_000_000)
	nextWindowCode, err := GenerateTOTP(seed, time.Unix(90, 100_000_000))
	if err != nil {
		t.Fatal(err)
	}
	got, err := GenerateTOTPWithWindowGuard(context.Background(), seed, edgeTime, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("GenerateTOTPWithWindowGuard failed: %v", err)
	}
	if got != nextWindowCode {
		t.Fatalf("expected rollover code %s, got %s", nextWindowCode, got)
	}
}
