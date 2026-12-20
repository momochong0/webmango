// Package stats 是统计插件：全局中间件汇总请求量、状态码分布、按天/按路径统计、独立 IP 数，
// 识别常见搜索引擎与 AI 爬虫（Googlebot/Baiduspider/Bingbot/GPTBot/ClaudeBot 等），
// 并提供前台 PV 上报接口与受保护的总览接口。
//
// 合并的代表插件能力：Site Kit by Google / MonsterInsights（站点统计）、Halo plugin-umami（自建分析）、
// YznCMS 蜘蛛访问统计 / 百度统计。
package stats

import (
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "stats"

func init() { webman.RegisterPlugin(New()) }

// New 创建统计插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "访问统计",
		Version:     "1.0.0",
		Description: "请求量/状态码/路径/按天统计、爬虫识别、PV 上报与总览接口",
		Author:      "webmango",
		Tags:        []string{"stats", "analytics", "spider"},
		Priority:    3, // 位于 cache(5) 外层：缓存命中的请求也计入统计
		Defaults: webman.M{
			"admin_token":     "",
			"ignore_prefixes": []any{"/api/stats"},
			"max_paths":       500,
			"max_unique_ips":  5000,
		},
		Init: initPlugin,
	}
}

var botPatterns = []struct{ name, match string }{
	{"googlebot", "googlebot"},
	{"bingbot", "bingbot"},
	{"baiduspider", "baiduspider"},
	{"sogou", "sogou"},
	{"yandexbot", "yandexbot"},
	{"bytespider", "bytespider"},
	{"gptbot", "gptbot"},
	{"claudebot", "claudebot"},
	{"perplexitybot", "perplexitybot"},
	{"ccbot", "ccbot"},
	{"applebot", "applebot"},
	{"duckduckbot", "duckduckbot"},
	{"semrushbot", "semrushbot"},
	{"ahrefsbot", "ahrefsbot"},
	{"facebookexternalhit", "facebookexternalhit"},
}

// DetectBot 根据 User-Agent 识别爬虫并返回名称（非爬虫返回空串）。
func DetectBot(ua string) string {
	low := strings.ToLower(ua)
	if low == "" {
		return ""
	}
	for _, p := range botPatterns {
		if strings.Contains(low, p.match) {
			return p.name
		}
	}
	for _, kw := range []string{"bot", "spider", "crawler", "slurp"} {
		if strings.Contains(low, kw) {
			return "other-bot"
		}
	}
	return ""
}

// Manager 保存统计数据（每个 worker 进程独立一份）。
type Manager struct {
	mu              sync.Mutex
	startedAt       time.Time
	total           int64
	statusClass     map[string]int64
	byDay           map[string]int64
	byPath          map[string]int64
	bots            map[string]int64
	botTotal        int64
	humanTotal      int64
	uniqueIPs       map[string]struct{}
	pageviews       int64
	pageviewsByPath map[string]int64
	referrers       map[string]int64
	maxPaths        int
	maxUniqueIPs    int
	ignorePrefixes  []string
	now             func() time.Time
}

func newManager(a *webman.App) *Manager {
	maxPaths := a.PluginInt(Name, "max_paths", 500)
	if maxPaths <= 0 {
		maxPaths = 500
	}
	maxIPs := a.PluginInt(Name, "max_unique_ips", 5000)
	if maxIPs <= 0 {
		maxIPs = 5000
	}
	raw, _ := a.PluginSetting(Name, "ignore_prefixes")
	return &Manager{
		startedAt:       time.Now(),
		statusClass:     make(map[string]int64),
		byDay:           make(map[string]int64),
		byPath:          make(map[string]int64),
		bots:            make(map[string]int64),
		uniqueIPs:       make(map[string]struct{}),
		pageviewsByPath: make(map[string]int64),
		referrers:       make(map[string]int64),
		maxPaths:        maxPaths,
		maxUniqueIPs:    maxIPs,
		ignorePrefixes:  webman.SliceStrings(raw),
		now:             time.Now,
	}
}

