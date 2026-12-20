package tray

import (
	"fmt"
	"strings"
)

// TrayService 提供托盘进度提示与系统通知能力。
type TrayService struct{}

// ServiceName implements application.ServiceName.
func (s *TrayService) ServiceName() string { return "TrayService" }

// SetTooltip 更新托盘图标悬停提示；空字符串恢复默认提示。
func SetTooltip(text string) {
	if text == "" {
		text = trayTooltip
	}
	trayMu.Lock()
	defer trayMu.Unlock()
	if trayRef == nil {
		return
	}
	trayRef.SetTooltip(text)
}

// SetTransferProgress 更新托盘悬停提示里的传输进度；percent < 0 表示清除进度。
func (s *TrayService) SetTransferProgress(percent int, label string) {
	if percent < 0 {
		SetTooltip(trayTooltip)
		return
	}
	if percent > 100 {
		percent = 100
	}
	if strings.TrimSpace(label) == "" {
		label = "正在传输"
	}
	SetTooltip(fmt.Sprintf("%s · %s %d%%", trayTooltip, label, percent))
}

// Notify 发送系统通知（传输完成/失败等）；是否调用由前端按设置决定。
func (s *TrayService) Notify(title, body string) error {
	if strings.TrimSpace(title) == "" {
		title = trayTooltip
	}
	return notifySystem(title, body)
}
