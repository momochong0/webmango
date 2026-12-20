package forms

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

const formsMainYAML = `
forms:
  admin_token: form-secret
  rate_limit_per_minute: 50
  max_field_length: 40
  max_submissions_per_form: 5
  honeypot_field: _hp
  forms:
    contact:
      title: Contact
      fields: [name, email, message]
      required: [name, email, message]
    feedback:
      title: Feedback
      fields: [email, subject, content]
      required: [email, content]
`

func decodeM(t *testing.T, raw []byte) webman.M {
	t.Helper()
	var m webman.M
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("响应非 JSON: %v (%s)", err, raw)
	}
	return m
}

func TestFormsSubmitValidateHoneypotAndAdmin(t *testing.T) {
	app := plugintest.Build(t, formsMainYAML)
	var actions []webman.M
	app.Hooks().AddAction("form.submitted", func(args ...any) {
		if m, ok := args[0].(webman.M); ok {
			actions = append(actions, m)
		}
	})
	var events int
	app.Events().On("form.submitted", func(payload any) { events++ })

	// 表单定义列表
	rec := plugintest.Do(app, http.MethodGet, "/api/forms", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"contact"`) || !strings.Contains(rec.Body.String(), `"name":"feedback"`) {
		t.Fatalf("表单列表异常: %d %s", rec.Code, rec.Body.String())
	}

	// 1. JSON 提交
	rec = plugintest.Do(app, http.MethodPost, "/api/forms/contact", strings.NewReader(`{"name":" 张三 ","email":"z@example.com","message":"hello","unknown":"ignored"}`),
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("JSON 提交失败: %d %s", rec.Code, rec.Body.String())
	}
	m := decodeM(t, rec.Body.Bytes())
	data := m["data"].(map[string]any)
	if data["id"].(float64) != 1 || data["form"] != "contact" {
		t.Fatalf("提交响应异常: %s", rec.Body.String())
	}
	if len(actions) != 1 || events != 1 {
		t.Fatalf("提交后应触发动作与事件: actions=%d events=%d", len(actions), events)
	}
	if !strings.Contains(rec.Body.String(), "提交成功") {
		t.Fatalf("响应消息异常: %s", rec.Body.String())
	}

	// 2. 表单 urlencoded 提交（不同 IP，空白字段不应保存）
	form := url.Values{"name": {"李四"}, "email": {"li@example.com"}, "message": {"hi"}}
	rec = plugintest.Do(app, http.MethodPost, "/api/forms/contact", strings.NewReader(form.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "X-Forwarded-For": "9.9.9.9"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("表单提交失败: %d %s", rec.Code, rec.Body.String())
	}

	// 3. 校验：缺必填、邮箱非法、超长、未知表单
	cases := []struct {
		name, body string
		wantMsg    string
	}{
		{"missing required", `{"name":"x","email":"x@e.com"}`, "message 不能为空"},
		{"invalid email", `{"name":"x","email":"not-an-email","message":"m"}`, "邮箱"},
		{"too long", `{"name":"x","email":"x@e.com","message":"` + strings.Repeat("a", 50) + `"}`, "超过最大长度"},
	}
	for _, tc := range cases {
		rec = plugintest.Do(app, http.MethodPost, "/api/forms/contact", strings.NewReader(tc.body), map[string]string{"Content-Type": "application/json"})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.wantMsg) {
			t.Fatalf("%s: 期望 400 包含 %q，实际 %d %s", tc.name, tc.wantMsg, rec.Code, rec.Body.String())
		}
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/forms/nope", strings.NewReader(`{}`), map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知表单应 404: %d", rec.Code)
	}

	// 4. 蜜罐命中：返回成功但入库/动作均不增加
	before := len(actions)
	rec = plugintest.Do(app, http.MethodPost, "/api/forms/contact", strings.NewReader(`{"name":"bot","email":"b@e.com","message":"spam","_hp":"filled"}`), map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"id":0`) {
		t.Fatalf("蜜罐提交应假装成功: %d %s", rec.Code, rec.Body.String())
	}
	if len(actions) != before {
		t.Fatalf("蜜罐提交不应触发 form.submitted")
	}

	// 5. 后台提交记录：无 token / 错 token 403，正确 token 200
	rec = plugintest.Do(app, http.MethodGet, "/api/forms/contact/submissions", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无 token 应 403: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/forms/contact/submissions", nil, map[string]string{"X-Admin-Token": "bad"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("错误 token 应 403: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/forms/contact/submissions", nil, map[string]string{"X-Admin-Token": "form-secret"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":2`) || !strings.Contains(rec.Body.String(), "z@example.com") {
		t.Fatalf("提交记录查询异常: %d %s", rec.Code, rec.Body.String())
	}
	// 提交记录不应包含未定义字段
	if strings.Contains(rec.Body.String(), "unknown") {
		t.Fatalf("未定义字段不应入库: %s", rec.Body.String())
	}
	// Bearer 方式也可访问
	rec = plugintest.Do(app, http.MethodGet, "/api/forms/feedback/submissions", nil, map[string]string{"Authorization": "Bearer form-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("Bearer token 应可用: %d %s", rec.Code, rec.Body.String())
	}
	// 未知表单的后台查询
	rec = plugintest.Do(app, http.MethodGet, "/api/forms/nope/submissions", nil, map[string]string{"X-Admin-Token": "form-secret"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知表单后台查询应 404: %d", rec.Code)
	}

	// 6. 每个表单最多保留 max_submissions_per_form=5 条
	for i := 0; i < 4; i++ {
		rec = plugintest.Do(app, http.MethodPost, "/api/forms/contact", strings.NewReader(`{"name":"n","email":"n@e.com","message":"m"}`), map[string]string{"Content-Type": "application/json"})
		if rec.Code != http.StatusCreated {
			t.Fatalf("批量提交失败: %d %s", rec.Code, rec.Body.String())
		}
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/forms/contact/submissions", nil, map[string]string{"X-Admin-Token": "form-secret"})
	var payload struct {
		Data struct {
			Total int `json:"total"`
			Items []struct {
				ID int `json:"id"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析提交记录失败: %v", err)
	}
	if payload.Data.Total != 5 || len(payload.Data.Items) != 5 || payload.Data.Items[0].ID != 2 {
		t.Fatalf("提交记录截断异常: %+v", payload.Data)
	}
}

