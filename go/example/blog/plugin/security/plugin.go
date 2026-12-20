// Package security 是安全加固插件：为所有响应注入安全响应头，并对登录等敏感接口
// 按 IP 做滑动窗口限流（失败时返回 429 与 Retry-After）。
//
// 借鉴 Wordfence / Limit Login Attempts / Really Simple Security（登录限流与安全头）
// 等热门安全插件的常见能力。
//   - 过滤器/动作：触发限流时 DoAction("security.rate_limited", context, prefix, ip)
//   - 优先级 1：位于最外层，缓存命中的响应同样带有安全响应头
package security

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "security"

func init() { webman.RegisterPlugin(New()) }

// New 创建安全加固插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "安全加固",
		Version:     "1.0.0",
		Description: "注入安全响应头，并对登录等敏感接口按 IP 做滑动窗口限流",
		Author:      "webmango",
		Tags:        []string{"security", "rate-limit", "headers"},
		Priority:    1,
		Defaults: webman.M{
			"headers": webman.M{
				"X-Content-Type-Options":            "nosniff",
				"X-Frame-Options":                   "SAMEORIGIN",
				"Referrer-Policy":                   "strict-origin-when-cross-origin",
				"X-Permitted-Cross-Domain-Policies": "none",
			},
			"rate_limits": webman.M{
				"/api/login": webman.M{"requests": 5, "window_seconds": 60},
			},
		},
		Init: initPlugin,
	}
}

type rule struct {
	prefix   string
	requests int
	window   time.Duration
}

type limiter struct {
	mu    sync.Mutex
	rules []rule
	hits  map[string][]time.Time
}

func parseRules(a *webman.App) []rule {
	raw, _ := a.PluginSetting(Name, "rate_limits")
	m := webman.MapSetting(raw)
	out := make([]rule, 0, len(m))
	for prefix, v := range m {
		rm := webman.MapSetting(v)
		requests := toInt(rm["requests"], 10)
		windowSeconds := toInt(rm["window_seconds"], 60)
		if requests <= 0 || windowSeconds <= 0 {
			continue
		}
		out = append(out, rule{prefix: prefix, requests: requests, window: time.Duration(windowSeconds) * time.Second})
	}
	// 具体前缀（更长）优先匹配
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].prefix) != len(out[j].prefix) {
			return len(out[i].prefix) > len(out[j].prefix)
		}
		return out[i].prefix < out[j].prefix
	})
	return out
}

func toInt(v any, def int) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	}
	return def
}

func newLimiter(rules []rule) *limiter {
	return &limiter{rules: rules, hits: make(map[string][]time.Time)}
}

func matchPathPrefix(path, prefix string) bool {
	prefix = strings.TrimRight(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		return false
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func (l *limiter) match(path string) (rule, bool) {
	for _, r := range l.rules {
		if matchPathPrefix(path, r.prefix) {
			return r, true
		}
	}
	return rule{}, false
}

func (l *limiter) allow(r rule, ip string) (bool, int) {
	now := time.Now()
	cutoff := now.Add(-r.window)
	key := r.prefix + "|" + ip
	l.mu.Lock()
	defer l.mu.Unlock()
	times := l.hits[key]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= r.requests {
		l.hits[key] = kept
		retry := int(kept[0].Add(r.window).Sub(now).Seconds()) + 1
		if retry < 1 {
			retry = 1
		}
		return false, retry
	}
	l.hits[key] = append(kept, now)
	if len(l.hits) > 1024 {
		for k, v := range l.hits {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(l.hits, k)
			}
		}
	}
	return true, 0
}

func initPlugin(a *webman.App) error {
	rawHeaders, _ := a.PluginSetting(Name, "headers")
	headers := webman.MapSetting(rawHeaders)
	limiter := newLimiter(parseRules(a))
	a.Router().Use(middleware(a, headers, limiter))
	return nil
}

func middleware(a *webman.App, rawHeaders map[string]any, limiter *limiter) webman.Middleware {
	keys := make([]string, 0, len(rawHeaders))
	values := make(map[string]string, len(rawHeaders))
	for k, v := range rawHeaders {
		val := strings.TrimSpace(fmt.Sprint(v))
		if val == "" || val == "<nil>" {
			continue
		}
		keys = append(keys, k)
		values[k] = val
	}
	sort.Strings(keys)
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			// 请求进入阶段：注入安全响应头（不覆盖业务已显式设置的同名头）
			rh := c.ResponseHeaders()
			for _, k := range keys {
				if rh.Get(k) == "" {
					rh.Set(k, values[k])
				}
			}
			// 限流：OPTIONS 预检不计数
			if c.Method() != http.MethodOptions {
				if r, ok := limiter.match(c.Path()); ok {
					ip := c.ClientIP()
					if allowed, retry := limiter.allow(r, ip); !allowed {
						c.WithHeader("Retry-After", strconv.Itoa(retry))
						a.Hooks().DoAction("security.rate_limited", c, r.prefix, ip)
						return webman.TooManyRequests("请求过于频繁，请稍后再试")
					}
				}
			}
			return next(c)
		}
	}
}