func matchPrefix(path, prefix string) bool {
	prefix = strings.TrimRight(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		return path == "/"
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func (m *Manager) ignored(path string) bool {
	for _, p := range m.ignorePrefixes {
		if matchPrefix(path, p) {
			return true
		}
	}
	return false
}

func statusClassOf(status int) string {
	switch {
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	case status >= 200:
		return "2xx"
	case status >= 100:
		return "1xx"
	}
	return "other"
}

func (m *Manager) record(path, ip, ua string, status int) {
	now := m.now()
	bot := DetectBot(ua)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.total++
	m.statusClass[statusClassOf(status)]++
	m.byDay[now.Format("2006-01-02")]++
	if _, exists := m.byPath[path]; exists || len(m.byPath) < m.maxPaths {
		m.byPath[path]++
	}
	if bot != "" {
		m.botTotal++
		m.bots[bot]++
	} else {
		m.humanTotal++
	}
	if ip != "" {
		if _, exists := m.uniqueIPs[ip]; exists || len(m.uniqueIPs) < m.maxUniqueIPs {
			m.uniqueIPs[ip] = struct{}{}
		}
	}
}

// RecordPageview 记录一次前台 PV；爬虫或空路径返回 false（不计数）。
func (m *Manager) RecordPageview(path, referrer, ua string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		path = "/"
	}
	if len(path) > 300 {
		path = path[:300]
	}
	if DetectBot(ua) != "" || m.ignored(path) {
		return false
	}
	referrer = strings.TrimSpace(referrer)
	if len(referrer) > 300 {
		referrer = referrer[:300]
	}
	if referrer == "" {
		referrer = "direct"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pageviews++
	if _, exists := m.pageviewsByPath[path]; exists || len(m.pageviewsByPath) < m.maxPaths {
		m.pageviewsByPath[path]++
	}
	if _, exists := m.referrers[referrer]; exists || len(m.referrers) < 200 {
		m.referrers[referrer]++
	}
	return true
}

func topCounts(src map[string]int64, limit int, label string) []webman.M {
	type kv struct {
		k string
		v int64
	}
	items := make([]kv, 0, len(src))
	for k, v := range src {
		items = append(items, kv{k, v})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].v != items[j].v {
			return items[i].v > items[j].v
		}
		return items[i].k < items[j].k
	})
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]webman.M, 0, len(items))
	for _, it := range items {
		out = append(out, webman.M{label: it.k, "count": it.v})
	}
	return out
}

func copyCounts(src map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// Overview 返回统计总览（可直接 JSON 序列化）。
func (m *Manager) Overview() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	return map[string]any{
		"started_at":      m.startedAt.Format(time.RFC3339),
		"uptime_seconds":  int64(now.Sub(m.startedAt).Seconds()),
		"total_requests":  m.total,
		"by_status_class": copyCounts(m.statusClass),
		"by_day":          copyCounts(m.byDay),
		"today_requests":  m.byDay[now.Format("2006-01-02")],
		"top_paths":       topCounts(m.byPath, 10, "path"),
		"bots":            map[string]any{"total": m.botTotal, "human_requests": m.humanTotal, "by_name": copyCounts(m.bots)},
		"unique_ips":      len(m.uniqueIPs),
		"pageviews":       m.pageviews,
		"top_pageviews":   topCounts(m.pageviewsByPath, 10, "path"),
		"top_referrers":   topCounts(m.referrers, 5, "referrer"),
	}
}

func (m *Manager) middleware() webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			err := next(c)
			path := c.Path()
			if m.ignored(path) {
				return err
			}
			status := c.ResponseStatus()
			if err != nil {
				if he, ok := webman.AsHTTPError(err); ok {
					status = he.Status
				} else {
					status = http.StatusInternalServerError
				}
			}
			m.record(path, c.ClientIP(), c.Header("User-Agent"), status)
			return err
		}
	}
}

func initPlugin(a *webman.App) error {
	m := newManager(a)
	webman.Set(m)
	a.Container().Instance("plugin."+Name, m)

	a.Router().Use(m.middleware())
	a.Router().GET("/api/stats/overview", func(c *webman.Context) error {
		token := a.PluginString(Name, "admin_token", "")
		if token == "" {
			return webman.Forbidden("未配置 stats.admin_token，统计管理接口已禁用")
		}
		if !webman.AdminTokenValid(c, token) {
			return webman.Forbidden("无效的管理令牌")
		}
		return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok", "data": m.Overview()})
	}).Name("stats.overview")
	a.Router().POST("/api/stats/pageview", func(c *webman.Context) error {
		path := c.Input("path")
		referrer := c.Input("referrer")
		if ct := c.Header("Content-Type"); strings.Contains(strings.ToLower(ct), "application/json") {
			var body struct {
				Path     string `json:"path"`
				Referrer string `json:"referrer"`
			}
			if err := c.BindJSON(&body); err == nil {
				path, referrer = body.Path, body.Referrer
			}
		}
		m.RecordPageview(path, referrer, c.Header("User-Agent"))
		return c.NoContent()
	}).Name("stats.pageview")
	return nil
}
