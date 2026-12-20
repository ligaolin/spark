//go:build windows

package localterminal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// platformDefaultShell 返回 Windows 默认 shell。
// 优先 PowerShell 7+（pwsh，UTF-8 原生且性能更好），其次 Windows PowerShell 5.x，
// 两者都不可用时退回 cmd.exe。
func platformDefaultShell() string {
	if p, err := exec.LookPath("pwsh.exe"); err == nil {
		return p
	}
	if p, err := exec.LookPath("powershell.exe"); err == nil {
		return p
	}
	if v := os.Getenv("COMSPEC"); v != "" {
		return v
	}
	return "cmd.exe"
}

// availableShells 探测 Windows 上可用的 shell：pwsh、Windows PowerShell、cmd、
// Git Bash（PATH 或常见安装目录）。
func availableShells() []ShellOption {
	out := make([]ShellOption, 0, 4)
	seen := make(map[string]bool)
	add := func(id, label, p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		key := strings.ToLower(p)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, ShellOption{ID: id, Label: label, Path: p})
	}
	if p, err := exec.LookPath("pwsh.exe"); err == nil {
		add("pwsh", "PowerShell 7+ (pwsh)", p)
	}
	if p, err := exec.LookPath("powershell.exe"); err == nil {
		add("powershell", "Windows PowerShell 5.x", p)
	}
	cmdPath := os.Getenv("COMSPEC")
	if cmdPath == "" {
		if p, err := exec.LookPath("cmd.exe"); err == nil {
			cmdPath = p
		}
	}
	add("cmd", "cmd.exe", cmdPath)
	if p, err := exec.LookPath("bash.exe"); err == nil {
		add("gitbash", "Git Bash", p)
	} else {
		candidates := []string{
			joinIfBase(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
			joinIfBase(os.Getenv("ProgramFiles(x86)"), "Git", "bin", "bash.exe"),
			joinIfBase(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "bin", "bash.exe"),
		}
		for _, cand := range candidates {
			if cand == "" {
				continue
			}
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				add("gitbash", "Git Bash", cand)
				break
			}
		}
	}
	return out
}

// joinIfBase 仅在 base 非空时拼接路径，避免环境变量缺失拼出相对路径。
func joinIfBase(base string, elems ...string) string {
	if strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, elems...)...)
}

// resolveShell 把裸命令名解析为绝对路径（go-pty 在 Windows 上不走 PATH）。
func resolveShell(shell string) string {
	if strings.ContainsAny(shell, `/\`) {
		return shell // 已含路径，原样使用
	}
	if p, err := exec.LookPath(shell); err == nil {
		return p
	}
	return shell
}

// platformShellArgs 按 shell 类型返回启动参数：
//   - cmd.exe：/Q 关闭启动横幅；/K 先执行 chcp 65001 切换到 UTF-8 代码页再保持交互
//   - PowerShell 5.x：-NoLogo -NoExit，并把控制台输出编码设为 UTF-8 + 切代码页
//   - pwsh（PowerShell 7+）：默认 UTF-8，只需 -NoLogo -NoExit
func platformShellArgs(shell string) []string {
	base := strings.ToLower(filepath.Base(shell))
	switch {
	case strings.Contains(base, "pwsh"):
		return []string{"-NoLogo", "-NoExit"}
	case strings.Contains(base, "powershell"):
		return []string{
			"-NoLogo", "-NoExit",
			"-Command", "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; chcp 65001 | Out-Null",
		}
	case strings.Contains(base, "bash"):
		// Git Bash（MSYS）：登录交互模式，保证加载 profile 与提示符
		return []string{"--login", "-i"}
	default: // cmd.exe
		return []string{"/Q", "/K", "chcp 65001>nul"}
	}
}

// platformHomeDir 返回用户主目录（shell 的起始目录）。
func platformHomeDir() string {
	home, _ := os.UserHomeDir()
	return home
}
