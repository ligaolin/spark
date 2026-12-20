//go:build !windows && !darwin && !linux

package tray

import "errors"

// notifySystem 在不支持的平台返回错误（调用方忽略）。
func notifySystem(_, _ string) error {
	return errors.New("当前平台不支持系统通知")
}
