package terminal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"spark/app/service/sshlib"
	"spark/app/service/types"

	sftplib "github.com/pkg/sftp"
)

// Shell 集成片段标记：卸载时按标记整块移除，重复安装不会叠加。
const (
	shellIntegBegin = "# >>> spark shell integration >>>"
	shellIntegEnd   = "# <<< spark shell integration <<<"
)

const bashSnippet = shellIntegBegin + `
# 由 Spark 终端显式安装：每次显示提示符前上报工作目录（OSC 7），用于断线重连恢复目录
__spark_osc7() {
  printf '\033]7;file://%s%s\033\\' "${HOSTNAME:-localhost}" "$PWD"
}
# bash 5.1+ 支持 PROMPT_COMMAND 数组：按数组追加，避免覆盖其他钩子
if [ "${BASH_VERSINFO[0]:-0}" -gt 5 ] || { [ "${BASH_VERSINFO[0]:-0}" -eq 5 ] && [ "${BASH_VERSINFO[1]:-0}" -ge 1 ]; }; then
  case " ${PROMPT_COMMAND[*]:-} " in
    *" __spark_osc7 "*) ;;
    *) PROMPT_COMMAND+=(__spark_osc7) ;;
  esac
else
  case "${PROMPT_COMMAND:-}" in
    *__spark_osc7*) ;;
    *) PROMPT_COMMAND="__spark_osc7${PROMPT_COMMAND:+;$PROMPT_COMMAND}" ;;
  esac
fi
` + shellIntegEnd + "\n"

const zshSnippet = shellIntegBegin + `
# 由 Spark 终端显式安装：每次显示提示符前上报工作目录（OSC 7），用于断线重连恢复目录
__spark_osc7() {
  printf '\033]7;file://%s%s\033\\' "${HOST:-localhost}" "$PWD"
}
if [[ -o interactive ]]; then
  precmd_functions=(${precmd_functions:#__spark_osc7} __spark_osc7)
fi
` + shellIntegEnd + "\n"

const fishSnippet = shellIntegBegin + `
# 由 Spark 终端显式安装：每次显示提示符前上报工作目录（OSC 7），用于断线重连恢复目录
function __spark_osc7 --on-event fish_prompt
    printf '\033]7;file://%s%s\033\\' (hostname) "$PWD"
end
` + shellIntegEnd + "\n"

// shellIntegrationSnippet 返回指定 shell 的集成片段；不支持的 shell 返回错误。
func shellIntegrationSnippet(shell string) (string, error) {
	switch shell {
	case "bash":
		return bashSnippet, nil
	case "zsh":
		return zshSnippet, nil
	case "fish":
		return fishSnippet, nil
	default:
		return "", fmt.Errorf("暂不支持的 shell：%s（支持 bash / zsh / fish）", shell)
	}
}

// section 根据 shell 名称决定 rc 文件相对用户主目录的路径。
func shellRcRel(shell string) string {
	switch shell {
	case "zsh":
		return ".zshrc"
	case "fish":
		return ".config/fish/config.fish"
	default:
		return ".bashrc"
	}
}

