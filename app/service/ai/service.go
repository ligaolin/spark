// Package ai provides BYOK (bring-your-own-key) chat completions over an
// OpenAI-compatible API. The API key is stored encrypted via the secure
// package; streamed tokens are pushed to the frontend through the "ai:delta"
// event keyed by a request id.
package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"spark/app/model"
	"spark/app/service/db"
	"spark/app/service/secure"
	"spark/app/service/settings"
	"spark/app/service/types"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Setting keys persisted in the settings table. The API key is encrypted
// before storage; the remaining fields are plain-text configuration.
const (
	keyBaseURL      = "ai.baseUrl"
	keyModel        = "ai.model"
	keyTemperature  = "ai.temperature"
	keyMaxTokens    = "ai.maxTokens"
	keySystemPrompt = "ai.systemPrompt"
	keyAPIKey       = "ai.apiKey" // encrypted
	// keyActiveProvider 当前启用的多接口配置 id（空表示未使用多接口）
	keyActiveProvider = "ai.activeProvider"
)

// AIService exposes BYOK chat completions to the frontend.
type AIService struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

// ServiceName implements application.ServiceName.
func (s *AIService) ServiceName() string { return "AIService" }

// ---------- 消息与工具类型 ----------

// Message is one turn in a chat conversation. Compared with the frontend-facing
// DTO types.ChatMessage it additionally carries the fields the OpenAI
// tool-calling protocol defines: an assistant turn may request tool_calls, and
// every tool turn must echo the matching tool_call_id. Feeding tool results
// back through the real protocol (instead of faking them as chat text) is what
// keeps tool use reliable across providers.
type Message struct {
	Role       string     `json:"role"` // system | user | assistant | tool
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// SystemMessage / UserMessage / AssistantMessage build plain text turns.
func SystemMessage(content string) Message    { return Message{Role: "system", Content: content} }
func UserMessage(content string) Message      { return Message{Role: "user", Content: content} }
func AssistantMessage(content string) Message { return Message{Role: "assistant", Content: content} }

// AssistantToolCalls builds the assistant turn that requested the given tools.
// The calls must be echoed back verbatim so the matching tool results line up.
func AssistantToolCalls(calls []ToolCall) Message {
	return Message{Role: "assistant", ToolCalls: calls}
}

// ToolResult builds the tool turn carrying one tool call's output back.
func ToolResult(callID, content string) Message {
	return Message{Role: "tool", ToolCallID: callID, Content: content}
}

// Tool describes one function-calling tool definition.
type Tool struct {
	Type     string   `json:"type"` // "function"
	Function ToolFunc `json:"function"`
}

// ToolFunc is the function schema of a tool.
type ToolFunc struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall is one tool call in wire format (arguments is a JSON string).
type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"` // "function"
	Function ToolCallFunction `json:"function"`
}

// ToolCallFunction is the name plus the raw JSON arguments of one tool call.
type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ParsedToolCall is a tool call with its arguments already decoded.
type ParsedToolCall struct {
	ID        string
	Name      string
	Arguments map[string]any
}

// ToolResponse is one assistant turn returned by a tool-calling request:
// the natural-language content (possibly empty), the decoded tool calls, and
// the raw wire calls to append to the conversation history.
type ToolResponse struct {
	Content   string
	ToolCalls []ParsedToolCall
	RawCalls  []ToolCall
	// Reasoning 是推理模型返回的思考内容（reasoning_content / reasoning），
	// 用于在界面上折叠展示思考过程，不进入对话历史。
	Reasoning string
	// FinishReason 是服务商返回的结束原因（stop / length / tool_calls / content_filter…）。
	FinishReason string
	// Usage 是服务商返回的 token 用量（部分流式接口不返回则为 nil）。
	Usage *types.TokenUsage
}

// Options tunes a single request. Nil / zero fields fall back to the values
// stored in the AI settings.
type Options struct {
	Temperature *float64 // nil → 用设置里的温度
	MaxTokens   int      // <=0 → 用设置里的上限
	Model       string   // 空 → 用设置里的当前模型
}

// Temp is a helper for building Options with an explicit temperature, since a
// pointer is needed to distinguish "0" from "not set".
func Temp(v float64) *float64 { return &v }

// ---------- 流式空闲超时 ----------

// streamIdleTimeout 是流式响应允许的最长无数据时间：模型长时间一个字节都不回时
// 自动断开，避免界面永远停在"思考中"。测试里可以临时调小。
var streamIdleTimeout = 120 * time.Second

var errStreamIdle = errors.New("stream idle timeout")

func idleTimeoutError() error {
	return fmt.Errorf("模型超过 %s 没有返回任何新数据，已自动断开，请重试", streamIdleTimeout)
}

// idleWatchdog 在每次成功读到数据后重置计时器；超时后调用 cancel 中断底层请求，
// 并把读取错误标记成 errStreamIdle 以便上层给出准确提示。
type idleWatchdog struct {
	r        io.Reader
	cancel   context.CancelFunc
	timeout  time.Duration
	timedOut atomic.Bool
	mu       sync.Mutex
	timer    *time.Timer
}

