package ssh

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	gossh "golang.org/x/crypto/ssh"
)

var (
	ErrEncryptedKeyNeedsPass = errors.New("ssh: 私钥受口令保护，请输入解锁口令")
	ErrInvalidKeyPassphrase  = errors.New("ssh: 私钥解锁口令错误或文件已损坏")
)

type GeneratedKey struct {
	Algorithm   string
	Bits        int
	PrivatePEM  []byte
	PublicKey   string
	Fingerprint string
}

// GenerateKeyPair creates a fresh Ed25519, ECDSA-P256, ECDSA-P384, or RSA-4096 SSH keypair in OpenSSH format.
func GenerateKeyPair(algo, comment, passphrase string) (GeneratedKey, error) {
	var priv any
	var pub gossh.PublicKey
	bits := 256
	normAlgo := strings.ToLower(strings.TrimSpace(algo))

	switch normAlgo {
	case "", "ed25519":
		normAlgo = "Ed25519"
		_, edPriv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return GeneratedKey{}, err
		}
		priv = edPriv
		p, err := gossh.NewPublicKey(edPriv.Public())
		if err != nil {
			return GeneratedKey{}, err
		}
		pub = p

	case "ecdsa", "ecdsa-p256", "ecdsa-256":
		normAlgo = "ECDSA"
		bits = 256
		ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return GeneratedKey{}, err
		}
		priv = ecPriv
		p, err := gossh.NewPublicKey(&ecPriv.PublicKey)
		if err != nil {
			return GeneratedKey{}, err
		}
		pub = p

	case "ecdsa-p384", "ecdsa-384":
		normAlgo = "ECDSA"
		bits = 384
		ecPriv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			return GeneratedKey{}, err
		}
		priv = ecPriv
		p, err := gossh.NewPublicKey(&ecPriv.PublicKey)
		if err != nil {
			return GeneratedKey{}, err
		}
		pub = p

	case "rsa", "rsa-4096":
		normAlgo = "RSA"
		bits = 4096
		rsaPriv, err := rsa.GenerateKey(rand.Reader, 4096)
		if err != nil {
			return GeneratedKey{}, err
		}
		priv = rsaPriv
		p, err := gossh.NewPublicKey(&rsaPriv.PublicKey)
		if err != nil {
			return GeneratedKey{}, err
		}
		pub = p

	default:
		return GeneratedKey{}, fmt.Errorf("不支持的密钥算法: %s", algo)
	}

	var block *pem.Block
	var err error
	if passphrase != "" {
		block, err = gossh.MarshalPrivateKeyWithPassphrase(priv, comment, []byte(passphrase))
	} else {
		block, err = gossh.MarshalPrivateKey(priv, comment)
	}
	if err != nil {
		return GeneratedKey{}, err
	}

	privPEM := pem.EncodeToMemory(block)
	authLine := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(pub)))
	if comment != "" {
		authLine += " " + comment
	}

	return GeneratedKey{
		Algorithm:   normAlgo,
		Bits:        bits,
		PrivatePEM:  privPEM,
		PublicKey:   authLine,
		Fingerprint: gossh.FingerprintSHA256(pub),
	}, nil
}

// ParsePrivateKeyAny parses OpenSSH/PEM private keys as well as encrypted/unencrypted PuTTY .ppk (v2/v3) keys in pure Go.
func ParsePrivateKeyAny(raw []byte, passphrase []byte) (signer gossh.Signer, pubLine, fingerprint string, bits int, err error) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.HasPrefix(trimmed, []byte("PuTTY-User-Key-File-")) {
		signer, bits, err = parsePuTTYPPK(trimmed, passphrase)
		if err != nil {
			return nil, "", "", 0, err
		}
	} else {
		if len(passphrase) > 0 {
			signer, err = gossh.ParsePrivateKeyWithPassphrase(trimmed, passphrase)
			if err != nil {
				return nil, "", "", 0, fmt.Errorf("%w: %v", ErrInvalidKeyPassphrase, err)
			}
		} else {
			signer, err = gossh.ParsePrivateKey(trimmed)
			if err != nil {
				var pmErr *gossh.PassphraseMissingError
				if errors.As(err, &pmErr) {
					return nil, "", "", 0, ErrEncryptedKeyNeedsPass
				}
				return nil, "", "", 0, err
			}
		}
		bits = inferKeyBits(signer.PublicKey())
	}

	pub := signer.PublicKey()
	pubLine = strings.TrimSpace(string(gossh.MarshalAuthorizedKey(pub)))
	fingerprint = gossh.FingerprintSHA256(pub)
	return signer, pubLine, fingerprint, bits, nil
}

