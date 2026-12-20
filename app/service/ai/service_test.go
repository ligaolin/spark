package ai

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChatTextUnmarshal(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"string", `"hello"`, "hello"},
		{"null", `null`, ""},
		{"parts", `[{"type":"text","text":"a"},{"type":"text","text":"b"}]`, "ab"},
		{"object ignored", `{"type":"x"}`, ""},
		{"number ignored", `123`, ""},
	}
	for _, tc := range cases {
		var ct chatText
		if err := json.Unmarshal([]byte(tc.in), &ct); err != nil {
			t.Fatalf("%s: unmarshal error: %v", tc.name, err)
		}
		if string(ct) != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, ct, tc.want)
		}
	}
}

func TestRespErrorUnmarshal(t *testing.T) {
	var obj struct {
		Error *respError `json:"error"`
	}
	if err := json.Unmarshal([]byte(`{"error":{"message":"rate limited","type":"rate_limit","code":429}}`), &obj); err != nil {
		t.Fatal(err)
	}
	if got := obj.Error.String(); !strings.Contains(got, "rate limited") || !strings.Contains(got, "429") {
		t.Fatalf("object error = %q", got)
	}
	obj.Error = nil
	if err := json.Unmarshal([]byte(`{"error":"bad gateway"}`), &obj); err != nil {
		t.Fatal(err)
	}
	if got := obj.Error.String(); got != "bad gateway" {
		t.Fatalf("string error = %q", got)
	}
}

func TestDecodeChatCompletionBody(t *testing.T) {
	body := `{
  "choices": [{
    "message": {"content": "你好", "reasoning_content": "思考中"},
    "finish_reason": "stop"
  }]
}`
	content, reasoning, finish, calls, usage, err := decodeChatCompletionBody(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if content != "你好" || reasoning != "思考中" || finish != "stop" || len(calls) != 0 {
		t.Fatalf("unexpected decode result: %q %q %q %+v", content, reasoning, finish, calls)
	}
	if usage != nil {
		t.Fatalf("expected nil usage, got %+v", usage)
	}

	_, _, _, _, _, err = decodeChatCompletionBody(strings.NewReader(`{"error":{"message":"invalid api key","code":401}}`))
	if err == nil || !strings.Contains(err.Error(), "invalid api key") {
		t.Fatalf("expected in-body error surfaced, got %v", err)
	}

	_, _, _, _, _, err = decodeChatCompletionBody(strings.NewReader(``))
	if err == nil {
		t.Fatal("empty body should error")
	}
}

func TestParseSSEChunks(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"先想想"},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"delta":{"content":"你"},"finish_reason":null}]}`,
		`data: {"choices":[{"delta":{"content":[{"type":"text","text":"好"}]},"finish_reason":null}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
	}, "\n")
	var got strings.Builder
	if err := parseSSEChunks(context.Background(), strings.NewReader(sse), func(s string) { got.WriteString(s) }); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if got.String() != "你好" {
		t.Fatalf("got %q, want 你好", got.String())
	}
}

func TestParseSSEChunksSurfacesInBandError(t *testing.T) {
	sse := "data: {\"error\":{\"message\":\"upstream overloaded\",\"code\":503}}\n\ndata: [DONE]\n"
	err := parseSSEChunks(context.Background(), strings.NewReader(sse), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "upstream overloaded") || !strings.Contains(err.Error(), "503") {
		t.Fatalf("expected in-band error surfaced, got %v", err)
	}
}

func TestParseSSEChunksTopLevelError(t *testing.T) {
	sse := "data: {\"message\":\"invalid model\",\"code\":400}\n"
	err := parseSSEChunks(context.Background(), strings.NewReader(sse), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "invalid model") {
		t.Fatalf("expected top-level error surfaced, got %v", err)
	}
}

func TestParseSSEChunksNonStreamJSONFallback(t *testing.T) {
	body := `{
  "choices": [
    {"message": {"content": "整段 JSON 响应"}}
  ]
}`
	var got strings.Builder
	if err := parseSSEChunks(context.Background(), strings.NewReader(body), func(s string) { got.WriteString(s) }); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.String() != "整段 JSON 响应" {
		t.Fatalf("got %q", got.String())
	}
}

func TestParseSSEChunksReasoningOnly(t *testing.T) {
	sse := `data: {"choices":[{"delta":{"reasoning_content":"一直在思考"},"finish_reason":"length"}]}` + "\n" +
		`data: [DONE]`
	err := parseSSEChunks(context.Background(), strings.NewReader(sse), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "思考内容") {
		t.Fatalf("expected reasoning-only hint, got %v", err)
	}
}

