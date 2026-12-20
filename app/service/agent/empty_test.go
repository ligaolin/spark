package agent

import (
	"strings"
	"testing"

	"spark/app/service/ai"
)

func TestEmptyReplyHint(t *testing.T) {
	if got := emptyReplyHint(ai.ToolResponse{}); !strings.Contains(got, "模型没有返回内容") {
		t.Fatalf("default hint = %q", got)
	}
	if got := emptyReplyHint(ai.ToolResponse{Reasoning: "思考", FinishReason: "length"}); !strings.Contains(got, "思考过程") || !strings.Contains(got, "最大输出") {
		t.Fatalf("reasoning hint = %q", got)
	}
	if got := emptyReplyHint(ai.ToolResponse{FinishReason: "length"}); !strings.Contains(got, "最大 token 上限") {
		t.Fatalf("length hint = %q", got)
	}
	if got := emptyReplyHint(ai.ToolResponse{FinishReason: "content_filter"}); !strings.Contains(got, "安全策略") {
		t.Fatalf("content_filter hint = %q", got)
	}
}

func TestIsEmptyToolResponse(t *testing.T) {
	if !isEmptyToolResponse(ai.ToolResponse{Content: "   "}) {
		t.Fatal("blank content should be considered empty")
	}
	if isEmptyToolResponse(ai.ToolResponse{Content: "hi"}) {
		t.Fatal("non-empty content should not be empty")
	}
	if isEmptyToolResponse(ai.ToolResponse{ToolCalls: []ai.ParsedToolCall{{Name: "run_command"}}}) {
		t.Fatal("tool calls should not be empty")
	}
}