func inferKeyBits(pub gossh.PublicKey) int {
	switch pub.Type() {
	case gossh.KeyAlgoED25519:
		return 256
	case gossh.KeyAlgoECDSA256:
		return 256
	case gossh.KeyAlgoECDSA384:
		return 384
	case gossh.KeyAlgoECDSA521:
		return 521
	case gossh.KeyAlgoRSA:
		if cp, ok := pub.(gossh.CryptoPublicKey); ok {
			if rp, ok := cp.CryptoPublicKey().(*rsa.PublicKey); ok {
				return rp.N.BitLen()
			}
		}
		return 4096
	default:
		return 256
	}
}

// Pure-Go PuTTY PPK v2 & v3 parser supporting Encryption: none / aes256-cbc (SHA-1 & Argon2id/i)
// and key types ssh-ed25519, ecdsa-sha2-nistp256/384, and ssh-rsa.
func parsePuTTYPPK(data, passphrase []byte) (gossh.Signer, int, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	var ppkVer int
	var keyType, encryption, comment, kdfType, saltHex, privMACHex string
	var argonMem, argonPasses uint32
	var argonParallel uint8
	var pubB64, privB64 strings.Builder

	readLines := func(n int, out *strings.Builder) error {
		for i := 0; i < n; i++ {
			if !sc.Scan() {
				return errors.New("ppk: 文件意外截断")
			}
			out.WriteString(strings.TrimSpace(sc.Text()))
		}
		return nil
	}

	for sc.Scan() {
		line := sc.Text()
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		switch {
		case k == "PuTTY-User-Key-File-2":
			ppkVer = 2
			keyType = v
		case k == "PuTTY-User-Key-File-3":
			ppkVer = 3
			keyType = v
		case strings.HasPrefix(k, "PuTTY-User-Key-File-"):
			return nil, 0, fmt.Errorf("ppk: 不支持的 PPK 版本头 %s", k)
		case k == "Encryption":
			encryption = v
		case k == "Comment":
			comment = v
		case k == "Key-Derivation":
			kdfType = v
		case k == "Argon2-Memory":
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return nil, 0, errors.New("ppk: Argon2 内存参数无效")
			}
			argonMem = uint32(n)
		case k == "Argon2-Passes":
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return nil, 0, errors.New("ppk: Argon2 次数无效")
			}
			argonPasses = uint32(n)
		case k == "Argon2-Parallelism":
			n, err := strconv.ParseUint(v, 10, 8)
			if err != nil {
				return nil, 0, errors.New("ppk: Argon2 并行度无效")
			}
			argonParallel = uint8(n)
		case k == "Argon2-Salt":
			saltHex = v
		case k == "Public-Lines":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return nil, 0, errors.New("ppk: Public-Lines 无效")
			}
			if err := readLines(n, &pubB64); err != nil {
				return nil, 0, err
			}
		case k == "Private-Lines":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return nil, 0, errors.New("ppk: Private-Lines 无效")
			}
			if err := readLines(n, &privB64); err != nil {
				return nil, 0, err
			}
		case k == "Private-MAC":
			privMACHex = v
		}
	}
	if err := sc.Err(); err != nil {
		return nil, 0, fmt.Errorf("读取 PPK 失败: %w", err)
	}
	if ppkVer == 0 || pubB64.Len() == 0 || privB64.Len() == 0 {
		return nil, 0, errors.New("ppk: 私钥文件头或密钥数据不完整")
	}

	macHash := sha256.New
	if ppkVer == 2 {
		macHash = sha1.New
	}
	wantMAC, err := hex.DecodeString(privMACHex)
	if err != nil || len(wantMAC) != macHash().Size() {
		return nil, 0, errors.New("ppk: 私钥完整性校验字段缺失或无效")
	}

	pubBlob, err := base64.StdEncoding.DecodeString(pubB64.String())
	if err != nil {
		return nil, 0, fmt.Errorf("ppk public base64: %w", err)
	}
	privBlob, err := base64.StdEncoding.DecodeString(privB64.String())
	if err != nil {
		return nil, 0, fmt.Errorf("ppk private base64: %w", err)
	}
	defer clear(privBlob)

	var macKey []byte
	defer func() { clear(macKey) }()
	if ppkVer == 2 {
		hash := sha1.New()
		_, _ = hash.Write([]byte("putty-private-key-file-mac-key"))
		if encryption == "aes256-cbc" {
			_, _ = hash.Write(passphrase)
		}
		macKey = hash.Sum(nil)
	}
	switch encryption {
	case "none":
	case "aes256-cbc":
		if len(privBlob) == 0 || len(privBlob)%aes.BlockSize != 0 {
			return nil, 0, errors.New("ppk: 加密私钥块长度不是 16 字节整数倍")
		}
		var salt []byte
		if ppkVer == 3 {
			salt, err = hex.DecodeString(saltHex)
			if err != nil || len(salt) < 8 {
				return nil, 0, errors.New("ppk: Argon2 盐值缺失或无效")
			}
			if !validPPKCost(argonMem, argonPasses, argonParallel) {
				return nil, 0, errors.New("ppk: Argon2 参数无效或超出导入范围，请将密钥另存为 OpenSSH 格式")
			}
		}
		if len(passphrase) == 0 {
			return nil, 0, ErrEncryptedKeyNeedsPass
		}

		var aesKey [32]byte
		var iv [16]byte
		defer func() {
			clear(aesKey[:])
			clear(iv[:])
		}()

		if ppkVer == 2 {
			aesKey = derivePPKv2AESKey(passphrase)
		} else {
			var derived []byte
			switch strings.ToLower(kdfType) {
			case "argon2id":
				derived = argon2.IDKey(passphrase, salt, argonPasses, argonMem, argonParallel, 80)
			case "argon2i":
				derived = argon2.Key(passphrase, salt, argonPasses, argonMem, argonParallel, 80)
			default:
				return nil, 0, fmt.Errorf("ppk: 当前纯 Go 解析器支持 Argon2id/Argon2i，请使用 puttygen 将 %s 转换为 Argon2id 或 OpenSSH 格式", kdfType)
			}
			copy(aesKey[:], derived[0:32])
			copy(iv[:], derived[32:48])
			macKey = append([]byte(nil), derived[48:80]...)
			clear(derived)
		}

		block, err := aes.NewCipher(aesKey[:])
		if err != nil {
			return nil, 0, err
		}
		cipher.NewCBCDecrypter(block, iv[:]).CryptBlocks(privBlob, privBlob)

	default:
		return nil, 0, fmt.Errorf("ppk: 不支持的加密算法 %s", encryption)
	}
	if !verifyPPKMAC(macHash, macKey, wantMAC, buildPPKMACInput(ppkVer, keyType, encryption, comment, pubBlob, privBlob)) {
		return nil, 0, ErrInvalidKeyPassphrase
	}

	switch keyType {
	case "ssh-ed25519":
		_, rest, ok := readSSHString(pubBlob)
		if !ok {
			return nil, 0, errors.New("ppk: ed25519 public blob 格式错误")
		}
		pubRaw, _, ok := readSSHString(rest)
		if !ok || len(pubRaw) != ed25519.PublicKeySize {
			return nil, 0, errors.New("ppk: ed25519 公钥长度无效")
		}
		seed, _, ok := readSSHString(privBlob)
		if !ok || len(seed) != ed25519.SeedSize {
			return nil, 0, errors.New("ppk: ed25519 私钥种子长度无效")
		}
		priv := ed25519.NewKeyFromSeed(seed)
		if !bytes.Equal(priv.Public().(ed25519.PublicKey), pubRaw) {
			return nil, 0, ErrInvalidKeyPassphrase
		}
		s, err := gossh.NewSignerFromKey(priv)
		return s, 256, err

	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384":
		sshPub, err := gossh.ParsePublicKey(pubBlob)
		if err != nil {
			return nil, 0, fmt.Errorf("ppk ecdsa public: %w", err)
		}
		cp, ok := sshPub.(gossh.CryptoPublicKey)
		if !ok {
			return nil, 0, errors.New("ppk: 无法提取 ECDSA 公钥坐标")
		}
		ecPub, ok := cp.CryptoPublicKey().(*ecdsa.PublicKey)
		if !ok {
			return nil, 0, errors.New("ppk: 公钥类型不是 ECDSA")
		}
		dBytes, _, ok := readSSHString(privBlob)
		if !ok {
			return nil, 0, errors.New("ppk: ecdsa 私钥标量读取失败")
		}
		d := new(big.Int).SetBytes(dBytes)
		bits := ecPub.Curve.Params().BitSize
		if d.Sign() == 0 || d.BitLen() > bits {
			return nil, 0, errors.New("ppk: ECDSA 私钥标量无效")
		}
		raw := d.FillBytes(make([]byte, (bits+7)/8))
		defer clear(raw)
		ecPriv, err := ecdsa.ParseRawPrivateKey(ecPub.Curve, raw)
		if err != nil || !ecPriv.PublicKey.Equal(ecPub) {
			return nil, 0, errors.New("ppk: ECDSA 公钥和私钥不匹配")
		}
		s, err := gossh.NewSignerFromKey(ecPriv)
		return s, bits, err

	case "ssh-rsa":
		_, rest, ok := readSSHString(pubBlob)
		if !ok {
			return nil, 0, errors.New("ppk: rsa public blob 格式错误")
		}
		eBytes, rest, ok := readSSHString(rest)
		if !ok {
			return nil, 0, errors.New("ppk: rsa exponent 读取失败")
		}
		nBytes, _, ok := readSSHString(rest)
		if !ok {
			return nil, 0, errors.New("ppk: rsa modulus 读取失败")
		}
		dBytes, restPriv, ok := readSSHString(privBlob)
		if !ok {
			return nil, 0, errors.New("ppk: rsa d 读取失败")
		}
		pBytes, restPriv, ok := readSSHString(restPriv)
		if !ok {
			return nil, 0, errors.New("ppk: rsa p 读取失败")
		}
		qBytes, _, ok := readSSHString(restPriv)
		if !ok {
			return nil, 0, errors.New("ppk: rsa q 读取失败")
		}
		n := new(big.Int).SetBytes(nBytes)
		e := int(new(big.Int).SetBytes(eBytes).Int64())
		rsaPriv := &rsa.PrivateKey{
			PublicKey: rsa.PublicKey{N: n, E: e},
			D:         new(big.Int).SetBytes(dBytes),
			Primes:    []*big.Int{new(big.Int).SetBytes(pBytes), new(big.Int).SetBytes(qBytes)},
		}
		if err := rsaPriv.Validate(); err != nil {
			return nil, 0, fmt.Errorf("ppk: RSA 密钥无效: %w", err)
		}
		rsaPriv.Precompute()
		s, err := gossh.NewSignerFromKey(rsaPriv)
		return s, n.BitLen(), err

	default:
		return nil, 0, fmt.Errorf("ppk: 暂不支持密钥类型 %s", keyType)
	}
}

