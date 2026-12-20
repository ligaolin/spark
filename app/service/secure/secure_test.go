package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func TestEncryptDecryptRoundtrip(t *testing.T) {
	plain := "P@ssw0rd-机密-私钥PEM"
	enc, err := Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if enc == plain {
		t.Fatal("ciphertext must differ from plaintext")
	}
	if !strings.HasPrefix(enc, prefix) {
		t.Fatalf("missing enc prefix: %q", enc)
	}
	dec, err := Decrypt(enc)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if dec != plain {
		t.Fatalf("roundtrip mismatch: %q != %q", dec, plain)
	}
}

func TestEmptyPassthrough(t *testing.T) {
	enc, err := Encrypt("")
	if err != nil || enc != "" {
		t.Fatalf("empty encrypt: %q %v", enc, err)
	}
	dec, err := Decrypt("")
	if err != nil || dec != "" {
		t.Fatalf("empty decrypt: %q %v", dec, err)
	}
}

func TestLegacyPlaintextPassthrough(t *testing.T) {
	// 旧版明文数据没有 enc: 前缀，应原样透传（用于迁移）
	dec, err := Decrypt("plain-old-password")
	if err != nil || dec != "plain-old-password" {
		t.Fatalf("legacy passthrough: %q %v", dec, err)
	}
	// 已加密的值再次 Encrypt 不应二次加密
	enc, _ := Encrypt("secret")
	enc2, err := Encrypt(enc)
	if err != nil || enc2 != enc {
		t.Fatalf("double encrypt not idempotent: %q %v", enc2, err)
	}
}

func TestDifferentValuesEncryptDifferently(t *testing.T) {
	a, _ := Encrypt("same")
	b, _ := Encrypt("same")
	if a == b {
		t.Fatal("same plaintext should produce different ciphertext (random nonce)")
	}
}

// encryptWithRawKey 用指定原始 AES 密钥按旧格式加密，模拟升级前的密文。
func encryptWithRawKey(t *testing.T, key []byte, plain string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	return prefix + base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil))
}

// 旧版用单次 SHA-256 派生密钥，升级到 PBKDF2 后仍必须能解密旧密文（含显式同步密钥）。
func TestLegacySHA256DecryptCompatibility(t *testing.T) {
	oldSeed := CurrentKeySeed()
	defer SetKeySeed(oldSeed)

	for _, seedVal := range []string{"", "sync-key-legacy"} {
		SetKeySeed(seedVal)
		legacy := sha256.Sum256([]byte("spark-credential-key:" + currentSeed()))
		enc := encryptWithRawKey(t, legacy[:], "legacy-secret")
		dec, err := Decrypt(enc)
		if err != nil {
			t.Fatalf("seed=%q legacy decrypt failed: %v", seedVal, err)
		}
		if dec != "legacy-secret" {
			t.Fatalf("seed=%q legacy decrypt mismatch: %q", seedVal, dec)
		}
		// 新加密的数据应走 PBKDF2，且能被正常解密
		newEnc, err := Encrypt("new-secret")
		if err != nil {
			t.Fatalf("seed=%q encrypt failed: %v", seedVal, err)
		}
		if dec2, err := Decrypt(newEnc); err != nil || dec2 != "new-secret" {
			t.Fatalf("seed=%q new roundtrip failed: %q %v", seedVal, dec2, err)
		}
	}

	// 升级前（没有 keyring）用机器码种子加密的旧数据
	SetKeySeed("")
	machineLegacy := sha256.Sum256([]byte("spark-credential-key:" + machineID()))
	enc := encryptWithRawKey(t, machineLegacy[:], "machine-secret")
	dec, err := Decrypt(enc)
	if err != nil || dec != "machine-secret" {
		t.Fatalf("machine legacy decrypt failed: %q %v", dec, err)
	}
}