func TestFormsRateLimitAndDisabledAdmin(t *testing.T) {
	app := plugintest.Build(t, `
forms:
  admin_token: ""
  rate_limit_per_minute: 2
  forms:
    contact:
      title: Contact
      fields: [name, email, message]
      required: [name, email, message]
`)
	body := `{"name":"n","email":"n@e.com","message":"m"}`
	for i := 1; i <= 2; i++ {
		rec := plugintest.Do(app, http.MethodPost, "/api/forms/contact", strings.NewReader(body), map[string]string{"Content-Type": "application/json", "X-Forwarded-For": "1.1.1.1"})
		if rec.Code != http.StatusCreated {
			t.Fatalf("第 %d 次提交应成功: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := plugintest.Do(app, http.MethodPost, "/api/forms/contact", strings.NewReader(body), map[string]string{"Content-Type": "application/json", "X-Forwarded-For": "1.1.1.1"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("超过限流应 429: %d %s", rec.Code, rec.Body.String())
	}
	// 另一个 IP 不受影响
	rec = plugintest.Do(app, http.MethodPost, "/api/forms/contact", strings.NewReader(body), map[string]string{"Content-Type": "application/json", "X-Forwarded-For": "2.2.2.2"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("其它 IP 应可提交: %d %s", rec.Code, rec.Body.String())
	}
	// 未配置 admin_token 时后台接口保持禁用
	rec = plugintest.Do(app, http.MethodGet, "/api/forms/contact/submissions", nil, map[string]string{"X-Admin-Token": "anything"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin_token") {
		t.Fatalf("未配置 admin_token 应禁用后台接口: %d %s", rec.Code, rec.Body.String())
	}
}
