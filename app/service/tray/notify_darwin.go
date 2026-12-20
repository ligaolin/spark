//go:build darwin

package tray

import (
	"os/exec"
	"strings"
)

// notifySystem 使用 osascript 发送 macOS 通知。
func notifySystem(title, body string) error {
	script := `display notification "` + escapeAppleScript(body) + `" with title "` + escapeAppleScript(title) + `"`
	return exec.Command("osascript", "-e", script).Run()
}

func escapeAppleScript(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return r.Replace(s)
}
