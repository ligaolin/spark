// Package secure provides credential encryption for persisted connection
// profiles. Values are encrypted with AES-256-GCM using a key derived from
// either a user-provided sync key (SetKeySeed) or machine-specific
// identifiers, so the ciphertext is only readable on this machine (or on any
// machine sharing the same sync key).
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"sync"
)

const (
	prefix        = "enc:"
	kdfSalt       = "spark-credential-key-v2"
	kdfIterations = 120000
)

var (
	mu        sync.Mutex
	key       []byte
	legacyKey []byte
	seed      string
	hasKey    bool
)

// SetKeySeed sets the credential encryption key seed (e.g. a sync key).
// Pass an empty string to fall back to the machine-bound key.
func SetKeySeed(s string) {
	mu.Lock()
	defer mu.Unlock()
	seed = s
	recomputeLocked()
}

// CurrentKeySeed returns the currently configured key seed.
func CurrentKeySeed() string {
	mu.Lock()
	defer mu.Unlock()
	return seed
}

func currentSeed() string {
	if seed != "" {
		return seed
	}
	// 优先使用系统钥匙串（Windows DPAPI 保护）里的随机主密钥；不可用时
	// 退回机器码种子（保持旧行为，避免无法读写凭据）。
	if s, err := keyringSeedValue(); err == nil && s != "" {
		return "keyring:" + s
	}
	return machineID()
}

func recomputeLocked() {
	s := currentSeed()
	// 新格式用 PBKDF2 拉伸，降低用户自选同步密钥被离线暴力猜解的可行性；
	// 随机 keyring 种子本身高熵，多花一点派生时间同样可以接受。
	derived, err := pbkdf2.Key(sha256.New, s, []byte(kdfSalt), kdfIterations, 32)
	if err != nil {
		sum := sha256.Sum256([]byte("spark-credential-key:" + s))
		derived = sum[:]
	}
	key = derived
	// 兼容旧数据：旧版直接用单次 SHA-256 作为 AES 密钥
	legacy := sha256.Sum256([]byte("spark-credential-key:" + s))
	legacyKey = legacy[:]
	hasKey = true
}

func machineID() string {
	if id, err := machineGuid(); err == nil && id != "" {
		return "guid:" + id
	}
	host, _ := os.Hostname()
	return "host:" + host + "|user:" + os.Getenv("USERPROFILE") + os.Getenv("HOME")
}

func currentKey() []byte {
	mu.Lock()
	defer mu.Unlock()
	if !hasKey {
		recomputeLocked()
	}
	return key
}

// Encrypt encrypts plain text. Empty values and already-encrypted values are
// returned unchanged (idempotent).
func Encrypt(plain string) (string, error) {
	if plain == "" || strings.HasPrefix(plain, prefix) {
		return plain, nil
	}
	k := currentKey()
	block, err := aes.NewCipher(k)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return prefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt reverses Encrypt. Values without the encryption prefix (legacy
// plaintext) are returned unchanged.
func Decrypt(data string) (string, error) {
	if data == "" || !strings.HasPrefix(data, prefix) {
		return data, nil
	}
	k := currentKey()
	block, err := aes.NewCipher(k)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(data, prefix))
	if err != nil {
		return "", errors.New("凭据数据格式损坏")
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("凭据数据不完整")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	if plain, err := gcm.Open(nil, nonce, ct, nil); err == nil {
		return string(plain), nil
	}
	// 兼容升级前的数据：旧数据用单次 SHA-256 派生密钥加密，先按当前种子
	// 的旧派生方式尝试；解出来后下次保存会自动用新密钥重新加密。
	mu.Lock()
	lk := append([]byte(nil), legacyKey...)
	explicitSeed := seed
	mu.Unlock()
	if plain, ok := decryptWithKey(lk, nonce, ct); ok {
		return plain, nil
	}
	// 升级前没有 keyring 时，旧数据用机器码种子加密
	if explicitSeed == "" {
		legacySum := sha256.Sum256([]byte("spark-credential-key:" + machineID()))
		if plain, ok := decryptWithKey(legacySum[:], nonce, ct); ok {
			return plain, nil
		}
	}
	return "", errors.New("凭据解密失败（密钥可能已变化）")
}

// decryptWithKey 用指定 AES 密钥尝试解密，失败返回 false。
func decryptWithKey(k, nonce, ct []byte) (string, bool) {
	if len(k) == 0 {
		return "", false
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return "", false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", false
	}
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", false
	}
	return string(plain), true
}
