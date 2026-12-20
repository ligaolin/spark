package logx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatingWriter(t *testing.T) {
	dir := t.TempDir()
	w, err := New(dir, "user@host", 10, 3)
	if err != nil {
		t.Fatalf("创建写入器失败：%v", err)
	}
	defer w.Close()

	// 每段 6 字节：第一段写满 6；第二段 6+6>10 触发轮转
	for i := 0; i < 4; i++ {
		if _, err := w.Write([]byte("abcdef")); err != nil {
			t.Fatalf("写入失败：%v", err)
		}
	}

	// 当前文件 + 最多 3 份历史
	if got, want := w.Path(), filepath.Join(dir, "user@host.log"); got != want {
		t.Fatalf("当前路径 = %q，期望 %q", got, want)
	}
	archives := 0
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录失败：%v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if name != "user@host.log" {
			archives++
			if !strings.HasPrefix(name, "user@host.") || !strings.HasSuffix(name, ".log") {
				t.Errorf("归档文件名不符合预期：%q", name)
			}
		}
	}
	if archives != 3 {
		t.Fatalf("应保留 3 份归档，实际 %d 份：%v", archives, entries)
	}

	// 当前文件内容应为最后一段
	cur, err := os.ReadFile(filepath.Join(dir, "user@host.log"))
	if err != nil {
		t.Fatalf("读当前日志失败：%v", err)
	}
	if string(cur) != "abcdef" {
		t.Fatalf("当前日志内容 = %q", string(cur))
	}
	// 第一份归档应是最新一次轮转出来的（上一段）
	a1, err := os.ReadFile(filepath.Join(dir, "user@host.1.log"))
	if err != nil {
		t.Fatalf("读归档 1 失败：%v", err)
	}
	if string(a1) != "abcdef" {
		t.Fatalf("归档 1 内容 = %q", string(a1))
	}
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"user@host":              "user@host",
		"a/b\\c:d*e?f":           "a_b_c_d_e_f",
		"  .name.  ":             "name",
		"":                       "",
		"line\r\nbreak":          "line__break",
		strings.Repeat("x", 200): strings.Repeat("x", 120),
		// 多字节字符按 rune 截断，不能切在 UTF-8 中间
		strings.Repeat("中", 200): strings.Repeat("中", 120),
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Errorf("sanitizeName(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestNewRejectsEmptyDir(t *testing.T) {
	if _, err := New("  ", "x", 1024, 1); err == nil {
		t.Fatal("空目录应报错")
	}
}

func TestDefaultDir(t *testing.T) {
	dir := DefaultDir()
	if !strings.HasSuffix(filepath.Clean(dir), filepath.Join("spark", "logs", "terminal")) {
		t.Fatalf("默认日志目录异常：%q", dir)
	}
}
