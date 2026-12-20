package local

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteFileAtomicAndPerms(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "note.txt")

	l := &LocalService{}
	if err := l.WriteFile(p, "hello"); err != nil {
		t.Fatalf("write new: %v", err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != "hello" {
		t.Fatalf("content = %q err=%v", got, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.WriteFile(p, "world"); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	got, err = os.ReadFile(p)
	if err != nil || string(got) != "world" {
		t.Fatalf("content after overwrite = %q err=%v", got, err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("perm = %o, want 600", st.Mode().Perm())
		}
	}
	// 不应遗留临时文件
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "spark-tmp-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestWriteFileFollowsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	l := &LocalService{}
	if err := l.WriteFile(link, "new"); err != nil {
		t.Fatalf("write via symlink: %v", err)
	}
	// 软链本身仍是软链，内容写到真实目标
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced by a regular file")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "new" {
		t.Fatalf("target content = %q err=%v", data, err)
	}
}
