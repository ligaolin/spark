package sftp

import (
	"testing"
	"time"
)

func mf(size int64, mt time.Time) mirrorFile {
	return mirrorFile{size: size, mtime: mt}
}

func TestUnderSkippedDir(t *testing.T) {
	skipped := []string{"a", "x/y"}
	cases := []struct {
		rel  string
		want bool
	}{
		{"a", true},
		{"a/file.txt", true},
		{"ab/file.txt", false},
		{"x/y/z/file.txt", true},
		{"x/z/file.txt", false},
		{"b/file.txt", false},
	}
	for _, c := range cases {
		if got := underSkippedDir(c.rel, skipped); got != c.want {
			t.Errorf("underSkippedDir(%q) = %v, want %v", c.rel, got, c.want)
		}
	}
	if underSkippedDir("a/file.txt", nil) {
		t.Error("nil skipped dirs should never match")
	}
}

// 上传方向：本地目录不可读时，远程同路径文件不应被当作“多余”删除。
func TestBuildMirrorDiffUploadProtectsUnreadableLocal(t *testing.T) {
	now := time.Now()
	locals := map[string]mirrorFile{
		"ok.txt": mf(10, now),
	}
	remotes := map[string]mirrorFile{
		"ok.txt":           mf(10, now),
		"secret/a.txt":     mf(5, now),
		"other/extra.txt":  mf(6, now),
		"secret/sub/b.txt": mf(7, now),
	}
	diff := buildMirrorDiff("upload", true, locals, remotes, []string{"secret"}, nil)

	var actions []string
	for _, it := range diff.Items {
		actions = append(actions, it.Rel+"|"+it.Action)
	}
	// 仅 other/extra.txt 是真正可确认的多余文件；secret 子树必须保留
	if len(diff.Items) != 1 || actions[0] != "other/extra.txt|delete-remote" {
		t.Fatalf("unexpected items: %v", actions)
	}
	if len(diff.Warnings) != 1 {
		t.Fatalf("expected local warning, got %v", diff.Warnings)
	}
}

// 下载方向：远程目录不可读时，本地同路径文件不应被当作“多余”删除。
func TestBuildMirrorDiffDownloadProtectsUnreadableRemote(t *testing.T) {
	now := time.Now()
	locals := map[string]mirrorFile{
		"ok.txt":           mf(10, now),
		"secret/local.txt": mf(3, now),
		"extra/local.txt":  mf(4, now),
	}
	remotes := map[string]mirrorFile{
		"ok.txt":         mf(10, now),
		"remote/new.txt": mf(8, now),
	}
	diff := buildMirrorDiff("download", true, locals, remotes, nil, []string{"secret"})

	got := map[string]string{}
	for _, it := range diff.Items {
		got[it.Rel] = it.Action
	}
	if len(got) != 2 {
		t.Fatalf("unexpected items: %+v", diff.Items)
	}
	if got["remote/new.txt"] != "download" {
		t.Errorf("remote/new.txt should be downloaded, got %q", got["remote/new.txt"])
	}
	if got["extra/local.txt"] != "delete-local" {
		t.Errorf("extra/local.txt should be deleted, got %q", got["extra/local.txt"])
	}
	if _, ok := got["secret/local.txt"]; ok {
		t.Error("secret/local.txt must be protected when remote dir unreadable")
	}
	if len(diff.Warnings) != 1 || diff.Warnings[0] != "远程子目录无法读取，已跳过：secret" {
		t.Errorf("unexpected warnings: %v", diff.Warnings)
	}
}

// 不开启删除时行为保持不变：mtime/size 差异判定为 changed。
func TestBuildMirrorDiffChangedAndBytes(t *testing.T) {
	now := time.Now()
	locals := map[string]mirrorFile{
		"same.txt":    mf(10, now),
		"changed.txt": mf(11, now.Add(time.Minute)),
	}
	remotes := map[string]mirrorFile{
		"same.txt":    mf(10, now),
		"changed.txt": mf(10, now),
	}
	diff := buildMirrorDiff("upload", false, locals, remotes, nil, nil)
	if len(diff.Items) != 1 || diff.Items[0].Rel != "changed.txt" || diff.Items[0].Action != "upload" || diff.Items[0].Reason != "changed" {
		t.Fatalf("unexpected diff: %+v", diff.Items)
	}
	if diff.Bytes != 11 {
		t.Fatalf("expected bytes=11, got %d", diff.Bytes)
	}
	if len(diff.Warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", diff.Warnings)
	}
}