func validPPKCost(memory, passes uint32, parallel uint8) bool {
	// PuTTY's customary 8 MiB profiles fit here; cap individual allocations
	// and total work before running Argon2 on an imported file.
	return parallel > 0 && parallel <= 16 && passes > 0 && memory >= 8*uint32(parallel) &&
		memory <= 256*1024 && uint64(memory)*uint64(passes) <= 2*1024*1024
}

func verifyPPKMAC(newHash func() hash.Hash, key, want, input []byte) bool {
	defer clear(input)
	m := hmac.New(newHash, key)
	_, _ = m.Write(input)
	return hmac.Equal(m.Sum(nil), want)
}

func derivePPKv2AESKey(passphrase []byte) [32]byte {
	var out [32]byte
	var seq [4]byte
	h0 := sha1.New()
	binary.BigEndian.PutUint32(seq[:], 0)
	h0.Write(seq[:])
	h0.Write(passphrase)
	sum0 := h0.Sum(nil)

	h1 := sha1.New()
	binary.BigEndian.PutUint32(seq[:], 1)
	h1.Write(seq[:])
	h1.Write(passphrase)
	sum1 := h1.Sum(nil)

	copy(out[0:20], sum0)
	copy(out[20:32], sum1[0:12])
	return out
}

func buildPPKMACInput(ppkVer int, keyType, encryption, comment string, pubBlob, privBlob []byte) []byte {
	var b bytes.Buffer
	writeSSHString(&b, []byte(keyType))
	writeSSHString(&b, []byte(encryption))
	writeSSHString(&b, []byte(comment))
	writeSSHString(&b, pubBlob)
	if ppkVer == 2 || ppkVer == 3 {
		writeSSHString(&b, privBlob)
	}
	return b.Bytes()
}

func writeSSHString(b *bytes.Buffer, s []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(s)))
	b.Write(n[:])
	b.Write(s)
}

func readSSHString(b []byte) (val, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b[:4])
	if uint32(len(b)-4) < n {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}
