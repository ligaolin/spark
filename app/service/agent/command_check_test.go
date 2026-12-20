package agent

import (
	"strings"
	"testing"
)

func TestIsSingleCommand(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{"ls -la", true},
		{"cat /etc/os-release | grep NAME", true},
		{"echo \"a;b && c\"", true},
		{"cmd 2>&1", true},
		{"cmd &> /tmp/out.log", true},
		{"ls; pwd", false},
		{"ls && pwd", false},
		{"ls || pwd", false},
		{"ls\npwd", false},
		{"ls\r\npwd", false},
		{"sleep 60 & rm -rf /tmp/x", false},
		{"cd /tmp\nrm -rf x", false},
	}
	for _, c := range cases {
		if got := isSingleCommand(c.cmd); got != c.want {
			t.Errorf("isSingleCommand(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}

func TestSplitShellSegmentsNewlineAndAmp(t *testing.T) {
	segments := splitShellSegments("cd /app\nvim config.yml")
	if len(segments) != 2 || strings.TrimSpace(segments[1]) != "vim config.yml" {
		t.Fatalf("newline should split segments, got %q", segments)
	}
	segments = splitShellSegments("sleep 60 & vim a.txt")
	if len(segments) != 2 || strings.TrimSpace(segments[1]) != "vim a.txt" {
		t.Fatalf("bare & should split segments, got %q", segments)
	}
	// 重定向里的 & 不能拆分
	segments = splitShellSegments("cmd 2>&1 | tail -n 5")
	if len(segments) != 2 || strings.TrimSpace(segments[0]) != "cmd 2>&1" {
		t.Fatalf("redirection should stay in one segment, got %q", segments)
	}
}
