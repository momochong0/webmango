// Package ai 是 AI 内容插件：兼容 OpenAI Chat Completions 协议的客户端封装，
// 提供对话补全、摘要生成、状态查询接口，密钥为空时自动禁用。
//
// 合并的代表插件能力：webman AI 助手（多模型/对话）、YznCMS 智能 AI 摘要 / AI 内容创作、
// DoraCMS AI 内容发布、WordPress 7.0 内置 AI Client（统一模型接入）。
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "ai"

func init() { webman.RegisterPlugin(New()) }

// New 创建 AI 内容插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "AI 内容助手",
		Version:     "1.0.0",
		Description: "兼容 OpenAI Chat Completions 的对话与摘要生成接口（可接 OpenAI/DeepSeek/Ollama 等）",
		Author:      "webmango",
		Tags:        []string{"ai", "llm", "summary"},
		Priority:    70,
		Defaults: webman.M{
			"admin_token":           "",
			"base_url":              "https://api.openai.com/v1",
			"api_key":               "",
			"model":                 "gpt-4o-mini",
			"timeout_seconds":       30,
			"max_tokens":            512,
			"temperature":           0.3,
			"system_prompt":         "You are a helpful assistant.",
			"summary_system_prompt": "你是一个内容摘要助手，请准确、简洁地总结要点。",
			"max_input_chars":       20000,
		},
		Init: initPlugin,
	}
}

// Message 是一条对话消息。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Usage 是上游返回的 token 用量。
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// StatusError 表示上游 AI 服务返回非 2xx。
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("ai upstream status=%d message=%s", e.Status, e.Message)
}

// Client 封装 OpenAI 兼容接口（每个 worker 进程一份）。
type Client struct {
	app *webman.App
}

func newClient(a *webman.App) *Client { return &Client{app: a} }

func (c *Client) baseURL() string {
	return strings.TrimRight(c.app.PluginString(Name, "base_url", "https://api.openai.com/v1"), "/")
}

func (c *Client) apiKey() string { return strings.TrimSpace(c.app.PluginString(Name, "api_key", "")) }

func (c *Client) model() string { return c.app.PluginString(Name, "model", "gpt-4o-mini") }

func (c *Client) httpClient() *http.Client {
	sec := c.app.PluginInt(Name, "timeout_seconds", 30)
	if sec <= 0 {
		sec = 30
	}
	return &http.Client{Timeout: time.Duration(sec) * time.Second}
}

// Enabled 表示是否已配置 api_key。
func (c *Client) Enabled() bool { return c.apiKey() != "" }