func newIdleWatchdog(r io.Reader, cancel context.CancelFunc, timeout time.Duration) *idleWatchdog {
	w := &idleWatchdog{r: r, cancel: cancel, timeout: timeout}
	w.timer = time.AfterFunc(timeout, func() {
		w.timedOut.Store(true)
		cancel()
	})
	return w
}

func (w *idleWatchdog) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.mu.Lock()
		if w.timer != nil {
			w.timer.Reset(w.timeout)
		}
		w.mu.Unlock()
	}
	if err != nil && w.timedOut.Load() {
		return n, errStreamIdle
	}
	return n, err
}

func (w *idleWatchdog) Stop() {
	w.mu.Lock()
	if w.timer != nil {
		w.timer.Stop()
	}
	w.mu.Unlock()
}

// ---------- 响应兼容解析 ----------

// respError 兼容各 OpenAI 兼容服务商不同的错误结构：error 可能是对象，
// 也可能直接是字符串。
type respError struct {
	Message string
	Type    string
	Code    string
}

func (e *respError) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		e.Message = s
		return nil
	}
	var obj struct {
		Message string `json:"message"`
		Msg     string `json:"msg"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		e.Message = string(b)
		return nil
	}
	e.Message = obj.Message
	if e.Message == "" {
		e.Message = obj.Msg
	}
	e.Type = obj.Type
	if obj.Code != nil {
		e.Code = fmt.Sprint(obj.Code)
	}
	return nil
}

func (e *respError) String() string {
	if e == nil {
		return ""
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		return ""
	}
	if e.Code != "" {
		msg += " (code " + e.Code + ")"
	}
	return msg
}

// chatText 兼容 content 的多种形态：字符串、null、或 [{type:"text",text:"..."}]
// 分片数组。遇到无法识别的形态时按空字符串处理，而不是让整块响应解析失败。
type chatText string

func (t *chatText) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*t = ""
		return nil
	}
	switch b[0] {
	case '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*t = chatText(s)
	case '[':
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(b, &parts); err != nil {
			return err
		}
		var sb strings.Builder
		for _, p := range parts {
			if p.Text != "" {
				sb.WriteString(p.Text)
			}
		}
		*t = chatText(sb.String())
	default:
		*t = ""
	}
	return nil
}

type streamToolCallDelta struct {
	Index    int              `json:"index"`
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

type streamMessage struct {
	Content          chatText   `json:"content"`
	ReasoningContent chatText   `json:"reasoning_content"`
	Reasoning        chatText   `json:"reasoning"`
	ToolCalls        []ToolCall `json:"tool_calls"`
}

// streamUsage 是服务商在响应/流末尾返回的 token 用量。
type streamUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func (u *streamUsage) toTokenUsage() *types.TokenUsage {
	if u == nil {
		return nil
	}
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && u.TotalTokens == 0 {
		return nil
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	return &types.TokenUsage{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      total,
	}
}

// streamChunk 是一条 SSE data 负载（也兼容非流式响应里的 choices/message）。
type streamChunk struct {
	Error   *respError   `json:"error"`
	Message string       `json:"message"`
	Code    any          `json:"code"`
	Usage   *streamUsage `json:"usage"`
	Choices []struct {
		Delta struct {
			Content          chatText              `json:"content"`
			ReasoningContent chatText              `json:"reasoning_content"`
			Reasoning        chatText              `json:"reasoning"`
			ToolCalls        []streamToolCallDelta `json:"tool_calls"`
		} `json:"delta"`
		Message      streamMessage `json:"message"`
		FinishReason string        `json:"finish_reason"`
	} `json:"choices"`
}

// errText 提取响应块里的错误信息：兼容 {"error":{...}}、{"error":"..."}，以及
// 部分网关把错误放在顶层 message/code 且没有 choices 的情况。
func (c *streamChunk) errText() string {
	if c.Error != nil {
		if s := c.Error.String(); s != "" {
			return s
		}
	}
	if len(c.Choices) == 0 && strings.TrimSpace(c.Message) != "" {
		s := strings.TrimSpace(c.Message)
		if c.Code != nil {
			if cs := fmt.Sprint(c.Code); cs != "" && cs != "<nil>" {
				s += " (code " + cs + ")"
			}
		}
		return s
	}
	return ""
}

// decodeChatCompletionBody 解析一个非流式的 chat.completions 响应体。
// 兼容 HTTP 200 却在 body 里返回 error 的网关，以及 content 为分片数组的响应。
func decodeChatCompletionBody(r io.Reader) (content, reasoning, finishReason string, calls []ToolCall, usage *types.TokenUsage, err error) {
	data, rerr := io.ReadAll(io.LimitReader(r, 32<<20))
	if rerr != nil {
		return "", "", "", nil, nil, fmt.Errorf("读取响应失败: %w", rerr)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return "", "", "", nil, nil, errors.New("模型服务返回了空响应（HTTP 200 但没有内容）")
	}
	var out streamChunk
	if jerr := json.Unmarshal(data, &out); jerr != nil {
		return "", "", "", nil, nil, fmt.Errorf("解析响应失败: %w", jerr)
	}
	if msg := out.errText(); msg != "" {
		return "", "", "", nil, nil, fmt.Errorf("模型服务返回错误：%s", msg)
	}
	if len(out.Choices) == 0 {
		return "", "", "", nil, nil, errors.New("模型响应中没有 choices")
	}
	ch := out.Choices[0]
	content = string(ch.Message.Content)
	reasoning = string(ch.Message.ReasoningContent)
	if reasoning == "" {
		reasoning = string(ch.Message.Reasoning)
	}
	finishReason = ch.FinishReason
	calls = ch.Message.ToolCalls
	usage = out.Usage.toTokenUsage()
	return content, reasoning, finishReason, calls, usage, nil
}

// ---------- 配置 ----------

// GetConfig returns the current AI settings. The API key itself is never
// exposed; HasKey reports whether one is stored.
func (s *AIService) GetConfig() (types.AIConfig, error) {
	cfg := types.AIConfig{
		BaseURL:      settings.GetString(keyBaseURL, "https://api.openai.com/v1"),
		Model:        settings.GetString(keyModel, "gpt-4o-mini"),
		Temperature:  settings.GetFloat(keyTemperature, 0.7),
		MaxTokens:    settings.GetInt(keyMaxTokens, 2048),
		SystemPrompt: settings.GetString(keySystemPrompt, "你是一个乐于助人的助手。"),
	}
	cfg.HasKey = settings.GetString(keyAPIKey, "") != ""
	return cfg, nil
}

// SaveConfig persists AI settings. When apiKey is empty the previously stored
// key is kept; when non-empty it replaces the stored key (encrypted).
func (s *AIService) SaveConfig(cfg types.AIConfig, apiKey string) error {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return errors.New("API 地址不能为空")
	}
	modelName := strings.TrimSpace(cfg.Model)
	if modelName == "" {
		return errors.New("模型名称不能为空")
	}
	if err := settings.Set(keyBaseURL, baseURL); err != nil {
		return err
	}
	if err := settings.Set(keyModel, modelName); err != nil {
		return err
	}
	if err := settings.Set(keyTemperature, strconv.FormatFloat(cfg.Temperature, 'f', -1, 64)); err != nil {
		return err
	}
	if err := settings.Set(keyMaxTokens, strconv.Itoa(cfg.MaxTokens)); err != nil {
		return err
	}
	if err := settings.Set(keySystemPrompt, cfg.SystemPrompt); err != nil {
		return err
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		enc, err := secure.Encrypt(key)
		if err != nil {
			return err
		}
		if err := settings.Set(keyAPIKey, enc); err != nil {
			return err
		}
	}
	// 当前启用的多接口记录同步更新，避免设置页与列表数据分叉
	if id := activeProviderID(); id != 0 {
		updates := map[string]any{
			"base_url":      baseURL,
			"model":         modelName,
			"temperature":   cfg.Temperature,
			"max_tokens":    cfg.MaxTokens,
			"system_prompt": cfg.SystemPrompt,
		}
		if key := strings.TrimSpace(apiKey); key != "" {
			if enc, err := secure.Encrypt(key); err == nil {
				updates["api_key"] = enc
			}
		}
		_ = db.GetDB().Model(&model.AIProvider{}).Where("id = ?", id).Updates(updates).Error
	}
	return nil
}

// ClearKey removes the stored API key (including the active provider's copy).
func (s *AIService) ClearKey() error {
	if id := activeProviderID(); id != 0 {
		_ = db.GetDB().Model(&model.AIProvider{}).Where("id = ?", id).Update("api_key", "").Error
	}
	return settings.Set(keyAPIKey, "")
}

// ClearProviderKey removes one saved endpoint's API key; when that endpoint is
// the active one the live config is cleared too.
func (s *AIService) ClearProviderKey(id uint) error {
	if id == 0 {
		return errors.New("接口 ID 无效")
	}
	if err := db.GetDB().Model(&model.AIProvider{}).Where("id = ?", id).Update("api_key", "").Error; err != nil {
		return err
	}
	if activeProviderID() == id {
		return settings.Set(keyAPIKey, "")
	}
	return nil
}

// ---------- 多接口配置 ----------

func activeProviderID() uint {
	raw := strings.TrimSpace(settings.GetString(keyActiveProvider, ""))
	if raw == "" {
		return 0
	}
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0
	}
	return uint(id)
}

// ensureLegacyProvider 把旧版单配置迁移成第一条接口记录（只做一次）。
func (s *AIService) ensureLegacyProvider() {
	var count int64
	if err := db.GetDB().Model(&model.AIProvider{}).Count(&count).Error; err != nil || count > 0 {
		return
	}
	baseURL := settings.GetString(keyBaseURL, "")
	if baseURL == "" {
		return
	}
	row := model.AIProvider{
		Name:         "默认",
		BaseURL:      baseURL,
		Model:        settings.GetString(keyModel, ""),
		Temperature:  settings.GetFloat(keyTemperature, 0.7),
		MaxTokens:    settings.GetInt(keyMaxTokens, 2048),
		SystemPrompt: settings.GetString(keySystemPrompt, ""),
		APIKey:       settings.GetString(keyAPIKey, ""),
	}
	if err := db.GetDB().Create(&row).Error; err != nil {
		return
	}
	_ = settings.Set(keyActiveProvider, strconv.FormatUint(uint64(row.ID), 10))
}

// ListProviders returns all saved endpoints, marking the active one.
func (s *AIService) ListProviders() ([]types.AIProviderInfo, error) {
	s.ensureLegacyProvider()
	var rows []model.AIProvider
	if err := db.GetDB().Order("id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	active := activeProviderID()
	out := make([]types.AIProviderInfo, 0, len(rows))
	for _, r := range rows {
		out = append(out, types.AIProviderInfo{
			ID:           r.ID,
			Name:         r.Name,
			BaseURL:      r.BaseURL,
			Model:        r.Model,
			Temperature:  r.Temperature,
			MaxTokens:    r.MaxTokens,
			SystemPrompt: r.SystemPrompt,
			HasKey:       r.APIKey != "",
			Active:       r.ID == active,
		})
	}
	return out, nil
}

// SaveProvider creates (ID 0) or updates one endpoint; an empty apiKey keeps
// the stored key. It returns the provider id.
func (s *AIService) SaveProvider(p types.AIProviderInfo, apiKey string) (uint, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if baseURL == "" {
		return 0, errors.New("API 地址不能为空")
	}
	modelName := strings.TrimSpace(p.Model)
	if modelName == "" {
		return 0, errors.New("模型名称不能为空")
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = modelName
	}
	var row model.AIProvider
	if p.ID != 0 {
		if err := db.GetDB().First(&row, p.ID).Error; err != nil {
			return 0, errors.New("接口配置不存在")
		}
	}
	row.Name = name
	row.BaseURL = baseURL
	row.Model = modelName
	row.Temperature = p.Temperature
	row.MaxTokens = p.MaxTokens
	row.SystemPrompt = p.SystemPrompt
	if key := strings.TrimSpace(apiKey); key != "" {
		enc, err := secure.Encrypt(key)
		if err != nil {
			return 0, err
		}
		row.APIKey = enc
	}
	if row.ID == 0 {
		if err := db.GetDB().Create(&row).Error; err != nil {
			return 0, err
		}
	} else if err := db.GetDB().Save(&row).Error; err != nil {
		return 0, err
	}
	return row.ID, nil
}

// ActivateProvider applies a saved endpoint as the current AI config.
func (s *AIService) ActivateProvider(id uint) error {
	var row model.AIProvider
	if err := db.GetDB().First(&row, id).Error; err != nil {
		return errors.New("接口配置不存在")
	}
	if err := settings.Set(keyBaseURL, row.BaseURL); err != nil {
		return err
	}
	if err := settings.Set(keyModel, row.Model); err != nil {
		return err
	}
	if err := settings.Set(keyTemperature, strconv.FormatFloat(row.Temperature, 'f', -1, 64)); err != nil {
		return err
	}
	if err := settings.Set(keyMaxTokens, strconv.Itoa(row.MaxTokens)); err != nil {
		return err
	}
	if err := settings.Set(keySystemPrompt, row.SystemPrompt); err != nil {
		return err
	}
	// 密钥整体替换：切到没有 key 的接口时不能沿用上一个接口的密钥
	if err := settings.Set(keyAPIKey, row.APIKey); err != nil {
		return err
	}
	return settings.Set(keyActiveProvider, strconv.FormatUint(uint64(row.ID), 10))
}

// DeleteProvider removes a saved endpoint. Deleting the active one falls back
// to the first remaining provider (if any).
func (s *AIService) DeleteProvider(id uint) error {
	if err := db.GetDB().Delete(&model.AIProvider{}, id).Error; err != nil {
		return err
	}
	if activeProviderID() != id {
		return nil
	}
	_ = settings.Set(keyActiveProvider, "")
	var next model.AIProvider
	if err := db.GetDB().Order("id asc").First(&next).Error; err != nil {
		return nil
	}
	return s.ActivateProvider(next.ID)
}

// SetActiveModel 终端面板切换模型时同步更新当前接口记录。
func (s *AIService) SetActiveModel(modelName string) error {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return errors.New("模型名称不能为空")
	}
	if err := settings.Set(keyModel, modelName); err != nil {
		return err
	}
	if id := activeProviderID(); id != 0 {
		_ = db.GetDB().Model(&model.AIProvider{}).Where("id = ?", id).
			Update("model", modelName).Error
	}
	return nil
}

// ListModels fetches the model IDs available on the configured provider
// (OpenAI-compatible GET /models). Used to populate the model selector instead
// of a hard-coded list.
func (s *AIService) ListModels() ([]string, error) {
	cfg, err := s.GetConfig()
	if err != nil {
		return nil, err
	}
	apiKey, err := s.apiKey()
	if err != nil {
		return nil, err
	}
	return fetchModels(cfg.BaseURL, apiKey)
}

// ListModelsForProvider 用某条已保存接口自己的地址与密钥取模型列表，
// 便于在尚未切换的情况下先确认它有哪些模型。
func (s *AIService) ListModelsForProvider(id uint) ([]string, error) {
	var row model.AIProvider
	if err := db.GetDB().First(&row, id).Error; err != nil {
		return nil, errors.New("接口配置不存在")
	}
	key := ""
	if row.APIKey != "" {
		k, err := secure.Decrypt(row.APIKey)
		if err != nil {
			return nil, fmt.Errorf("API 密钥解密失败（密钥可能已变化，请重新填写密钥）: %w", err)
		}
		key = k
	}
	return fetchModels(row.BaseURL, key)
}

func fetchModels(baseURL, apiKey string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	setAuth(req, apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("获取模型列表失败（HTTP %d）: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析模型列表失败: %w", err)
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}

// ---------- 对外补全接口 ----------

// ChatStream starts a streaming chat completion. Tokens are delivered to the
// frontend through the "ai:delta" event keyed by requestID. This method
// returns after the request is dispatched, or immediately with an error when
// the configuration is incomplete; stream progress and completion arrive via
// the event.
func (s *AIService) ChatStream(requestID string, messages []types.ChatMessage) error {
	if strings.TrimSpace(requestID) == "" {
		return errors.New("请求 ID 不能为空")
	}
	if len(messages) == 0 {
		return errors.New("消息不能为空")
	}

	cfg, err := s.GetConfig()
	if err != nil {
		return err
	}
	apiKey, err := s.apiKey()
	if err != nil {
		return err
	}

	// Prepend the system prompt when configured.
	msgs := make([]Message, 0, len(messages)+1)
	if cfg.SystemPrompt != "" {
		msgs = append(msgs, SystemMessage(cfg.SystemPrompt))
	}
	for _, m := range messages {
		msgs = append(msgs, Message{Role: m.Role, Content: m.Content})
	}

	go s.stream(requestID, cfg, apiKey, msgs)
	return nil
}

// Complete runs a one-shot (non-streaming) completion with an explicit system
// prompt and returns the full reply text. Used by the terminal assistant,
// editor actions and the document assistant.
func (s *AIService) Complete(systemPrompt, userContent string) (string, error) {
	if strings.TrimSpace(userContent) == "" {
		return "", errors.New("内容不能为空")
	}
	msgs := []Message{}
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, SystemMessage(systemPrompt))
	}
	msgs = append(msgs, UserMessage(userContent))
	return s.complete(msgs, false, nil)
}

// ChatJSON runs a non-streaming completion in JSON output mode and returns
// the assistant's raw content. Package-level (not bound to the frontend),
// used internally by the terminal agent.
func ChatJSON(messages []Message) (string, error) {
	return (&AIService{}).complete(messages, true, nil)
}

// ChatTools runs a non-streaming completion with the given tool definitions
// and returns the assistant's text content and/or tool calls. Package-level
// (not bound to the frontend); used by the terminal agent.
func ChatTools(messages []Message, tools []Tool, opts *Options) (ToolResponse, error) {
	return (&AIService{}).chatTools(messages, tools, opts)
}

// StreamMessages streams a completion for the given messages (as-is, without
// prepending the config system prompt), invoking onChunk per content delta.
// It blocks until the stream ends. Package-level (not a frontend binding);
// used by the terminal agent to stream the final reply.
func StreamMessages(ctx context.Context, messages []Message, opts *Options, onChunk func(string)) error {
	_, err := (&AIService{}).streamTo(ctx, messages, opts, onChunk)
	return err
}

// StreamMessagesWithUsage 与 StreamMessages 相同，但额外返回服务商提供的 token 用量。
func StreamMessagesWithUsage(ctx context.Context, messages []Message, opts *Options, onChunk func(string)) (*types.TokenUsage, error) {
	return (&AIService{}).streamTo(ctx, messages, opts, onChunk)
}

// StreamTools runs a streaming completion with tool definitions. Text deltas
// are handed to onContent as they arrive (so the UI can type out the model's
// narration while it decides), and the fully assembled assistant turn — text
// plus tool calls — is returned once the stream ends. Streaming the decision
// costs nothing extra and removes the long silent pause a non-streaming
// tool call would otherwise cause.
func StreamTools(
	ctx context.Context,
	messages []Message,
	tools []Tool,
	opts *Options,
	onContent func(string),
) (ToolResponse, error) {
	return (&AIService{}).streamTools(ctx, messages, tools, opts, onContent)
}

// CompleteStream starts a one-shot streaming completion with an explicit
// system prompt. Tokens are delivered through the "ai:delta" event keyed by
// requestID — the same mechanism as ChatStream, but without prepending the
// config's global system prompt.
func (s *AIService) CompleteStream(requestID, systemPrompt, userContent string) error {
	if strings.TrimSpace(requestID) == "" {
		return errors.New("请求 ID 不能为空")
	}
	if strings.TrimSpace(userContent) == "" {
		return errors.New("内容不能为空")
	}

	cfg, err := s.GetConfig()
	if err != nil {
		return err
	}
	apiKey, err := s.apiKey()
	if err != nil {
		return err
	}

	msgs := []Message{}
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, SystemMessage(systemPrompt))
	}
	msgs = append(msgs, UserMessage(userContent))

	go s.stream(requestID, cfg, apiKey, msgs)
	return nil
}

// Cancel stops an in-flight streaming request by id.
func (s *AIService) Cancel(requestID string) error {
	s.mu.Lock()
	cancel := s.cancels[requestID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (s *AIService) apiKey() (string, error) {
	enc := settings.GetString(keyAPIKey, "")
	if enc == "" {
		return "", nil
	}
	return secure.Decrypt(enc)
}

// setAuth attaches the bearer token only when a key is present. Local,
// keyless OpenAI-compatible servers (LM Studio / llama.cpp / Ollama, etc.)
// accept requests without an Authorization header, so a missing key must not
// block the request — only remote providers that require a key will reject it.
func setAuth(req *http.Request, apiKey string) {
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

// resolveRequest merges per-request options over the stored configuration.
func resolveRequest(cfg types.AIConfig, opts *Options) (temperature float64, maxTokens int) {
	temperature, maxTokens = cfg.Temperature, cfg.MaxTokens
	if opts != nil {
		if opts.Temperature != nil {
			temperature = *opts.Temperature
		}
		if opts.MaxTokens > 0 {
			maxTokens = opts.MaxTokens
		}
	}
	return temperature, maxTokens
}

// resolveModel 选择本次请求使用的模型：会话级覆盖优先，否则用全局设置。
func resolveModel(cfg types.AIConfig, opts *Options) string {
	if opts != nil {
		if m := strings.TrimSpace(opts.Model); m != "" {
			return m
		}
	}
	return cfg.Model
}

// ---------- 请求实现 ----------

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []Message       `json:"messages"`
	Temperature    float64         `json:"temperature"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	Stream         bool            `json:"stream"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type responseFormat struct {
	Type string `json:"type"`
}

// toolRequest is the request body for a tool-calling completion.
type toolRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	Stream      bool      `json:"stream"`
	Tools       []Tool    `json:"tools,omitempty"`
	ToolChoice  string    `json:"tool_choice,omitempty"`
}

func (s *AIService) chatTools(messages []Message, tools []Tool, opts *Options) (ToolResponse, error) {
	cfg, err := s.GetConfig()
	if err != nil {
		return ToolResponse{}, err
	}
	apiKey, err := s.apiKey()
	if err != nil {
		return ToolResponse{}, err
	}
	temperature, maxTokens := resolveRequest(cfg, opts)

	reqBody := toolRequest{
		Model:       resolveModel(cfg, opts),
		Messages:    messages,
		Temperature: temperature,
		Stream:      false,
		Tools:       tools,
		ToolChoice:  "auto",
	}
	if maxTokens > 0 {
		reqBody.MaxTokens = maxTokens
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return ToolResponse{}, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return ToolResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	setAuth(req, apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ToolResponse{}, errors.New("请求超时")
		}
		return ToolResponse{}, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return ToolResponse{}, fmt.Errorf("API 返回错误（HTTP %d）: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}

	content, reasoning, finishReason, calls, usage, derr := decodeChatCompletionBody(resp.Body)
	if derr != nil {
		return ToolResponse{}, derr
	}
	result := ToolResponse{
		Content:      content,
		Reasoning:    reasoning,
		FinishReason: finishReason,
		RawCalls:     calls,
		Usage:        usage,
	}
	for _, tc := range calls {
		result.ToolCalls = append(result.ToolCalls, parseToolCall(tc))
	}
	return result, nil
}

// streamTools runs the tool-calling request in streaming mode, accumulating
// content and tool-call fragments (providers deliver tool call arguments in
// pieces indexed by position).
func (s *AIService) streamTools(
	ctx context.Context,
	messages []Message,
	tools []Tool,
	opts *Options,
	onContent func(string),
) (ToolResponse, error) {
	cfg, err := s.GetConfig()
	if err != nil {
		return ToolResponse{}, err
	}
	apiKey, err := s.apiKey()
	if err != nil {
		return ToolResponse{}, err
	}
	temperature, maxTokens := resolveRequest(cfg, opts)

	reqBody := toolRequest{
		Model:       resolveModel(cfg, opts),
		Messages:    messages,
		Temperature: temperature,
		Stream:      true,
		Tools:       tools,
		ToolChoice:  "auto",
	}
	if maxTokens > 0 {
		reqBody.MaxTokens = maxTokens
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return ToolResponse{}, err
	}

	// 子 context：用户取消（父 ctx）或长时间收不到任何新数据（空闲超时）都会取消请求
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return ToolResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	setAuth(req, apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ToolResponse{}, errors.New("已停止生成")
		}
		return ToolResponse{}, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return ToolResponse{}, fmt.Errorf("API 返回错误（HTTP %d）: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	wd := newIdleWatchdog(resp.Body, cancel, streamIdleTimeout)
	defer wd.Stop()
	return consumeToolStream(ctx, wd, onContent)
}

// consumeToolStream 解析带工具调用的响应：通常是一条 OpenAI SSE 流，也兼容
// 服务商忽略 stream=true 直接返回整段 JSON（或 200 响应里返回 error 对象）的情况。
func consumeToolStream(ctx context.Context, r io.Reader, onContent func(string)) (ToolResponse, error) {
	var content strings.Builder
	var reasoning strings.Builder
	finishReason := ""
	var usage *types.TokenUsage
	type callAcc struct {
		id   string
		name string
		args strings.Builder
	}
	accs := map[int]*callAcc{}
	order := []int{}

	var raw strings.Builder // 尚未见到 data: 行时暂存的原始内容（非流式 JSON 兜底）
	sawData := false

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
scan:
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ToolResponse{}, errors.New("已停止生成")
		}
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			if !sawData {
				raw.WriteString(line)
				raw.WriteByte('\n')
			}
			continue
		}
		sawData = true
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break scan
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // skip keep-alive / malformed lines
		}
		if msg := chunk.errText(); msg != "" {
			return ToolResponse{}, fmt.Errorf("模型服务返回错误：%s", msg)
		}
		if u := chunk.Usage.toTokenUsage(); u != nil {
			usage = u
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content != "" {
				content.WriteString(string(c.Delta.Content))
				if onContent != nil {
					onContent(string(c.Delta.Content))
				}
			}
			if rc := string(c.Delta.ReasoningContent) + string(c.Delta.Reasoning); rc != "" {
				reasoning.WriteString(rc)
			}
			if c.FinishReason != "" {
				finishReason = c.FinishReason
			}
			for _, tc := range c.Delta.ToolCalls {
				acc := accs[tc.Index]
				if acc == nil {
					acc = &callAcc{}
					accs[tc.Index] = acc
					order = append(order, tc.Index)
				}
				if tc.ID != "" {
					acc.id = tc.ID
				}
				if tc.Function.Name != "" {
					acc.name = tc.Function.Name
				}
				acc.args.WriteString(tc.Function.Arguments)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, errStreamIdle) {
			return ToolResponse{}, idleTimeoutError()
		}
		if ctx.Err() != nil {
			return ToolResponse{}, errors.New("已停止生成")
		}
		return ToolResponse{}, fmt.Errorf("读取响应流失败: %w", err)
	}

	// 整个响应没有任何 data: 行：按非流式 JSON 解析（有些网关忽略 stream=true）
	if !sawData {
		contentStr, reasoningStr, finish, calls, bodyUsage, derr := decodeChatCompletionBody(strings.NewReader(raw.String()))
		if derr != nil {
			return ToolResponse{}, derr
		}
		out := ToolResponse{Content: contentStr, Reasoning: reasoningStr, FinishReason: finish, RawCalls: calls, Usage: bodyUsage}
		if contentStr != "" && onContent != nil {
			onContent(contentStr)
		}
		for _, tc := range calls {
			out.ToolCalls = append(out.ToolCalls, parseToolCall(tc))
		}
		return out, nil
	}

	out := ToolResponse{
		Content:      content.String(),
		Reasoning:    reasoning.String(),
		FinishReason: finishReason,
		Usage:        usage,
	}
	for _, idx := range order {
		acc := accs[idx]
		if acc == nil {
			continue
		}
		call := ToolCall{
			ID:       acc.id,
			Type:     "function",
			Function: ToolCallFunction{Name: acc.name, Arguments: acc.args.String()},
		}
		out.RawCalls = append(out.RawCalls, call)
		out.ToolCalls = append(out.ToolCalls, parseToolCall(call))
	}
	return out, nil
}

// parseToolCall decodes the raw JSON arguments of one wire tool call. A call
// whose arguments are not valid JSON still comes back with its name and id, so
// the agent can report the problem through the normal tool-result channel
// instead of aborting the whole turn.
func parseToolCall(tc ToolCall) ParsedToolCall {
	args := map[string]any{}
	if raw := strings.TrimSpace(tc.Function.Arguments); raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			args = map[string]any{}
		}
	}
	return ParsedToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: args}
}

// complete performs a non-streaming chat completion and returns the assistant
// content. jsonMode requests JSON output (response_format).
func (s *AIService) complete(messages []Message, jsonMode bool, opts *Options) (string, error) {
	cfg, err := s.GetConfig()
	if err != nil {
		return "", err
	}
	apiKey, err := s.apiKey()
	if err != nil {
		return "", err
	}
	temperature, maxTokens := resolveRequest(cfg, opts)

	reqBody := chatRequest{
		Model:       resolveModel(cfg, opts),
		Messages:    messages,
		Temperature: temperature,
		Stream:      false,
	}
	if maxTokens > 0 {
		reqBody.MaxTokens = maxTokens
	}
	if jsonMode {
		reqBody.ResponseFormat = &responseFormat{Type: "json_object"}
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	setAuth(req, apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", errors.New("请求超时")
		}
		return "", fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("API 返回错误（HTTP %d）: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}

	content, _, _, _, _, derr := decodeChatCompletionBody(resp.Body)
	if derr != nil {
		return "", derr
	}
	return content, nil
}

func (s *AIService) stream(requestID string, cfg types.AIConfig, apiKey string, msgs []Message) {
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if s.cancels == nil {
		s.cancels = make(map[string]context.CancelFunc)
	}
	s.cancels[requestID] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.cancels, requestID)
		s.mu.Unlock()
		cancel()
	}()

	if err := s.doStream(ctx, requestID, cfg, apiKey, msgs); err != nil {
		emit(requestID, types.AIChatDelta{RequestID: requestID, Done: true, Error: err.Error()})
		return
	}
	emit(requestID, types.AIChatDelta{RequestID: requestID, Done: true})
}

// streamTo performs a synchronous streaming completion with an onChunk callback.
func (s *AIService) streamTo(ctx context.Context, messages []Message, opts *Options, onChunk func(string)) (*types.TokenUsage, error) {
	cfg, err := s.GetConfig()
	if err != nil {
		return nil, err
	}
	apiKey, err := s.apiKey()
	if err != nil {
		return nil, err
	}
	temperature, maxTokens := resolveRequest(cfg, opts)

	reqBody := chatRequest{
		Model:       resolveModel(cfg, opts),
		Messages:    messages,
		Temperature: temperature,
		Stream:      true,
	}
	if maxTokens > 0 {
		reqBody.MaxTokens = maxTokens
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	setAuth(req, apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("已停止生成")
		}
		return nil, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("API 返回错误（HTTP %d）: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}

	wd := newIdleWatchdog(resp.Body, cancel, streamIdleTimeout)
	defer wd.Stop()
	return parseSSEChunksWithUsage(ctx, wd, onChunk)
}

func (s *AIService) doStream(ctx context.Context, requestID string, cfg types.AIConfig, apiKey string, msgs []Message) error {
	reqBody := chatRequest{
		Model:       cfg.Model,
		Messages:    msgs,
		Temperature: cfg.Temperature,
		Stream:      true,
	}
	if cfg.MaxTokens > 0 {
		reqBody.MaxTokens = cfg.MaxTokens
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	reqCtx, cancelReq := context.WithCancel(ctx)
	defer cancelReq()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	setAuth(req, apiKey)

	// No overall timeout: a stream stays open until it finishes, is cancelled,
	// or returns no data for longer than streamIdleTimeout.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("已停止生成")
		}
		return fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("API 返回错误（HTTP %d）: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}

	wd := newIdleWatchdog(resp.Body, cancelReq, streamIdleTimeout)
	defer wd.Stop()
	_, err = parseSSEChunksWithUsage(ctx, wd, func(content string) {
		emit(requestID, types.AIChatDelta{RequestID: requestID, Delta: content})
	})
	return err
}

// parseSSE consumes an OpenAI-compatible chat.completions SSE stream and emits
// one "ai:delta" event per content chunk.
func parseSSEChunks(ctx context.Context, r io.Reader, onChunk func(string)) error {
	_, err := parseSSEChunksWithUsage(ctx, r, onChunk)
	return err
}

// parseSSEChunksWithUsage consumes an OpenAI-compatible SSE stream, invoking
// onChunk for each content delta and returning token usage when the provider
// reports it. 兼容：SSE 流内返回 error 对象、服务商忽略 stream=true
// 直接返回整段 JSON、content 为分片数组，以及模型只返回思考内容/空响应。
func parseSSEChunksWithUsage(ctx context.Context, r io.Reader, onChunk func(string)) (*types.TokenUsage, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var raw strings.Builder
	sawData := false
	gotContent := false
	reasoningSeen := false
	var usage *types.TokenUsage
	for scanner.Scan() {
		if ctx.Err() != nil {
			return nil, errors.New("已停止生成")
		}
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			if !sawData {
				raw.WriteString(line)
				raw.WriteByte('\n')
			}
			continue
		}
		sawData = true
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // skip keep-alive / malformed lines
		}
		if msg := chunk.errText(); msg != "" {
			return nil, fmt.Errorf("模型服务返回错误：%s", msg)
		}
		if u := chunk.Usage.toTokenUsage(); u != nil {
			usage = u
		}
		for _, c := range chunk.Choices {
			if rc := string(c.Delta.ReasoningContent) + string(c.Delta.Reasoning); rc != "" {
				reasoningSeen = true
			}
			if c.Delta.Content != "" {
				gotContent = true
				onChunk(string(c.Delta.Content))
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, errStreamIdle) {
			return nil, idleTimeoutError()
		}
		if ctx.Err() != nil {
			return nil, errors.New("已停止生成")
		}
		return nil, fmt.Errorf("读取响应流失败: %w", err)
	}
	if !sawData {
		// 非流式 JSON 响应（整段 body 或 200 里的 error 对象）
		content, reasoning, _, _, bodyUsage, derr := decodeChatCompletionBody(strings.NewReader(raw.String()))
		if derr != nil {
			return nil, derr
		}
		if content != "" {
			onChunk(content)
			return bodyUsage, nil
		}
		if reasoning != "" {
			return nil, errors.New("模型只返回了思考内容，没有给出最终回答（通常是推理模型消耗完了 max_tokens，请调大「最大输出」或换一个模型）")
		}
	}
	if !gotContent {
		if reasoningSeen {
			return nil, errors.New("模型只返回了思考内容，没有给出最终回答（通常是推理模型消耗完了 max_tokens，请调大「最大输出」或换一个模型）")
		}
		return nil, errors.New("模型没有返回任何内容（可能是输出被 max_tokens 截断，或模型服务商返回了空响应）")
	}
	return usage, nil
}

func emit(requestID string, delta types.AIChatDelta) {
	application.Get().Event.Emit("ai:delta", delta)
}
