// Package logx 提供按大小轮转的本地日志写入器（会话日志自动落盘用）。
//
// 当前文件固定为 <dir>/<name>.log；写满 maxBytes 后依次滚动为
// <name>.1.log、<name>.2.log … 最多保留 maxFiles 个历史文件，超出删除。
// 所有写入串行执行，可在多个 goroutine 中安全调用。
package logx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// RotatingWriter 是一个按大小轮转的文件写入器。
type RotatingWriter struct {
	mu       sync.Mutex
	dir      string
	name     string
	maxBytes int64
	maxFiles int

	file *os.File
	size int64
	path string
}

// New 创建日志写入器。maxBytes <= 0 时不按大小轮转（仍保留单文件）；
// maxFiles <= 0 时默认为 5。
func New(dir, name string, maxBytes int64, maxFiles int) (*RotatingWriter, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("日志目录不能为空")
	}
	name = sanitizeName(name)
	if name == "" {
		name = "session"
	}
	if maxFiles <= 0 {
		maxFiles = 5
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	w := &RotatingWriter{
		dir:      dir,
		name:     name,
		maxBytes: maxBytes,
		maxFiles: maxFiles,
	}
	if err := w.openLocked(); err != nil {
		return nil, err
	}
	return w, nil
}

// sanitizeName 去掉文件名中不安全的字符（路径分隔符、Windows 保留字符）。
func sanitizeName(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\x00', '\r', '\n', '\t':
			b.WriteByte('_')
		default:
			if r < 0x20 {
				b.WriteByte('_')
			} else {
				b.WriteRune(r)
			}
		}
	}
	out := strings.Trim(b.String(), " .")
	if rs := []rune(out); len(rs) > 120 {
		out = string(rs[:120])
	}
	return out
}

// DefaultDir 返回默认的终端会话日志目录（用户配置目录下，失败时退回临时目录）。
func DefaultDir() string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "spark", "logs", "terminal")
}

func (w *RotatingWriter) currentPath() string {
	return filepath.Join(w.dir, w.name+".log")
}

func (w *RotatingWriter) archivePath(i int) string {
	return filepath.Join(w.dir, fmt.Sprintf("%s.%d.log", w.name, i))
}

// openLocked 以追加方式打开当前日志文件并读取已有大小。调用方须持有 mu。
func (w *RotatingWriter) openLocked() error {
	p := w.currentPath()
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	var size int64
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	w.file = f
	w.size = size
	w.path = p
	return nil
}

// Path 返回当前正在写入的日志文件路径。
func (w *RotatingWriter) Path() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.path
}

// Write 写入数据；超过 maxBytes 时先轮转再写，保证单次写入完整。
func (w *RotatingWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		if err := w.openLocked(); err != nil {
			return 0, err
		}
	}
	if w.maxBytes > 0 && w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

// rotateLocked 关闭当前文件并把历史文件依次后移。调用方须持有 mu。
func (w *RotatingWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	// 删除超出保留数量的最旧归档（保留 .1 .. .maxFiles 共 maxFiles 份历史）
	_ = os.Remove(w.archivePath(w.maxFiles))
	for i := w.maxFiles; i >= 1; i-- {
		src := w.currentPath()
		if i > 1 {
			src = w.archivePath(i - 1)
		}
		dst := w.archivePath(i)
		if _, err := os.Stat(src); err == nil {
			_ = os.Rename(src, dst)
		}
	}
	w.size = 0
	return w.openLocked()
}

// Close 关闭底层文件；可重复调用。
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
