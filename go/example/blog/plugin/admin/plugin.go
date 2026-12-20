// Package admin 是管理后台插件：提供服务端渲染的插件市场风格控制台（/admin）与插件管理 API，
// 支持查看插件状态与脱敏设置、启用/禁用、修改设置；统计/搜索插件会通过容器接口汇总到总览。
//
// 合并的代表插件能力：webman pluginStore（卡片式插件市场/启停）、Halo 控制台插件管理、
// YznCMS / MCMS MStore 的插件清单与设置，以及 Filament / webman-admin 的后台管理入口。
package admin

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "admin"

func init() { webman.RegisterPlugin(New()) }

// New 创建管理后台插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "管理后台与插件市场",
		Version:     "1.0.0",
		Description: "卡片式插件控制台（/admin）+ 插件列表/启停/设置 API（写入 runtime/plugins.json，reload 后生效）",
		Author:      "webmango",
		Tags:        []string{"admin", "dashboard", "plugin-store"},
		Priority:    90,
		Defaults: webman.M{
			"admin_token": "",
			"title":       "webmango 插件控制台",
		},
		Init: initPlugin,
	}
}

var errNotFound = errors.New("插件未注册")

// stateMu 串行化对 runtime/plugins.json 的读改写（同一进程内）。
var stateMu sync.Mutex

func effectivePriority(p int) int {
	if p == 0 {
		return 10
	}
	return p
}

func redactSettings(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "password") ||
			strings.Contains(lk, "api_key") || strings.Contains(lk, "access_key") || strings.Contains(lk, "private") {
			out[k] = "***"
			continue
		}
		out[k] = redactValue(v)
	}
	return out
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return redactSettings(t)
	case webman.M:
		return redactSettings(map[string]any(t))
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = redactValue(t[i])
		}
		return out
	default:
		return v
	}
}

func pluginView(info *webman.PluginInfo) webman.M {
	tags := info.Tags
	if tags == nil {
		tags = []string{}
	}
	loaded := info.Enabled && info.Reason == ""
	return webman.M{
		"name":        info.Name,
		"title":       info.Title,
		"version":     info.Version,
		"description": info.Description,
		"author":      info.Author,
		"homepage":    info.Homepage,
		"tags":        tags,
		"priority":    effectivePriority(info.Priority),
		"enabled":     info.Enabled,
		"loaded":      loaded,
		"installed":   info.Installed,
		"reason":      info.Reason,
		"settings":    redactSettings(info.Settings),
	}
}

func setPluginEnabled(a *webman.App, name string, enabled bool) error {
	if _, ok := webman.LookupPlugin(name); !ok {
		return errNotFound
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	rtDir := a.RuntimeDir()
	st, err := webman.LoadPluginState(rtDir)
	if err != nil {
		return err
	}
	if st.Plugins == nil {
		st.Plugins = map[string]*webman.PluginRecord{}
	}
	rec := st.Plugins[name]
	if rec == nil {
		rec = &webman.PluginRecord{}
		st.Plugins[name] = rec
	}
	rec.Enabled = enabled
	return webman.SavePluginState(rtDir, st)
}

func setPluginSettings(a *webman.App, name string, values map[string]any) error {
	if _, ok := webman.LookupPlugin(name); !ok {
		return errNotFound
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	rtDir := a.RuntimeDir()
	st, err := webman.LoadPluginState(rtDir)
	if err != nil {
		return err
	}
	if st.Plugins == nil {
		st.Plugins = map[string]*webman.PluginRecord{}
	}
	rec := st.Plugins[name]
	if rec == nil {
		// 新记录沿用当前生效的启用状态，避免仅修改设置时意外禁用插件
		rec = &webman.PluginRecord{Enabled: a.IsPluginEnabled(name)}
		st.Plugins[name] = rec
	}
	if rec.Settings == nil {
		rec.Settings = map[string]any{}
	}
	for k, v := range values {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if v == nil {
			delete(rec.Settings, k)
			continue
		}
		rec.Settings[k] = v
	}
	return webman.SavePluginState(rtDir, st)
}

// currentEnabled 返回插件当前持久化的启用状态（状态文件优先，否则沿用当前 worker 的生效状态）。
func currentEnabled(a *webman.App, name string) bool {
	stateMu.Lock()
	defer stateMu.Unlock()
	if st, err := webman.LoadPluginState(a.RuntimeDir()); err == nil {
		if rec := st.Plugins[name]; rec != nil {
			return rec.Enabled
		}
	}
	return a.IsPluginEnabled(name)
}

func tokenMatches(got, token string) bool {
	if got == "" || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

// guard 校验管理令牌：支持 ?token=、X-Admin-Token 头或 Authorization: Bearer。
func guard(a *webman.App, c *webman.Context) error {
	token := a.PluginString(Name, "admin_token", "")
	if token == "" {
		return webman.Forbidden("未配置 admin.admin_token，管理后台已禁用")
	}
	if tokenMatches(strings.TrimSpace(c.Query("token")), token) || webman.AdminTokenValid(c, token) {
		return nil
	}
	return webman.Forbidden("无效的管理令牌（使用 ?token=、X-Admin-Token 或 Authorization: Bearer）")
}

func overviewHandler(a *webman.App) webman.Handler {
	return func(c *webman.Context) error {
		plugins := a.Plugins()
		enabled, installed := 0, 0
		for _, info := range plugins {
			if info.Enabled {
				enabled++
			}
			if info.Installed {
				installed++
			}
		}
		extra := webman.M{}
		// 可选汇总其它插件通过容器暴露的只读概览（不引入包依赖）
		if v, err := a.Container().Get("plugin.stats"); err == nil {
			if o, ok := v.(interface{ Overview() map[string]any }); ok {
				extra["stats"] = o.Overview()
			}
		}
		if v, err := a.Container().Get("plugin.search"); err == nil {
			if o, ok := v.(interface{ Status() map[string]any }); ok {
				extra["search"] = o.Status()
			}
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data": webman.M{
				"app":               a.Config().String("app.name", ""),
				"framework_version": webman.FrameworkVersion,
				"debug":             a.Debug(),
				"plugins":           webman.M{"total": len(plugins), "enabled": enabled, "installed": installed},
				"services":          extra,
			},
		})
	}
}

func listHandler(a *webman.App) webman.Handler {
	return func(c *webman.Context) error {
		plugins := a.Plugins()
		items := make([]webman.M, 0, len(plugins))
		for _, info := range plugins {
			items = append(items, pluginView(info))
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data":    webman.M{"total": len(items), "items": items},
		})
	}
}

