package agent

import (
	"strings"
	"testing"

	"spark/app/service/ai"
)

func TestInteractiveCommand(t *testing.T) {
	interactive := []string{
		"vim /etc/hosts",
		"sudo nano /etc/nginx/nginx.conf",
		"top",
		"htop",
		"tail -f /var/log/syslog",
		"tail -F /var/log/app.log",
		"journalctl -f",
		"journalctl -u nginx -f",
		"docker logs -f web",
		"docker exec -it web sh",
		"ssh root@10.0.0.1",
		"ssh root@10.0.0.1 uptime",
		"less /etc/passwd",
		"man ls",
		"mysql",
		"psql",
		"read -p 'name: ' x",
		"bash",
		"python3",
		"bash -i",
		"npm run dev",
		"npm start",
		"uvicorn app:app",
		"FOO=1 vim a.txt",
		"cd /tmp && vim a.txt",
	}
	for _, c := range interactive {
		if why, bad := interactiveCommand(c); !bad {
			t.Errorf("expected interactive: %q (why=%q)", c, why)
		}
	}

	nonInteractive := []string{
		"ls -la",
		"tail -n 200 /var/log/syslog",
		"journalctl -n 200 --no-pager",
		"journalctl -fu nginx",
		"docker ps",
		"docker logs --tail 100 web",
		"ssh -o BatchMode=yes root@10.0.0.1 uptime",
		"mysql -e 'show databases'",
		"psql -c 'select 1'",
		"psql -f /tmp/a.sql",
		"bash -c 'echo hi'",
		"python3 app.py",
		"python3 -m pip --version",
		"npm run build",
		"grep -i vim file.txt",
		"echo vim",
		"cat /etc/hosts",
		"vim --version | head -1",
		"crontab -l",
		"systemctl status nginx",
	}
	for _, c := range nonInteractive {
		if why, bad := interactiveCommand(c); bad {
			t.Errorf("expected non-interactive: %q (why=%q)", c, why)
		}
	}
}

func TestRepairDanglingToolCalls(t *testing.T) {
	msgs := []ai.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "check"},
		{Role: "assistant", Content: "", ToolCalls: []ai.ToolCall{
			{ID: "c1", Type: "function", Function: ai.ToolCallFunction{Name: "run_command", Arguments: `{"command":"uptime"}`}},
			{ID: "c2", Type: "function", Function: ai.ToolCallFunction{Name: "run_command", Arguments: `{"command":"df -h"}`}},
		}},
		{Role: "tool", ToolCallID: "c1", Content: "ok"},
	}
	fixed := repairDanglingToolCalls(msgs)
	if len(fixed) != len(msgs)+1 {
		t.Fatalf("expected 1 synthetic tool result, got %d messages: %+v", len(fixed), fixed)
	}
	if fixed[3].Role != "tool" || fixed[3].ToolCallID != "c1" || fixed[4].Role != "tool" || fixed[4].ToolCallID != "c2" {
		t.Fatalf("unexpected repair order: %+v", fixed)
	}
	if !strings.Contains(fixed[4].Content, "中断") {
		t.Fatalf("synthetic result should explain interruption: %q", fixed[4].Content)
	}
	// 已配对的历史不应改动
	complete := append([]ai.Message{}, msgs...)
	complete = append(complete, ai.ToolResult("c2", "ok"))
	got := repairDanglingToolCalls(complete)
	if len(got) != len(complete) {
		t.Fatalf("complete history should stay unchanged, got %d", len(got))
	}
}

func TestPlainMessages(t *testing.T) {
	msgs := []ai.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "看看", ToolCalls: []ai.ToolCall{{ID: "c1"}}},
		{Role: "tool", ToolCallID: "c1", Content: "uptime output"},
		{Role: "assistant", Content: "最终回答"},
	}
	out := plainMessages(msgs)
	if len(out) != 5 {
		t.Fatalf("expected 5 messages, got %d: %+v", len(out), out)
	}
	if out[2].Role != "assistant" || len(out[2].ToolCalls) != 0 {
		t.Fatalf("assistant tool calls should be stripped: %+v", out[2])
	}
	if out[3].Role != "user" || !strings.Contains(out[3].Content, "uptime output") {
		t.Fatalf("tool result should become user context: %+v", out[3])
	}
}

func TestErrorClassification(t *testing.T) {
	if !toolUnsupportedError(assertErr(`API 返回错误（HTTP 400）: {"error":{"message":"This model does not support tools"}}`)) {
		t.Fatal("should detect unsupported tools")
	}
	if !toolUnsupportedError(assertErr("当前模型不支持工具调用")) {
		t.Fatal("should detect chinese unsupported tools message")
	}
	if toolUnsupportedError(assertErr("context_length_exceeded")) {
		t.Fatal("should not classify context error as tool error")
	}
	if !contextTooLongError(assertErr("API 返回错误（HTTP 400）: This model's maximum context length is 8192 tokens")) {
		t.Fatal("should detect context too long")
	}
	if !contextTooLongError(assertErr("prompt is too long: 200000 tokens")) {
		t.Fatal("should detect prompt too long")
	}
	if contextTooLongError(assertErr("rate limit exceeded")) {
		t.Fatal("should not classify rate limit as context error")
	}
}

type strErr string

func (e strErr) Error() string { return string(e) }
func assertErr(s string) error { return strErr(s) }

func TestSetAuthMode(t *testing.T) {
	s := &AgentService{}
	if err := s.SetAuthMode("sid-1", ModeFull); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := s.conv("sid-1").currentMode(); got != ModeFull {
		t.Fatalf("mode = %q, want full", got)
	}
	// 其他会话不受影响
	if got := s.conv("sid-2").currentMode(); got != ModeSensitive {
		t.Fatalf("other session mode = %q, want sensitive", got)
	}
	if err := s.SetAuthMode("sid-1", "bogus"); err == nil {
		t.Fatal("invalid mode should error")
	}
}
