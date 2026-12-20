package middleware

import (
	"strings"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// DemoToken 是示例用的静态访问令牌（真实项目应查询数据库或 JWT）。
const DemoToken = "demo-token"

// Auth 是路由级中间件：校验 Authorization: Bearer <token> / X-Demo-Token 请求头或登录 Session。
// 返回 webman.Unauthorized 这类 *HTTPError 时，框架会统一渲染为 JSON（/api 前缀或 Accept: json）或 HTML 错误页。
func Auth() webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			if !authorized(c) {
				return webman.Unauthorized("未登录或令牌无效")
			}
			c.Set("auth.user", currentUser(c))
			return next(c)
		}
	}
}

func authorized(c *webman.Context) bool {
	if t := bearerToken(c); t != "" {
		return t == DemoToken
	}
	if c.Header("X-Demo-Token") == DemoToken {
		return true
	}
	if s := c.Session(); s != nil && s.String("user") != "" {
		return true
	}
	return false
}

func bearerToken(c *webman.Context) string {
	h := c.Header("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func currentUser(c *webman.Context) string {
	if s := c.Session(); s != nil && s.String("user") != "" {
		return s.String("user")
	}
	return "token-user"
}

// Timing 演示洋葱模型：进入时记录时间，返回时写入 X-Elapsed 响应头。
func Timing() webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			start := time.Now()
			err := next(c)
			c.WithHeader("X-Elapsed", time.Since(start).String())
			return err
		}
	}
}
