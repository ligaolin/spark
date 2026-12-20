// 凭据加密主密钥的钥匙串（平台安全存储）封装。
//
// Windows 上使用 DPAPI（CryptProtectData / CryptUnprotectData，绑定当前
// Windows 用户）保护随机生成的主密钥，存放在应用配置目录的 keyring.dat；
// 其它平台退化为权限 0600 的本地密钥文件。主密钥用于派生凭据 AES 密钥，
// 替代原先直接以机器码为种子；升级前用机器码加密的旧数据仍可解密（见
// secure.go 的兼容回退），用户下次保存时会自动改用新主密钥重新加密。
package secure

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	keyringOnce sync.Once
	keyringSeed string
	keyringErr  error
)

// keyringFilePath 返回主密钥密文文件的路径。无法确定用户配置目录时直接报错，
// 不再退化到系统临时目录——临时目录可能被清理且多用户共享，会把主密钥写到不受控位置。
func keyringFilePath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(base) == "" {
		return "", errors.New("无法确定用户配置目录")
	}
	dir := filepath.Join(base, "spark")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "keyring.dat"), nil
}

// newKeyringSeed 生成新的随机主密钥种子（hex 字符串）。
func newKeyringSeed() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// keyringSeedValue 读取（首次使用时创建并写入）平台钥匙串里的主密钥种子。
// 多次调用只执行一次初始化；失败时返回错误（调用方退回机器码种子）。
func keyringSeedValue() (string, error) {
	keyringOnce.Do(func() {
		p, err := keyringFilePath()
		if err != nil {
			keyringErr = err
			return
		}
		if raw, err := os.ReadFile(p); err == nil && len(raw) > 0 {
			plain, err := unprotectSecret(raw)
			if err == nil && len(plain) > 0 {
				keyringSeed = string(plain)
				return
			}
			// 密文损坏 / 换了用户：不覆盖损坏文件，退回机器码种子
			keyringErr = errors.New("读取系统钥匙串主密钥失败")
			return
		}
		s, err := newKeyringSeed()
		if err != nil {
			keyringErr = err
			return
		}
		enc, err := protectSecret([]byte(s))
		if err != nil {
			keyringErr = err
			return
		}
		// 原子写入：临时文件 + 替换
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, enc, 0o600); err != nil {
			keyringErr = err
			return
		}
		if err := os.Rename(tmp, p); err != nil {
			_ = os.Remove(tmp)
			keyringErr = err
			return
		}
		keyringSeed = s
	})
	return keyringSeed, keyringErr
}

// KeyringAvailable 报告系统钥匙串主密钥是否可用（供设置页展示状态）。
func KeyringAvailable() bool {
	s, err := keyringSeedValue()
	return err == nil && s != ""
}