// Chat 调用 /chat/completions。messages 中若无 system 消息会补上默认 system_prompt；
// model 为空时使用插件配置的模型；temperature < 0 时使用插件默认值。
func (c *Client) Chat(ctx context.Context, messages []Message, modelOverride string, temperature float64, maxTokens int) (reply string, usage Usage, model string, err error) {
	key := c.apiKey()
	if key == "" {
		return "", Usage{}, "", fmt.Errorf("未配置 ai.api_key")
	}
	model = strings.TrimSpace(modelOverride)
	if model == "" {
		model = c.model()
	}
	hasSystem := false
	for _, m := range messages {
		if m.Role == "system" {
			hasSystem = true
			break
		}
	}
	if !hasSystem {
		if sp := strings.TrimSpace(c.app.PluginString(Name, "system_prompt", "")); sp != "" {
			messages = append([]Message{{Role: "system", Content: sp}}, messages...)
		}
	}
	if temperature < 0 {
		temperature = 0.3
	}
	if maxTokens <= 0 {
		maxTokens = c.app.PluginInt(Name, "max_tokens", 512)
	}
	payload := map[string]any{
		"model":       model,
		"messages":    messages,
		"temperature": temperature,
		"max_tokens":  maxTokens,
		"stream":      false,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", Usage{}, "", fmt.Errorf("编码请求失败")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL()+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return "", Usage{}, "", fmt.Errorf("创建请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", Usage{}, "", fmt.Errorf("请求 AI 服务失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", Usage{}, "", fmt.Errorf("读取 AI 响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(body))
			if len(msg) > 200 {
				msg = msg[:200]
			}
		}
		return "", Usage{}, model, &StatusError{Status: resp.StatusCode, Message: msg}
	}
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			Message Message `json:"message"`
		} `json:"choices"`
		Usage Usage `json:"usage"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", Usage{}, model, fmt.Errorf("解析 AI 响应失败: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", out.Usage, model, fmt.Errorf("AI 响应没有 choices")
	}
	if out.Model != "" {
		model = out.Model
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), out.Usage, model, nil
}

// Summarize 用摘要提示词总结 text。
func (c *Client) Summarize(ctx context.Context, text string, maxWords int) (summary string, usage Usage, model string, err error) {
	if maxWords <= 0 {
		maxWords = 100
	}
	if maxWords < 20 {
		maxWords = 20
	}
	if maxWords > 500 {
		maxWords = 500
	}
	sys := c.app.PluginString(Name, "summary_system_prompt", "请总结要点。")
	prompt := fmt.Sprintf("请用不超过 %d 字总结以下内容：\n\n%s", maxWords, text)
	return c.Chat(ctx, []Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: prompt},
	}, "", 0.2, -1)
}

func (c *Client) status() webman.M {
	return webman.M{
		"configured":  c.Enabled(),
		"base_url":    c.baseURL(),
		"model":       c.model(),
		"api_key_set": c.Enabled(),
	}
}

func adminGuard(a *webman.App) webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			token := a.PluginString(Name, "admin_token", "")
			if token == "" {
				return webman.Forbidden("未配置 ai.admin_token，AI 接口已禁用")
			}
			if !webman.AdminTokenValid(c, token) {
				return webman.Forbidden("无效的管理令牌")
			}
			return next(c)
		}
	}
}

func mapAIError(c *webman.Context, err error) error {
	if err == nil {
		return nil
	}
	if se, ok := err.(*StatusError); ok {
		c.App().Logger().Errorf("ai upstream error status=%d message=%s", se.Status, se.Message)
		return webman.NewError(http.StatusBadGateway, "上游 AI 服务错误", webman.M{"upstream_status": se.Status})
	}
	c.App().Logger().Errorf("ai call failed: %v", err)
	return webman.NewError(http.StatusBadGateway, "调用 AI 服务失败")
}

func initPlugin(a *webman.App) error {
	client := newClient(a)
	webman.Set(client)
	a.Container().Instance("plugin."+Name, client)
	guard := adminGuard(a)

	a.Router().POST("/api/ai/chat", func(c *webman.Context) error {
		if !client.Enabled() {
			return webman.NewError(http.StatusServiceUnavailable, "未配置 ai.api_key，AI 接口已禁用")
		}
		var req struct {
			Messages    []Message `json:"messages"`
			System      string    `json:"system"`
			Model       string    `json:"model"`
			Temperature *float64  `json:"temperature"`
			MaxTokens   int       `json:"max_tokens"`
		}
		if err := c.BindJSON(&req); err != nil {
			return err
		}
		if len(req.Messages) == 0 {
			return webman.BadRequest("messages 不能为空")
		}
		totalChars := 0
		for _, m := range req.Messages {
			switch m.Role {
			case "system", "user", "assistant":
			default:
				return webman.BadRequest("不支持的消息角色: " + m.Role)
			}
			if strings.TrimSpace(m.Content) == "" {
				return webman.BadRequest("消息内容不能为空")
			}
			totalChars += len([]rune(m.Content))
		}
		if sys := strings.TrimSpace(req.System); sys != "" {
			req.Messages = append([]Message{{Role: "system", Content: sys}}, req.Messages...)
			totalChars += len([]rune(sys))
		}
		maxChars := a.PluginInt(Name, "max_input_chars", 20000)
		if maxChars > 0 && totalChars > maxChars {
			return webman.BadRequest(fmt.Sprintf("输入内容过长（上限 %d 字符）", maxChars))
		}
		temp := -1.0
		if req.Temperature != nil {
			temp = *req.Temperature
		}
		reply, usage, model, err := client.Chat(c.Request.Context(), req.Messages, req.Model, temp, req.MaxTokens)
		if err != nil {
			return mapAIError(c, err)
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data":    webman.M{"reply": reply, "model": model, "usage": usage},
		})
	}, guard).Name("ai.chat")

	a.Router().POST("/api/ai/summarize", func(c *webman.Context) error {
		if !client.Enabled() {
			return webman.NewError(http.StatusServiceUnavailable, "未配置 ai.api_key，AI 接口已禁用")
		}
		var req struct {
			Text     string `json:"text"`
			MaxWords int    `json:"max_words"`
		}
		if err := c.BindJSON(&req); err != nil {
			return err
		}
		text := strings.TrimSpace(req.Text)
		if text == "" {
			return webman.BadRequest("text 不能为空")
		}
		if len([]rune(text)) > 50000 {
			return webman.BadRequest("text 过长（上限 50000 字符）")
		}
		summary, usage, model, err := client.Summarize(c.Request.Context(), text, req.MaxWords)
		if err != nil {
			return mapAIError(c, err)
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data":    webman.M{"summary": summary, "model": model, "usage": usage},
		})
	}, guard).Name("ai.summarize")

	a.Router().GET("/api/ai/status", func(c *webman.Context) error {
		return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok", "data": client.status()})
	}, guard).Name("ai.status")
	return nil
}
