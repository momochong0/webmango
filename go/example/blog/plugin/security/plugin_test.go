package security

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

func TestSecurityHeadersAndRateLimit(t *testing.T) {
	var limited []string
	app := plugintest.Build(t, `
security:
  rate_limits:
    /api/limited:
      requests: 2
      window_seconds: 60
`, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/api/limited", func(c *webman.Context) error {
				return c.JSON(http.StatusOK, webman.M{"ok": true})
			})
			r.GET("/api/plain", func(c *webman.Context) error {
				return c.String(http.StatusOK, "plain")
			})
		},
	})
	app.Hooks().AddAction("security.rate_limited", func(args ...any) {
		if len(args) >= 2 {
			if p, ok := args[1].(string); ok {
				limited = append(limited, p)
			}
		}
	})

	// 普通路径：注入默认安全响应头
	rec := plugintest.Do(app, http.MethodGet, "/api/plain", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("plain status = %d", rec.Code)
	}
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "SAMEORIGIN",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Fatalf("响应头 %s = %q, want %q (全部头: %v)", k, got, want, rec.Header())
		}
	}

	// 限流：前 2 次通过，第 3 次 429 并带 Retry-After 与安全头
	for i := 1; i <= 2; i++ {
		rec = plugintest.Do(app, http.MethodGet, "/api/limited", nil, map[string]string{"X-Forwarded-For": "1.2.3.4"})
		if rec.Code != http.StatusOK {
			t.Fatalf("第 %d 次请求状态 = %d", i, rec.Code)
		}
		if rec.Header().Get("X-Cache") != "" {
			t.Fatalf("不应出现 X-Cache")
		}
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/limited", nil, map[string]string{"X-Forwarded-For": "1.2.3.4"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("第 3 次请求应为 429，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if retry, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || retry < 1 {
		t.Fatalf("Retry-After 异常: %q", rec.Header().Get("Retry-After"))
	}
	if rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("429 响应也应带安全头: %v", rec.Header())
	}
	var payload webman.M
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload["code"] != float64(429) {
		t.Fatalf("429 响应体异常: %s", rec.Body.String())
	}
	if len(limited) != 1 || limited[0] != "/api/limited" {
		t.Fatalf("security.rate_limited 动作未触发: %v", limited)
	}

	// OPTIONS 预检不消耗配额
	for i := 0; i < 4; i++ {
		rec = plugintest.Do(app, http.MethodOptions, "/api/limited", nil, map[string]string{"X-Forwarded-For": "1.2.3.4"})
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("OPTIONS 不应被限流")
		}
	}
	// 其它 IP 不受影响
	rec = plugintest.Do(app, http.MethodGet, "/api/limited", nil, map[string]string{"X-Forwarded-For": "5.6.7.8"})
	if rec.Code != http.StatusOK {
		t.Fatalf("其它 IP 不应受影响: %d", rec.Code)
	}
}

func TestSecurityCustomHeadersDoNotOverrideAppHeaders(t *testing.T) {
	app := plugintest.Build(t, `
security:
  headers:
    X-Frame-Options: DENY
    Content-Security-Policy: default-src 'self'
    X-Custom: "on"
`, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/api/explicit", func(c *webman.Context) error {
				c.WithHeader("X-Frame-Options", "SAMEORIGIN")
				return c.String(http.StatusOK, "ok")
			})
			r.GET("/api/default", func(c *webman.Context) error {
				return c.String(http.StatusOK, "ok")
			})
		},
	})
	rec := plugintest.Do(app, http.MethodGet, "/api/explicit", nil, nil)
	if rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("业务显式设置的响应头不应被覆盖: %q", rec.Header().Get("X-Frame-Options"))
	}
	if rec.Header().Get("Content-Security-Policy") != "default-src 'self'" {
		t.Fatalf("自定义 CSP 未生效: %q", rec.Header().Get("Content-Security-Policy"))
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/default", nil, nil)
	if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("X-Custom") != "on" {
		t.Fatalf("自定义头未生效: %v", rec.Header())
	}
	// 默认头在自定义覆盖后不应再出现（headers 整体覆盖）
	if strings.Contains(strings.Join(rec.Header().Values("X-Content-Type-Options"), ","), "nosniff") {
		t.Fatalf("配置 headers 应整体覆盖默认 headers")
	}
}
