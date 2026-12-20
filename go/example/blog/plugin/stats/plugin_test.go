package stats

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

const statsYAML = `
stats:
  admin_token: stats-secret
  ignore_prefixes:
    - /api/stats
`

func overviewOf(t *testing.T, app *webman.App) map[string]any {
	t.Helper()
	rec := plugintest.Do(app, http.MethodGet, "/api/stats/overview", nil, map[string]string{"X-Admin-Token": "stats-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("overview 请求失败: %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析 overview 失败: %v (%s)", err, rec.Body.String())
	}
	return payload.Data
}

func TestStatsOverviewRequestAndBotCounting(t *testing.T) {
	app := plugintest.Build(t, statsYAML, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/api/hello", func(c *webman.Context) error {
				return c.JSON(http.StatusOK, webman.M{"ok": true})
			})
			r.GET("/api/missing", func(c *webman.Context) error {
				return webman.NotFound("nope")
			})
			r.GET("/static-like", func(c *webman.Context) error {
				return c.String(http.StatusOK, "ok")
			})
		},
	})

	// 管理接口鉴权（且访问统计接口本身不被统计）
	for _, headers := range []map[string]string{nil, {"X-Admin-Token": "wrong"}} {
		rec := plugintest.Do(app, http.MethodGet, "/api/stats/overview", nil, headers)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("未授权 overview 应 403: %d", rec.Code)
		}
	}

	// 3 次正常请求（两个 IP，其中 1 次 Googlebot）+ 1 次 404
	humanUA := map[string]string{"User-Agent": "Mozilla/5.0 (Windows NT 10.0)", "X-Forwarded-For": "1.1.1.1"}
	plugintest.Do(app, http.MethodGet, "/api/hello", nil, humanUA)
	plugintest.Do(app, http.MethodGet, "/api/hello", nil, map[string]string{"User-Agent": "Mozilla/5.0", "X-Forwarded-For": "2.2.2.2"})
	plugintest.Do(app, http.MethodGet, "/api/hello", nil, map[string]string{"User-Agent": "Mozilla/5.0 (compatible; Googlebot/2.1)", "X-Forwarded-For": "1.1.1.1"})
	plugintest.Do(app, http.MethodGet, "/api/missing", nil, map[string]string{"User-Agent": "Mozilla/5.0", "X-Forwarded-For": "3.3.3.3"})
	// 另一个普通路径
	plugintest.Do(app, http.MethodGet, "/static-like", nil, map[string]string{"User-Agent": "Mozilla/5.0", "X-Forwarded-For": "4.4.4.4"})

	ov := overviewOf(t, app)
	if ov["total_requests"].(float64) != 5 {
		t.Fatalf("total_requests = %v", ov["total_requests"])
	}
	classes := ov["by_status_class"].(map[string]any)
	if classes["2xx"].(float64) != 4 || classes["4xx"].(float64) != 1 {
		t.Fatalf("by_status_class = %v", classes)
	}
	if ov["unique_ips"].(float64) != 4 {
		t.Fatalf("unique_ips = %v", ov["unique_ips"])
	}
	bots := ov["bots"].(map[string]any)
	if bots["total"].(float64) != 1 || bots["human_requests"].(float64) != 4 {
		t.Fatalf("bots = %v", bots)
	}
	if bots["by_name"].(map[string]any)["googlebot"].(float64) != 1 {
		t.Fatalf("bots.by_name = %v", bots["by_name"])
	}
	top := ov["top_paths"].([]any)
	if len(top) < 2 || top[0].(map[string]any)["path"] != "/api/hello" || top[0].(map[string]any)["count"].(float64) != 3 {
		t.Fatalf("top_paths = %v", top)
	}

	// PV 上报：普通 UA 计数，爬虫忽略
	rec := plugintest.Do(app, http.MethodPost, "/api/stats/pageview", strings.NewReader(`{"path":"/post/1","referrer":"https://search.example.com"}`),
		map[string]string{"Content-Type": "application/json", "User-Agent": "Mozilla/5.0", "X-Forwarded-For": "5.5.5.5"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("pageview 应 204: %d %s", rec.Code, rec.Body.String())
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/stats/pageview", strings.NewReader(`{"path":"/post/1"}`),
		map[string]string{"Content-Type": "application/json", "User-Agent": "GPTBot/1.0", "X-Forwarded-For": "5.5.5.5"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("爬虫 pageview 应 204: %d", rec.Code)
	}
	// 表单形式上报，无 referrer → direct
	rec = plugintest.Do(app, http.MethodPost, "/api/stats/pageview", strings.NewReader("path=/post/2"), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "User-Agent": "Mozilla/5.0"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("表单 pageview 应 204: %d", rec.Code)
	}

	ov = overviewOf(t, app)
	if ov["pageviews"].(float64) != 2 {
		t.Fatalf("pageviews = %v", ov["pageviews"])
	}
	// /api/stats 前缀被忽略：overview 请求没有增加 total_requests
	if ov["total_requests"].(float64) != 5 {
		t.Fatalf("忽略前缀未生效: total_requests = %v", ov["total_requests"])
	}
	topPV := ov["top_pageviews"].([]any)
	if len(topPV) != 2 {
		t.Fatalf("top_pageviews = %v", topPV)
	}
	refs := ov["top_referrers"].([]any)
	foundSearch, foundDirect := false, false
	for _, r := range refs {
		m := r.(map[string]any)
		if m["referrer"] == "https://search.example.com" {
			foundSearch = true
		}
		if m["referrer"] == "direct" {
			foundDirect = true
		}
	}
	if !foundSearch || !foundDirect {
		t.Fatalf("referrers = %v", refs)
	}
}

func TestDetectBot(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (compatible; Baiduspider/2.0)": "baiduspider",
		"Mozilla/5.0 (compatible; bingbot/2.0)":     "bingbot",
		"Mozilla/5.0 AppleWebKit ClaudeBot/1.0":     "claudebot",
		"PerplexityBot/1.0":                         "perplexitybot",
		"SomeRandomCrawler/1.0":                     "other-bot",
		"Mozilla/5.0 (Windows NT 10.0) Chrome/120":  "",
		"": "",
	}
	for ua, want := range cases {
		if got := DetectBot(ua); got != want {
			t.Fatalf("DetectBot(%q) = %q, want %q", ua, got, want)
		}
	}
}

func TestStatsAdminDisabledWhenTokenEmpty(t *testing.T) {
	app := plugintest.Build(t, "")
	rec := plugintest.Do(app, http.MethodGet, "/api/stats/overview", nil, map[string]string{"X-Admin-Token": "anything"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin_token") {
		t.Fatalf("未配置 token 应禁用 overview: %d %s", rec.Code, rec.Body.String())
	}
}
