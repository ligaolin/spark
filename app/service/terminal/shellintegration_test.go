package terminal

import "testing"

func TestStripShellIntegration(t *testing.T) {
	base := "export A=1\n"
	next := base + "\n" + bashSnippet + "export B=2\n"
	cleaned := stripShellIntegration(next)
	if cleaned == next {
		t.Fatal("marker block should be removed")
	}
	want := "export A=1\n\nexport B=2\n"
	if cleaned != want {
		t.Fatalf("cleaned = %q, want %q", cleaned, want)
	}
	// 没有标记块时内容保持不变
	if got := stripShellIntegration(base); got != base {
		t.Fatalf("unchanged content altered: %q", got)
	}
}

func TestShellIntegrationSnippet(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		s, err := shellIntegrationSnippet(shell)
		if err != nil || s == "" {
			t.Fatalf("snippet(%s) = %q, %v", shell, s, err)
		}
		if !contains(s, shellIntegBegin) || !contains(s, shellIntegEnd) {
			t.Fatalf("snippet(%s) missing markers", shell)
		}
	}
	if _, err := shellIntegrationSnippet("csh"); err == nil {
		t.Fatal("unsupported shell should fail")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
