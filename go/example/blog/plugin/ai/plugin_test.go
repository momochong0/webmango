package ai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
)

type fakeUpstream struct {
	mu       sync.Mutex
	lastAuth string
	lastPath string
	lastBody map[string]any
	status   int
	reply    string
	server   *httptest.Server
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{status: 200, reply: "MOCK REPLY"}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var parsed map[string]any
		_ = json.Unmarshal(body, &parsed)
		f.mu.Lock()
		f.lastAuth = r.Header.Get("Authorization")
		f.lastPath = r.URL.Path
		f.lastBody = parsed
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if f.status != 200 {
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream exploded"}}`))
			return
		}
		resp := map[string]any{
			"model":   parsed["model"],
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": f.reply}}},
			"usage":   map[string]any{"prompt_tokens": 11, "completion_tokens": 7, "total_tokens": 18},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func aiYAML(baseURL, apiKey string) string {
	return fmt.Sprintf(`
ai:
  admin_token: ai-secret
  base_url: %s
  api_key: %s
  model: test-model
  system_prompt: "Be concise."
`, baseURL, apiKey)
}

func TestAIChatSummarizeAndStatus(t *testing.T) {
	up := newFakeUpstream(t)
	app := plugintest.Build(t, aiYAML(up.server.URL+"/v1", "test-key"))

	// 鉴权
	if rec := plugintest.Do(app, http.MethodPost, "/api/ai/chat", strings.NewReader(`{}`), map[string]string{"Content-Type": "application/json"}); rec.Code != http.StatusForbidden {
		t.Fatalf("无 token 应 403: %d", rec.Code)
	}
	auth := map[string]string{"Content-Type": "application/json", "X-Admin-Token": "ai-secret"}

	// 1. Chat：自动补默认 system 提示词
	rec := plugintest.Do(app, http.MethodPost, "/api/ai/chat", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`), auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat 失败: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"reply":"MOCK REPLY"`) || !strings.Contains(rec.Body.String(), `"total_tokens":18`) || !strings.Contains(rec.Body.String(), `"model":"test-model"`) {
		t.Fatalf("chat 响应异常: %s", rec.Body.String())
	}
	up.mu.Lock()
	if up.lastAuth != "Bearer test-key" || up.lastPath != "/v1/chat/completions" {
		t.Fatalf("上游请求异常: auth=%q path=%q", up.lastAuth, up.lastPath)
	}
	msgs := up.lastBody["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" || msgs[0].(map[string]any)["content"] != "Be concise." {
		t.Fatalf("默认 system 提示词未注入: %v", msgs)
	}
	if up.lastBody["model"] != "test-model" {
		t.Fatalf("模型参数异常: %v", up.lastBody["model"])
	}
	up.mu.Unlock()

	// 2. Chat：自定义 system / model / temperature
	rec = plugintest.Do(app, http.MethodPost, "/api/ai/chat", strings.NewReader(`{"system":"Custom sys","model":"other-model","temperature":0.9,"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"again"}]}`), auth)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"model":"other-model"`) {
		t.Fatalf("自定义 chat 失败: %d %s", rec.Code, rec.Body.String())
	}
	up.mu.Lock()
	msgs = up.lastBody["messages"].([]any)
	if len(msgs) != 4 || msgs[0].(map[string]any)["content"] != "Custom sys" || up.lastBody["temperature"].(float64) != 0.9 {
		t.Fatalf("自定义参数未透传: %v temp=%v", msgs, up.lastBody["temperature"])
	}
	up.mu.Unlock()

	// 3. Summarize
	up.mu.Lock()
	up.reply = "这是摘要"
	up.mu.Unlock()
	rec = plugintest.Do(app, http.MethodPost, "/api/ai/summarize", strings.NewReader(`{"text":"很长的一段正文内容","max_words":50}`), auth)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"summary":"这是摘要"`) {
		t.Fatalf("summarize 失败: %d %s", rec.Code, rec.Body.String())
	}
	up.mu.Lock()
	msgs = up.lastBody["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" || !strings.Contains(msgs[1].(map[string]any)["content"].(string), "不超过 50 字") {
		t.Fatalf("摘要提示词异常: %v", msgs)
	}
	up.mu.Unlock()

	// 4. 参数校验
	for _, body := range []string{`{"messages":[]}`, `{"messages":[{"role":"hacker","content":"x"}]}`, `{"messages":[{"role":"user","content":" "}]}`} {
		rec = plugintest.Do(app, http.MethodPost, "/api/ai/chat", strings.NewReader(body), auth)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("非法 chat 请求 %s 应 400: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/ai/summarize", strings.NewReader(`{"text":"  "}`), auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空 text 应 400: %d", rec.Code)
	}

	// 5. 状态接口不泄漏密钥
	rec = plugintest.Do(app, http.MethodGet, "/api/ai/status", nil, map[string]string{"X-Admin-Token": "ai-secret"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"configured":true`) || !strings.Contains(rec.Body.String(), `"model":"test-model"`) {
		t.Fatalf("status 异常: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "test-key") {
		t.Fatalf("status 不应泄漏 api_key: %s", rec.Body.String())
	}
}

func TestAIUpstreamErrorAndUnconfigured(t *testing.T) {
	up := newFakeUpstream(t)
	app := plugintest.Build(t, aiYAML(up.server.URL+"/v1", "test-key"))
	auth := map[string]string{"Content-Type": "application/json", "X-Admin-Token": "ai-secret"}

	// 上游 500 → 502，并带 upstream_status
	up.mu.Lock()
	up.status = 500
	up.mu.Unlock()
	rec := plugintest.Do(app, http.MethodPost, "/api/ai/chat", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`), auth)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"upstream_status":500`) {
		t.Fatalf("上游错误应映射 502: %d %s", rec.Code, rec.Body.String())
	}

	// 未配置 api_key → 503
	off := plugintest.Build(t, `
ai:
  admin_token: ai-secret
  api_key: ""
  base_url: http://127.0.0.1:1/v1
`)
	rec = plugintest.Do(off, http.MethodPost, "/api/ai/chat", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`), auth)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "api_key") {
		t.Fatalf("未配置密钥应 503: %d %s", rec.Code, rec.Body.String())
	}
	rec = plugintest.Do(off, http.MethodGet, "/api/ai/status", nil, map[string]string{"X-Admin-Token": "ai-secret"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Fatalf("status 应显示未配置: %d %s", rec.Code, rec.Body.String())
	}
}
