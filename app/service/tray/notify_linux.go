//go:build linux

package tray

import (
	"errors"
	"os/exec"
)

// notifySystem 调用桌面环境的 notify-send 发送通知。
func notifySystem(title, body string) error {
	path, err := exec.LookPath("notify-send")
	if err != nil {
		return errors.New("系统未安装 notify-send，无法发送通知")
	}
	return exec.Command(path, "--app-name=Spark", title, body).Run()
}
