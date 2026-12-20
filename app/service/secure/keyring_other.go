//go:build !windows

package secure

// protectSecret 在非 Windows 平台原样保存密钥（文件权限 0600 已做基本保护）。
// 有真实系统钥匙串需求时可在此接入 macOS Keychain / Linux Secret Service。
func protectSecret(data []byte) ([]byte, error) {
	return data, nil
}

// unprotectSecret 与 protectSecret 对应，非 Windows 平台无需解开。
func unprotectSecret(data []byte) ([]byte, error) {
	return data, nil
}
