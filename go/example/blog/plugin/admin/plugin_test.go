package admin

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

func init() {
	webman.RegisterPlugin(&webman.Plugin{
		Name:        "beta",
		Title:       "Beta <b>插件</b>",
		Version:     "0.2.0",
		Description: "用于测试的插件 <script>alert(1)</script>",
		Author:      "tester",
		Tags:        []string{"test", "beta"},
		Priority:    15,
		Defaults: webman.M{
			"greeting": "hi",
			"api_key":  "sk-default-secret",
			"nested":   webman.M{"token": "nested-secret", "public": "ok"},
			"users":    []any{webman.M{"name": "u", "password": "p", "role": "viewer"}},
		},
		Init: func(a *webman.App) error {
			a.Router().GET("/api/beta/ping", func(c *webman.Context) error {
				return c.String(http.StatusOK, "beta-pong")
			})
			return nil
		},
	})
}

const adminYAML = `
admin:
  admin_token: admin-secret
  title: 测试控制台
beta:
  greeting: from-yaml
`

func TestAdminAPIOverviewPluginsAndSettings(t *testing.T) {
	app := plugintest.Build(t, adminYAML)

	// 1. 鉴权
	if rec := plugintest.Do(app, http.MethodGet, "/api/admin/plugins", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("无 token 应 403: %d", rec.Code)
	}
	if rec := plugintest.Do(app, http.MethodGet, "/api/admin/overview", nil, map[string]string{"X-Admin-Token": "wrong"}); rec.Code != http.StatusForbidden {
		t.Fatalf("错误 token 应 403: %d", rec.Code)
	}

	// 2. 总览（X-Admin-Token 头）
	rec := plugintest.Do(app, http.MethodGet, "/api/admin/overview", nil, map[string]string{"X-Admin-Token": "admin-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("overview 失败: %d %s", rec.Code, rec.Body.String())
	}
	var ov struct {
		Data struct {
			App              string         `json:"app"`
			FrameworkVersion string         `json:"framework_version"`
			Plugins          map[string]any `json:"plugins"`
			Services         map[string]any `json:"services"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("overview 非 JSON: %v", err)
	}
	if ov.Data.App != "plugin-test" || ov.Data.FrameworkVersion == "" || ov.Data.Plugins["total"].(float64) != 2 || ov.Data.Plugins["enabled"].(float64) != 2 {
		t.Fatalf("overview 数据异常: %+v", ov.Data)
	}

	// 3. 插件列表：设置脱敏、字段完整（Authorization: Bearer 等价）
	rec = plugintest.Do(app, http.MethodGet, "/api/admin/plugins", nil, map[string]string{"Authorization": "Bearer admin-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("plugins 列表失败: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{"admin-secret", "sk-default-secret", "nested-secret", "beta-pong"} {
		if strings.Contains(body, secret) {
			t.Fatalf("列表泄漏敏感信息 %q: %s", secret, body)
		}
	}
	var list struct {
		Data struct {
			Total int        `json:"total"`
			Items []webman.M `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析插件列表失败: %v", err)
	}
	if list.Data.Total != 2 || len(list.Data.Items) != 2 {
		t.Fatalf("插件数量异常: %+v", list.Data)
	}
	var beta webman.M
	for _, it := range list.Data.Items {
		if it["name"] == "beta" {
			beta = it
		}
		if it["name"] == "admin" {
			settings := it["settings"].(map[string]any)
			if settings["admin_token"] != "***" {
				t.Fatalf("admin_token 未脱敏: %v", settings)
			}
		}
	}
	if beta == nil {
		t.Fatalf("缺少 beta 插件: %s", body)
	}
	if beta["enabled"] != true || beta["loaded"] != true || beta["version"] != "0.2.0" || beta["priority"].(float64) != 15 {
		t.Fatalf("beta 基础字段异常: %v", beta)
	}
	if btags := beta["tags"].([]any); len(btags) != 2 || btags[0] != "test" {
		t.Fatalf("tags 异常: %v", beta["tags"])
	}
	settings := beta["settings"].(map[string]any)
	if settings["greeting"] != "from-yaml" || settings["api_key"] != "***" {
		t.Fatalf("设置合并/脱敏异常: %v", settings)
	}
	nested := settings["nested"].(map[string]any)
	if nested["token"] != "***" || nested["public"] != "ok" {
		t.Fatalf("嵌套设置脱敏异常: %v", nested)
	}
	users := settings["users"].([]any)
	if users[0].(map[string]any)["password"] != "***" || users[0].(map[string]any)["name"] != "u" {
		t.Fatalf("数组嵌套脱敏异常: %v", users)
	}

	// 4. 禁用/启用写入状态文件
	if rec = plugintest.Do(app, http.MethodPost, "/api/admin/plugins/beta/disable", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("禁用无 token 应 403: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/admin/plugins/beta/disable", nil, map[string]string{"X-Admin-Token": "admin-secret"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) || !strings.Contains(rec.Body.String(), `"restart_required":true`) {
		t.Fatalf("禁用失败: %d %s", rec.Code, rec.Body.String())
	}
	st, err := webman.LoadPluginState(app.RuntimeDir())
	if err != nil {
		t.Fatalf("LoadPluginState: %v", err)
	}
	if st.Plugins["beta"] == nil || st.Plugins["beta"].Enabled {
		t.Fatalf("禁用状态未写入: %+v", st.Plugins["beta"])
	}
	if rec = plugintest.Do(app, http.MethodPost, "/api/admin/plugins/beta/enable", nil, map[string]string{"X-Admin-Token": "admin-secret"}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("启用失败: %d %s", rec.Code, rec.Body.String())
	}
	if rec = plugintest.Do(app, http.MethodPost, "/api/admin/plugins/ghost/disable", nil, map[string]string{"X-Admin-Token": "admin-secret"}); rec.Code != http.StatusNotFound {
		t.Fatalf("未知插件应 404: %d", rec.Code)
	}

	// 5. 修改设置（null 删除覆盖键；对无记录插件保留当前启用状态）
	headers := map[string]string{"Content-Type": "application/json", "X-Admin-Token": "admin-secret"}
	rec = plugintest.Do(app, http.MethodPut, "/api/admin/plugins/beta/settings", strings.NewReader(`{"greeting":"updated","api_key":null,"new_key":123}`), headers)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"saved_keys":["api_key","greeting","new_key"]`) {
		t.Fatalf("保存设置失败: %d %s", rec.Code, rec.Body.String())
	}
	st, _ = webman.LoadPluginState(app.RuntimeDir())
	recBeta := st.Plugins["beta"]
	if recBeta.Settings["greeting"] != "updated" || recBeta.Settings["new_key"].(float64) != 123 {
		t.Fatalf("设置未写入: %+v", recBeta.Settings)
	}
	if _, exists := recBeta.Settings["api_key"]; exists {
		t.Fatalf("null 应删除覆盖项: %+v", recBeta.Settings)
	}
	// admin 插件尚无状态记录：只改设置不应将其禁用
	rec = plugintest.Do(app, http.MethodPut, "/api/admin/plugins/admin/settings", strings.NewReader(`{"title":"新标题"}`), headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin 设置保存失败: %d %s", rec.Code, rec.Body.String())
	}
	st, _ = webman.LoadPluginState(app.RuntimeDir())
	if st.Plugins["admin"] == nil || !st.Plugins["admin"].Enabled || st.Plugins["admin"].Settings["title"] != "新标题" {
		t.Fatalf("修改设置不应改变启用状态: %+v", st.Plugins["admin"])
	}
	// 非法 body / 未知插件 / 无 token
	if rec = plugintest.Do(app, http.MethodPut, "/api/admin/plugins/beta/settings", strings.NewReader(`[1,2]`), headers); rec.Code != http.StatusBadRequest {
		t.Fatalf("非对象 body 应 400: %d", rec.Code)
	}
	if rec = plugintest.Do(app, http.MethodPut, "/api/admin/plugins/ghost/settings", strings.NewReader(`{"a":1}`), headers); rec.Code != http.StatusNotFound {
		t.Fatalf("未知插件设置应 404: %d", rec.Code)
	}
	if rec = plugintest.Do(app, http.MethodPut, "/api/admin/plugins/beta/settings", strings.NewReader(`{"a":1}`), map[string]string{"Content-Type": "application/json"}); rec.Code != http.StatusForbidden {
		t.Fatalf("无 token 设置应 403: %d", rec.Code)
	}
}

func TestAdminHTMLDashboardAndToggle(t *testing.T) {
	app := plugintest.Build(t, adminYAML)

	if rec := plugintest.Do(app, http.MethodGet, "/admin", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("无 token 访问 /admin 应 403: %d", rec.Code)
	}
	if rec := plugintest.Do(app, http.MethodGet, "/admin?token=wrong", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("错误 token 访问 /admin 应 403: %d", rec.Code)
	}
	rec := plugintest.Do(app, http.MethodGet, "/admin?token=admin-secret", nil, nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("/admin 响应异常: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	for _, want := range []string{"测试控制台", "已启用 2 / 共 2 个插件", "Beta &lt;b&gt;插件&lt;/b&gt;", "/admin/plugins/beta/toggle", `name="token" value="admin-secret"`, "禁用"} {
		if !strings.Contains(body, want) {
			t.Fatalf("控制台 HTML 缺少 %q", want)
		}
	}
	for _, raw := range []string{"<b>插件</b>", "<script>alert(1)</script>"} {
		if strings.Contains(body, raw) {
			t.Fatalf("控制台 HTML 未转义 %q", raw)
		}
	}

	form := "token=" + url.QueryEscape("admin-secret")
	headers := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	rec = plugintest.Do(app, http.MethodPost, "/admin/plugins/beta/toggle", strings.NewReader(form), headers)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin?token=admin-secret" {
		t.Fatalf("toggle 响应异常: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	st, _ := webman.LoadPluginState(app.RuntimeDir())
	if st.Plugins["beta"] == nil || st.Plugins["beta"].Enabled {
		t.Fatalf("toggle 未禁用插件: %+v", st.Plugins["beta"])
	}
	// 再次 toggle 恢复启用
	rec = plugintest.Do(app, http.MethodPost, "/admin/plugins/beta/toggle", strings.NewReader(form), headers)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("再次 toggle 失败: %d", rec.Code)
	}
	st, _ = webman.LoadPluginState(app.RuntimeDir())
	if st.Plugins["beta"] == nil || !st.Plugins["beta"].Enabled {
		t.Fatalf("toggle 未重新启用插件: %+v", st.Plugins["beta"])
	}
	// 无 token / 未知插件
	if rec = plugintest.Do(app, http.MethodPost, "/admin/plugins/beta/toggle", strings.NewReader(""), headers); rec.Code != http.StatusForbidden {
		t.Fatalf("toggle 无 token 应 403: %d", rec.Code)
	}
	if rec = plugintest.Do(app, http.MethodPost, "/admin/plugins/ghost/toggle", strings.NewReader(form), headers); rec.Code != http.StatusNotFound {
		t.Fatalf("toggle 未知插件应 404: %d", rec.Code)
	}
	// 仅通过头部令牌也可查看控制台
	rec = plugintest.Do(app, http.MethodGet, "/admin", nil, map[string]string{"X-Admin-Token": "admin-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("头部令牌访问 /admin 失败: %d", rec.Code)
	}
}

func TestAdminDisabledWhenTokenEmpty(t *testing.T) {
	app := plugintest.Build(t, "")
	if rec := plugintest.Do(app, http.MethodGet, "/admin?token=x", nil, nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin_token") {
		t.Fatalf("未配置 token 应禁用 /admin: %d", rec.Code)
	}
	if rec := plugintest.Do(app, http.MethodGet, "/api/admin/plugins", nil, map[string]string{"X-Admin-Token": "x"}); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin_token") {
		t.Fatalf("未配置 token 应禁用 API: %d %s", rec.Code, rec.Body.String())
	}
	if rec := plugintest.Do(app, http.MethodPost, "/admin/plugins/beta/toggle", strings.NewReader("token=x"), map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); rec.Code != http.StatusForbidden {
		t.Fatalf("未配置 token 应禁用 toggle: %d", rec.Code)
	}
}