func renderDashboard(a *webman.App, token string) string {
	title := a.PluginString(Name, "title", "webmango 插件控制台")
	plugins := a.Plugins()
	enabled := 0
	for _, info := range plugins {
		if info.Enabled {
			enabled++
		}
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>`)
	b.WriteString(html.EscapeString(title))
	b.WriteString(`</title><style>
:root{color-scheme:light}*{box-sizing:border-box}body{margin:0;background:#f4f6fa;color:#1f2329;font-family:system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:1100px;margin:0 auto;padding:32px 16px}header h1{margin:0 0 6px;font-size:24px}header p{margin:0;color:#5b6472}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(300px,1fr));gap:16px;margin-top:24px}
.card{background:#fff;border-radius:12px;padding:18px;box-shadow:0 2px 10px rgba(15,23,42,.06);border:1px solid #e5e9f0;display:flex;flex-direction:column;gap:8px}
.card.off{opacity:.72}.head{display:flex;justify-content:space-between;align-items:center;gap:8px}.head h2{margin:0;font-size:17px}
.badge{font-size:12px;padding:2px 8px;border-radius:999px;background:#e8f7ee;color:#146c3a;white-space:nowrap}.badge.off{background:#f1f3f6;color:#5b6472}
.meta{margin:0;color:#7a8494;font-size:13px}.desc{margin:0;color:#3d4654;font-size:14px;line-height:1.55;flex:1}
.tags{display:flex;flex-wrap:wrap;gap:6px}.tag{font-size:12px;background:#eef2ff;color:#3b4cc0;border-radius:6px;padding:2px 7px}
form{margin:0}button{cursor:pointer;border:0;border-radius:8px;padding:7px 14px;background:#2563eb;color:#fff;font-size:13px}button.off{background:#6b7280}
.hint{margin-top:22px;color:#7a8494;font-size:13px;line-height:1.6}
</style></head><body><main><header><h1>`)
	b.WriteString(html.EscapeString(title))
	b.WriteString(`</h1><p>应用 `)
	b.WriteString(html.EscapeString(a.Config().String("app.name", "")))
	b.WriteString(fmt.Sprintf(` · 已启用 %d / 共 %d 个插件 · webmango v%s</p></header><section class="grid">`, enabled, len(plugins), html.EscapeString(webman.FrameworkVersion)))
	for _, info := range plugins {
		cls, badge := "", "已启用"
		if !info.Enabled {
			cls, badge = " off", "已禁用"
		}
		titleText := info.Title
		if titleText == "" {
			titleText = info.Name
		}
		b.WriteString(`<article class="card` + cls + `"><div class="head"><h2>` + html.EscapeString(titleText) + `</h2><span class="badge` + cls + `">` + badge + `</span></div><p class="meta">` + html.EscapeString(info.Name))
		if info.Version != "" {
			b.WriteString(` · v` + html.EscapeString(info.Version))
		}
		b.WriteString(fmt.Sprintf(` · 优先级 %d`, effectivePriority(info.Priority)))
		if len(info.Tags) > 0 {
			b.WriteString(`</p><div class="tags">`)
			for _, t := range info.Tags {
				b.WriteString(`<span class="tag">` + html.EscapeString(t) + `</span>`)
			}
			b.WriteString(`</div><p class="desc">`)
		} else {
			b.WriteString(`</p><p class="desc">`)
		}
		b.WriteString(html.EscapeString(info.Description))
		b.WriteString(`</p><form method="post" action="/admin/plugins/` + url.PathEscape(info.Name) + `/toggle"><input type="hidden" name="token" value="` + html.EscapeString(token) + `"><button class="` + strings.TrimSpace(cls) + `" type="submit">`)
		if info.Enabled {
			b.WriteString("禁用")
		} else {
			b.WriteString("启用")
		}
		b.WriteString(`</button></form></article>`)
	}
	b.WriteString(`</section><p class="hint">启停与设置修改会写入 <code>runtime/plugins.json</code>，执行 <code>reload</code> 或 <code>restart</code> 后在新 worker 中生效。生产环境请通过环境变量注入 admin_token，并为后台入口配置 HTTPS 与访问控制（示例令牌仅用于本地演示）。</p></main></body></html>`)
	return b.String()
}

func initPlugin(a *webman.App) error {
	apiGuard := func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			if err := guard(a, c); err != nil {
				return err
			}
			return next(c)
		}
	}

	// ---- JSON API ----
	a.Router().GET("/api/admin/overview", overviewHandler(a), apiGuard).Name("admin.overview")
	a.Router().GET("/api/admin/plugins", listHandler(a), apiGuard).Name("admin.plugins")
	a.Router().POST("/api/admin/plugins/{name}/enable", func(c *webman.Context) error {
		name := c.Param("name")
		if err := setPluginEnabled(a, name, true); err != nil {
			if errors.Is(err, errNotFound) {
				return webman.NotFound("插件未注册: " + name)
			}
			return webman.InternalError("写入插件状态失败")
		}
		return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "已启用（reload 或 restart 后生效）", "data": webman.M{"name": name, "enabled": true, "restart_required": true}})
	}, apiGuard).Name("admin.plugin.enable")
	a.Router().POST("/api/admin/plugins/{name}/disable", func(c *webman.Context) error {
		name := c.Param("name")
		if err := setPluginEnabled(a, name, false); err != nil {
			if errors.Is(err, errNotFound) {
				return webman.NotFound("插件未注册: " + name)
			}
			return webman.InternalError("写入插件状态失败")
		}
		return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "已禁用（reload 或 restart 后生效）", "data": webman.M{"name": name, "enabled": false, "restart_required": true}})
	}, apiGuard).Name("admin.plugin.disable")
	a.Router().PUT("/api/admin/plugins/{name}/settings", func(c *webman.Context) error {
		name := c.Param("name")
		raw, err := c.Body()
		if err != nil {
			return webman.BadRequest("读取请求体失败")
		}
		var values map[string]any
		if err := json.Unmarshal(raw, &values); err != nil || values == nil {
			return webman.BadRequest("请求体必须是 JSON 对象")
		}
		if err := setPluginSettings(a, name, values); err != nil {
			if errors.Is(err, errNotFound) {
				return webman.NotFound("插件未注册: " + name)
			}
			return webman.InternalError("写入插件设置失败")
		}
		keys := make([]string, 0, len(values))
		for k := range values {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "设置已保存（reload 或 restart 后生效）", "data": webman.M{"name": name, "saved_keys": keys, "restart_required": true}})
	}, apiGuard).Name("admin.plugin.settings")

	// ---- 服务端渲染的控制台 ----
	a.Router().GET("/admin", func(c *webman.Context) error {
		if err := guard(a, c); err != nil {
			return err
		}
		token := strings.TrimSpace(c.Query("token"))
		return c.HTML(http.StatusOK, renderDashboard(a, token))
	}).Name("admin.dashboard")

	a.Router().POST("/admin/plugins/{name}/toggle", func(c *webman.Context) error {
		name := c.Param("name")
		if _, ok := webman.LookupPlugin(name); !ok {
			return webman.NotFound("插件未注册: " + name)
		}
		configured := a.PluginString(Name, "admin_token", "")
		if configured == "" {
			return webman.Forbidden("未配置 admin.admin_token，管理后台已禁用")
		}
		token := strings.TrimSpace(c.Post("token"))
		if token == "" {
			token = strings.TrimSpace(c.Query("token"))
		}
		if !tokenMatches(token, configured) && !webman.AdminTokenValid(c, configured) {
			return webman.Forbidden("无效的管理令牌")
		}
		target := !currentEnabled(a, name)
		if err := setPluginEnabled(a, name, target); err != nil {
			return webman.InternalError("写入插件状态失败")
		}
		next := "/admin"
		if token != "" {
			next = "/admin?token=" + url.QueryEscape(token)
		}
		return c.Redirect(http.StatusSeeOther, next)
	}).Name("admin.plugin.toggle")
	return nil
}
