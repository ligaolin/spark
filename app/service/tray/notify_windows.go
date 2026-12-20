//go:build windows

package tray

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

// notifySystem 通过 PowerShell 调用 Windows Toast 通知，不引入额外依赖。
func notifySystem(title, body string) error {
	// 依次尝试应用自己的 AppID 与 PowerShell 的 AppID（未注册 AUMID 时更稳）
	for _, appID := range []string{"Spark 终端", `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`} {
		if err := showToast(appID, title, body); err == nil {
			return nil
		}
	}
	return errors.New("系统通知发送失败")
}

func showToast(appID, title, body string) error {
	xml := fmt.Sprintf(
		`<toast><visual><binding template="ToastText02"><text id="1">%s</text><text id="2">%s</text></binding></visual></toast>`,
		xmlEscape(title), xmlEscape(body),
	)
	script := strings.Join([]string{
		"$ErrorActionPreference = 'Stop'",
		"[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null",
		"[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] > $null",
		"$xml = New-Object Windows.Data.Xml.Dom.XmlDocument",
		"$xml.LoadXml('" + strings.ReplaceAll(xml, "'", "''") + "')",
		"$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)",
		"[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('" + strings.ReplaceAll(appID, "'", "''") + "').Show($toast)",
	}, "\n")

	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-EncodedCommand", encodeUTF16LE(script))
	// powershell.exe 是控制台程序，仅靠 -WindowStyle Hidden 仍会先创建再隐藏控制台窗口，
	// 从 GUI 进程启动时会闪现黑窗口。用 CREATE_NO_WINDOW 让进程完全没有控制台。
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		return errors.New("发送通知超时")
	}
}

func encodeUTF16LE(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, len(u)*2)
	for _, v := range u {
		b = append(b, byte(v), byte(v>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}