// 移除已有标记块（可能多次），返回清理后的内容。
func stripShellIntegration(content string) string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	inBlock := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if trimmed == shellIntegBegin {
			inBlock = true
			continue
		}
		if inBlock {
			if trimmed == shellIntegEnd {
				inBlock = false
			}
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// detectRemoteShell 通过一次 exec 获取远端 $HOME 与 $SHELL，并归一化为 bash / zsh / fish。
func detectRemoteShell(client *sshlib.Client) (shell, home string, err error) {
	out, err := runClientCmd(client, `printf '%s\n%s\n' "$HOME" "${SHELL:-}"`)
	if err != nil {
		return "", "", fmt.Errorf("探测远端 shell 失败：%w", err)
	}
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	if len(lines) > 0 {
		home = strings.TrimSpace(lines[0])
	}
	rawShell := ""
	if len(lines) > 1 {
		rawShell = strings.TrimSpace(lines[1])
	}
	if home == "" {
		if p, perr := runClientCmd(client, `cd ~ && pwd`); perr == nil {
			home = strings.TrimSpace(p)
		}
	}
	if home == "" {
		return "", "", errors.New("无法确定远端用户主目录")
	}
	base := strings.ToLower(path.Base(rawShell))
	switch {
	case strings.Contains(base, "zsh"):
		shell = "zsh"
	case strings.Contains(base, "fish"):
		shell = "fish"
	case strings.Contains(base, "bash"):
		shell = "bash"
	default:
		// 登录 shell 未设置或为其他名字时，尝试读取 /etc/passwd 兜底
		if out2, err2 := runClientCmd(client, `getent passwd "$(id -u)" 2>/dev/null | cut -d: -f7`); err2 == nil {
			b2 := strings.ToLower(path.Base(strings.TrimSpace(out2)))
			if strings.Contains(b2, "zsh") {
				shell = "zsh"
			} else if strings.Contains(b2, "fish") {
				shell = "fish"
			} else if strings.Contains(b2, "bash") {
				shell = "bash"
			}
		}
		if shell == "" {
			shell = "bash"
		}
	}
	home = strings.TrimSpace(home)
	if len(home) > 1 {
		home = strings.TrimRight(home, "/")
	}
	return shell, home, nil
}

// runClientCmd 在已建立的 SSH 连接上执行命令并返回标准输出（15 秒超时）。
func runClientCmd(client *sshlib.Client, cmd string) (string, error) {
	if client == nil {
		return "", errors.New("SSH 连接不可用")
	}
	sess, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	var stdout strings.Builder
	sess.Stdout = &stdout
	if err := sess.Start(cmd); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return stdout.String(), err
		}
		return stdout.String(), nil
	case <-time.After(15 * time.Second):
		_ = sess.Close()
		return "", errors.New("执行命令超时")
	}
}

// shellIntegrationInfo 读取远端 rc 文件，返回当前 shell、rc 路径与安装状态。
func shellIntegrationInfo(sess *sshSession) (types.ShellIntegrationInfo, string, error) {
	shell, home, err := detectRemoteShell(sess.client)
	if err != nil {
		return types.ShellIntegrationInfo{}, "", err
	}
	snippet, serr := shellIntegrationSnippet(shell)
	rcPath := path.Join(home, shellRcRel(shell))
	info := types.ShellIntegrationInfo{
		Shell:   shell,
		RcFile:  rcPath,
		Snippet: snippet,
	}
	if serr != nil {
		return info, "", nil
	}
	content, rerr := readRemoteRc(sess, rcPath)
	if rerr == nil {
		info.Installed = strings.Contains(content, shellIntegBegin)
	}
	return info, content, nil
}

func readRemoteRc(sess *sshSession, rcPath string) (string, error) {
	cl, err := sftplib.NewClient(sess.client.Client)
	if err != nil {
		return "", err
	}
	defer cl.Close()
	f, err := cl.Open(rcPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// resolveRemoteSymlink 沿 SFTP 符号链接解析出最终真实路径（最多 8 层）。
// 原子写必须落到链接目标上，否则 rename 会把软链本身替换成普通文件。
func resolveRemoteSymlink(cl *sftplib.Client, p string) string {
	cur := p
	for i := 0; i < 8; i++ {
		fi, err := cl.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			return cur
		}
		target, err := cl.ReadLink(cur)
		if err != nil || target == "" {
			return cur
		}
		if !path.IsAbs(target) {
			target = path.Join(path.Dir(cur), target)
		}
		cur = path.Clean(target)
	}
	return cur
}

func writeRemoteRc(sess *sshSession, rcPath, content string) error {
	cl, err := sftplib.NewClient(sess.client.Client)
	if err != nil {
		return err
	}
	defer cl.Close()
	// 若 rc 文件是软链（如 dotfiles 管理），写到真实目标而非替换软链本身
	realPath := resolveRemoteSymlink(cl, rcPath)
	if err := cl.MkdirAll(path.Dir(realPath)); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if fi, serr := cl.Stat(realPath); serr == nil {
		perm = fi.Mode().Perm()
	}
	// 原子写：同目录临时文件写完再 rename，避免中途失败截断原 rc 文件
	tmp := path.Join(path.Dir(realPath), fmt.Sprintf(".%s.spark-tmp-%d", path.Base(realPath), time.Now().UnixNano()))
	f, err := cl.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = cl.Remove(tmp)
		}
	}()
	if _, err := f.Write([]byte(content)); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = cl.Chmod(tmp, perm)
	if err := cl.PosixRename(tmp, realPath); err != nil {
		if err2 := cl.Rename(tmp, realPath); err2 != nil {
			return err2
		}
	}
	cleanup = false
	return nil
}

