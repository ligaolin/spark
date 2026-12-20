// Package shellmenu registers the Windows Explorer right-click menu entries
// ("Spark 终端打开" / "Spark 编辑器打开") and delivers the resulting launch
// requests (open terminal / open editor at a path) to the frontend.
package shellmenu

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"spark/app/service/settings"
)

// KeyEnabled 是资源管理器右键菜单开关的设置键（"1" 开启，默认开启）。
const KeyEnabled = "shellMenu.enabled"

// LaunchRequest describes an "open in Spark" request from the shell context menu.
type LaunchRequest struct {
	Kind  string `json:"kind"`  // "terminal" | "editor"
	Path  string `json:"path"`  // absolute path (file or directory)
	IsDir bool   `json:"isDir"` // whether Path is a directory
}

// ShellMenuService holds a pending launch request until the frontend consumes
// it. This covers the first-instance case where the request arrives before the
// Vue frontend has mounted and subscribed to events; for later (second
// instance) launches the request is also emitted live via the "app:open" event.
type ShellMenuService struct {
	mu      sync.Mutex
	pending *LaunchRequest
}

// ServiceName implements application.ServiceName.
func (s *ShellMenuService) ServiceName() string { return "ShellMenuService" }

// Consume returns and clears the pending launch request (nil if none).
func (s *ShellMenuService) Consume() (*LaunchRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.pending
	s.pending = nil
	return r, nil
}

// SetPending stores a request for the frontend to consume on startup.
func (s *ShellMenuService) SetPending(r *LaunchRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = r
}

// SetEnabled 根据开关注册或移除资源管理器右键菜单，并持久化设置。
func (s *ShellMenuService) SetEnabled(enabled bool) error {
	if enabled {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("获取可执行文件路径失败: %w", err)
		}
		if err := Register(exe); err != nil {
			return fmt.Errorf("注册右键菜单失败: %w", err)
		}
		if err := settings.Set(KeyEnabled, "1"); err != nil {
			return err
		}
		return nil
	}
	if err := Unregister(); err != nil {
		return fmt.Errorf("移除右键菜单失败: %w", err)
	}
	if err := settings.Set(KeyEnabled, "0"); err != nil {
		return err
	}
	return nil
}

// IsEnabled 报告右键菜单开关是否开启（默认开启）。
func (s *ShellMenuService) IsEnabled() bool {
	return settings.GetString(KeyEnabled, "1") != "0"
}

// ParseArgs extracts a launch request from a process argument list. It accepts
// "--terminal <path>" and "--editor <path>" (the forms written into the
// Windows registry). The path is stat'd so the frontend knows whether it is a
// file or a directory.
func ParseArgs(args []string) *LaunchRequest {
	kind := ""
	path := ""
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--terminal":
			kind, path = "terminal", args[i+1]
		case "--editor":
			kind, path = "editor", args[i+1]
		}
	}
	if kind == "" || strings.TrimSpace(path) == "" {
		return nil
	}
	path = filepath.Clean(path)
	isDir := false
	if st, err := os.Stat(path); err == nil {
		isDir = st.IsDir()
	}
	return &LaunchRequest{Kind: kind, Path: path, IsDir: isDir}
}