func TestParseSSEChunksEmptyStream(t *testing.T) {
	err := parseSSEChunks(context.Background(), strings.NewReader("data: [DONE]\n"), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "没有返回任何内容") {
		t.Fatalf("expected empty response error, got %v", err)
	}
}

func TestConsumeToolStreamAccumulatesToolCalls(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"我来看看"},"finish_reason":null}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"run_command","arguments":"{\"command\":"}}]},"finish_reason":null}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"df -h\"}"}}]},"finish_reason":null}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}, "\n")
	var streamed strings.Builder
	resp, err := consumeToolStream(context.Background(), strings.NewReader(sse), func(s string) { streamed.WriteString(s) })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Content != "我来看看" || streamed.String() != "我来看看" {
		t.Fatalf("content = %q, streamed = %q", resp.Content, streamed.String())
	}
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("finish reason = %q", resp.FinishReason)
	}
	if len(resp.ToolCalls) != 1 || len(resp.RawCalls) != 1 {
		t.Fatalf("tool calls = %+v raw = %+v", resp.ToolCalls, resp.RawCalls)
	}
	tc := resp.ToolCalls[0]
	if tc.ID != "call_1" || tc.Name != "run_command" || tc.Arguments["command"] != "df -h" {
		t.Fatalf("unexpected tool call: %+v", tc)
	}
}

func TestConsumeToolStreamSurfacesError(t *testing.T) {
	sse := "data: {\"error\":{\"message\":\"model not found\",\"code\":404}}\n"
	_, err := consumeToolStream(context.Background(), strings.NewReader(sse), nil)
	if err == nil || !strings.Contains(err.Error(), "model not found") {
		t.Fatalf("expected error, got %v", err)
	}
}

func TestConsumeToolStreamNonStreamJSON(t *testing.T) {
	body := `{"choices":[{"message":{"content":"完整响应","tool_calls":[{"id":"c1","type":"function","function":{"name":"run_command","arguments":"{\"command\":\"uptime\"}"}}]},"finish_reason":"tool_calls"}]}`
	resp, err := consumeToolStream(context.Background(), strings.NewReader(body), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Content != "完整响应" || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Arguments["command"] != "uptime" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestConsumeToolStreamReasoningOnly(t *testing.T) {
	sse := `data: {"choices":[{"delta":{"reasoning_content":"想很久"},"finish_reason":"length"}]}` + "\n" + `data: [DONE]`
	resp, err := consumeToolStream(context.Background(), strings.NewReader(sse), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Content != "" || len(resp.ToolCalls) != 0 {
		t.Fatalf("expected empty content, got %+v", resp)
	}
	if resp.Reasoning != "想很久" || resp.FinishReason != "length" {
		t.Fatalf("reasoning/finish not captured: %+v", resp)
	}
}

func TestUsageParsedFromStreamAndNonStream(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"ok"}}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17}}`,
		`data: [DONE]`,
	}, "\n")
	resp, err := consumeToolStream(context.Background(), strings.NewReader(sse), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage == nil || resp.Usage.PromptTokens != 12 || resp.Usage.CompletionTokens != 5 || resp.Usage.TotalTokens != 17 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}

	var got strings.Builder
	usage, err := parseSSEChunksWithUsage(context.Background(), strings.NewReader(sse), func(s string) { got.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != "ok" || usage == nil || usage.TotalTokens != 17 {
		t.Fatalf("content=%q usage=%+v", got.String(), usage)
	}

	body := `{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`
	_, _, _, _, bodyUsage, err := decodeChatCompletionBody(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if bodyUsage == nil || bodyUsage.TotalTokens != 5 {
		t.Fatalf("non-stream usage = %+v", bodyUsage)
	}
}

func TestIdleWatchdog(t *testing.T) {
	pr, pw := io.Pipe()
	var timedOut atomic.Bool
	wd := newIdleWatchdog(pr, func() {
		timedOut.Store(true)
		_ = pw.Close()
	}, 30*time.Millisecond)
	defer wd.Stop()
	buf := make([]byte, 16)
	_, err := wd.Read(buf)
	if err == nil || !strings.Contains(err.Error(), "stream idle timeout") {
		t.Fatalf("expected idle timeout error, got %v", err)
	}
	if !timedOut.Load() {
		t.Fatal("cancel should have been called on timeout")
	}
	_ = pr.Close()
}

func TestConsumeToolStreamContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := consumeToolStream(ctx, strings.NewReader(`data: {"choices":[{"delta":{"content":"x"}}]}`+"\n"), nil)
	if err == nil || !strings.Contains(err.Error(), "已停止生成") {
		t.Fatalf("expected stop error, got %v", err)
	}
}