// ShellIntegrationStatus 查询当前会话的 shell 类型、rc 文件与片段安装状态。
func (t *TerminalService) ShellIntegrationStatus(id string) (types.ShellIntegrationInfo, error) {
	sess := t.get(id)
	if sess == nil {
		return types.ShellIntegrationInfo{}, fmt.Errorf("终端会话 %q 不存在", id)
	}
	info, _, err := shellIntegrationInfo(sess)
	return info, err
}

// InstallShellIntegration 把带标记的集成片段写入远端 shell 的 rc 文件（幂等、可卸载）。
// 仅在用户显式调用时执行，应用启动 / 建连不会自动注入任何内容。
func (t *TerminalService) InstallShellIntegration(id string) (types.ShellIntegrationInfo, error) {
	sess := t.get(id)
	if sess == nil {
		return types.ShellIntegrationInfo{}, fmt.Errorf("终端会话 %q 不存在", id)
	}
	shell, home, err := detectRemoteShell(sess.client)
	if err != nil {
		return types.ShellIntegrationInfo{}, err
	}
	snippet, err := shellIntegrationSnippet(shell)
	if err != nil {
		return types.ShellIntegrationInfo{}, err
	}
	rcPath := path.Join(home, shellRcRel(shell))
	content, err := readRemoteRc(sess, rcPath)
	if err != nil {
		return types.ShellIntegrationInfo{}, err
	}
	cleaned := stripShellIntegration(content)
	if cleaned != "" && !strings.HasSuffix(cleaned, "\n") {
		cleaned += "\n"
	}
	if cleaned != "" && !strings.HasSuffix(cleaned, "\n\n") {
		cleaned += "\n"
	}
	next := cleaned + snippet
	if err := writeRemoteRc(sess, rcPath, next); err != nil {
		return types.ShellIntegrationInfo{}, fmt.Errorf("写入 %s 失败：%w", rcPath, err)
	}
	return types.ShellIntegrationInfo{
		Shell:     shell,
		RcFile:    rcPath,
		Installed: true,
		Snippet:   snippet,
	}, nil
}

// UninstallShellIntegration 从远端 rc 文件移除带标记的集成片段。
func (t *TerminalService) UninstallShellIntegration(id string) (types.ShellIntegrationInfo, error) {
	sess := t.get(id)
	if sess == nil {
		return types.ShellIntegrationInfo{}, fmt.Errorf("终端会话 %q 不存在", id)
	}
	shell, home, err := detectRemoteShell(sess.client)
	if err != nil {
		return types.ShellIntegrationInfo{}, err
	}
	rcPath := path.Join(home, shellRcRel(shell))
	snippet, _ := shellIntegrationSnippet(shell)
	info := types.ShellIntegrationInfo{Shell: shell, RcFile: rcPath, Snippet: snippet}
	content, err := readRemoteRc(sess, rcPath)
	if err != nil {
		return info, err
	}
	if !strings.Contains(content, shellIntegBegin) {
		return info, nil
	}
	cleaned := stripShellIntegration(content)
	if err := writeRemoteRc(sess, rcPath, cleaned); err != nil {
		return info, fmt.Errorf("写入 %s 失败：%w", rcPath, err)
	}
	return info, nil
}
