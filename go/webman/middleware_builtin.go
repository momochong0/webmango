package webman

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ---------- 中间件别名注册表（对应 config/middleware.php 中按类名/别名引用） ----------

var (
	mwRegistryMu sync.RWMutex
	mwRegistry   = map[string]Middleware{}
)

// RegisterMiddleware 以别名注册可复用的中间件。
func RegisterMiddleware(name string, mw Middleware) {
	if name == "" || mw == nil {
		panic("webman: 中间件别名与实现不能为空")
	}
	mwRegistryMu.Lock()
	mwRegistry[name] = mw
	mwRegistryMu.Unlock()
}

// LookupMiddleware 按别名查找中间件。
func LookupMiddleware(name string) (Middleware, bool) {
	mwRegistryMu.RLock()
	defer mwRegistryMu.RUnlock()
	mw, ok := mwRegistry[name]
	return mw, ok
}

// MiddlewareNames 返回已注册的中间件别名。
func MiddlewareNames() []string {
	mwRegistryMu.RLock()
	defer mwRegistryMu.RUnlock()
	out := make([]string, 0, len(mwRegistry))
	for n := range mwRegistry {
		out = append(out, n)
	}
	return out
}

// MustMiddleware 按别名查找中间件，不存在时 panic（启动期快速失败）。
func MustMiddleware(name string) Middleware {
	mw, ok := LookupMiddleware(name)
	if !ok {
		panic("webman: 未注册的中间件别名: " + name)
	}
	return mw
}

// ---------- CORS ----------

// CORSConfig 跨域配置。
type CORSConfig struct {
	AllowOrigins     []string `json:"allow_origins"`
	AllowMethods     []string `json:"allow_methods"`
	AllowHeaders     []string `json:"allow_headers"`
	ExposeHeaders    []string `json:"expose_headers"`
	AllowCredentials bool     `json:"allow_credentials"`
	MaxAge           int      `json:"max_age"`
}

func DefaultCORSConfig() CORSConfig {
	return CORSConfig{
		AllowOrigins: []string{"*"},
		AllowMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders: []string{"Origin", "Content-Type", "Accept", "Authorization", "X-Requested-With"},
		MaxAge:       86400,
	}
}

// CORS 返回跨域中间件：OPTIONS 预检请求直接返回 204，其它响应附加跨域响应头。
func CORS(cfg CORSConfig) Middleware {
	if len(cfg.AllowOrigins) == 0 {
		cfg.AllowOrigins = []string{"*"}
	}
	if len(cfg.AllowMethods) == 0 {
		cfg.AllowMethods = DefaultCORSConfig().AllowMethods
	}
	if len(cfg.AllowHeaders) == 0 {
		cfg.AllowHeaders = DefaultCORSConfig().AllowHeaders
	}
	allowAll := false
	originSet := map[string]bool{}
	for _, o := range cfg.AllowOrigins {
		if o == "*" {
			allowAll = true
		}
		originSet[o] = true
	}
	methods := strings.Join(cfg.AllowMethods, ", ")
	headers := strings.Join(cfg.AllowHeaders, ", ")
	expose := strings.Join(cfg.ExposeHeaders, ", ")
	return func(next Handler) Handler {
		return func(c *Context) error {
			origin := c.Header("Origin")
			allowedOrigin := ""
			if origin != "" {
				if allowAll {
					if cfg.AllowCredentials {
						allowedOrigin = origin
					} else {
						allowedOrigin = "*"
					}
				} else if originSet[origin] {
					allowedOrigin = origin
				}
			}
			// 预检请求：直接返回 204，不进入后续处理器。
			if c.Method() == http.MethodOptions && c.Header("Access-Control-Request-Method") != "" {
				if allowedOrigin != "" {
					c.WithHeader("Access-Control-Allow-Origin", allowedOrigin)
					c.WithHeader("Access-Control-Allow-Methods", methods)
					c.WithHeader("Access-Control-Allow-Headers", headers)
					if cfg.MaxAge > 0 {
						c.WithHeader("Access-Control-Max-Age", itoa(cfg.MaxAge))
					}
					if cfg.AllowCredentials {
						c.WithHeader("Access-Control-Allow-Credentials", "true")
					}
					c.WithHeader("Vary", "Origin, Access-Control-Request-Method, Access-Control-Request-Headers")
				}
				return c.NoContent()
			}
			// 实际请求：在调用 next 之前写入跨域响应头。
			// 这样即使后续处理器走 File/Stream/WebSocket 等“直写连接”的路径（raw 响应），
			// 响应头也会随 c.copyHeaders()/c.flush() 一起交给底层连接，不会丢失。
			if allowedOrigin != "" {
				c.WithHeader("Access-Control-Allow-Origin", allowedOrigin)
				if cfg.AllowCredentials {
					c.WithHeader("Access-Control-Allow-Credentials", "true")
				}
				if expose != "" {
					c.WithHeader("Access-Control-Expose-Headers", expose)
				}
				c.WithHeader("Vary", "Origin")
			}
			return next(c)
		}
	}
}

// ---------- 静态文件 ----------

// StaticConfig 静态文件配置，对应 config/static.yaml。
type StaticConfig struct {
	Enable    bool   `json:"enable"`
	Prefix    string `json:"prefix"`
	Dir       string `json:"dir"`
	MaxAge    int    `json:"max_age"`
	NotExists string `json:"not_exists"` // ignore(默认) | deny
}

// Static 返回静态文件中间件：命中 public 目录下的文件则直接输出，否则交给后续路由。
func Static(cfg StaticConfig, basePath string) Middleware {
	prefix := cfg.Prefix
	if prefix == "" {
		prefix = "/static"
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	prefix = strings.TrimRight(prefix, "/")
	root := cfg.Dir
	if root == "" {
		root = "public"
	}
	if !filepath.IsAbs(root) && basePath != "" {
		root = filepath.Join(basePath, root)
	}
	root = filepath.Clean(root)
	cacheControl := ""
	if cfg.MaxAge > 0 {
		cacheControl = "public, max-age=" + itoa(cfg.MaxAge)
	}
	deny := cfg.NotExists == "deny"
	return func(next Handler) Handler {
		return func(c *Context) error {
			if !cfg.Enable {
				return next(c)
			}
			if c.Method() != http.MethodGet && c.Method() != http.MethodHead {
				return next(c)
			}
			p := c.Path()
			if p != prefix && !strings.HasPrefix(p, prefix+"/") {
				return next(c)
			}
			rel := strings.TrimPrefix(strings.TrimPrefix(p, prefix), "/")
			if rel == "" || strings.HasSuffix(rel, "/") {
				if deny {
					return NotFound()
				}
				return next(c)
			}
			clean := filepath.Clean("/" + rel)
			full := filepath.Join(root, filepath.FromSlash(clean))
			if !strings.HasPrefix(full, root+string(filepath.Separator)) {
				if deny {
					return NotFound()
				}
				return next(c)
			}
			fi, err := os.Stat(full)
			if err != nil || !fi.Mode().IsRegular() {
				if deny {
					return NotFound()
				}
				return next(c)
			}
			if cacheControl != "" {
				c.WithHeader("Cache-Control", cacheControl)
			}
			c.WithHeader("X-Content-Type-Options", "nosniff")
			return c.File(full)
		}
	}
}

// ---------- 访问日志 ----------

// AccessLog 返回访问日志中间件。
func AccessLog(logger *Logger, skipPrefixes []string) Middleware {
	if logger == nil {
		logger = Log()
	}
	return func(next Handler) Handler {
		return func(c *Context) error {
			start := time.Now()
			err := next(c)
			p := c.Path()
			for _, sp := range skipPrefixes {
				if strings.HasPrefix(p, sp) {
					return err
				}
			}
			status := c.ResponseStatus()
			if err != nil {
				if he, ok := AsHTTPError(err); ok {
					status = he.Status
				} else {
					status = http.StatusInternalServerError
				}
			}
			route := "-"
			if c.route != nil {
				route = c.route.Path
			}
			logger.Infof("%s %s %d %s ip=%s route=%s", c.Method(), c.URI(), status, time.Since(start).Round(time.Microsecond), c.ClientIP(), route)
			return err
		}
	}
}

// ---------- 请求体限制 ----------

// BodyLimit 限制请求体大小。
func BodyLimit(maxBytes int64) Middleware {
	return func(next Handler) Handler {
		return func(c *Context) error {
			if c.Request.Body != nil {
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
			}
			return next(c)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// Chain 把最终处理器 h 与中间件列表组合成一条洋葱模型处理链：
// mws[0] 位于最外层（最先进入、最后返回），其内依次是 mws[1]、...、h。
func Chain(h Handler, mws ...Middleware) Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		if mws[i] != nil {
			h = mws[i](h)
		}
	}
	return h
}

// Middlewares 把别名列表解析为中间件列表（未注册的别名会 panic，适合在路由注册阶段快速失败）。
func Middlewares(names ...string) []Middleware {
	out := make([]Middleware, 0, len(names))
	for _, n := range names {
		out = append(out, MustMiddleware(n))
	}
	return out
}

// Recover 是可单独挂载到路由上的 panic 恢复中间件（内核最外层已统一兜底）。
func Recover(logger *Logger) Middleware {
	return func(next Handler) Handler {
		return func(c *Context) (err error) {
			defer func() {
				if r := recover(); r != nil {
					lg := logger
					if lg == nil {
						lg = c.Log()
					}
					lg.Error("请求处理 panic", "panic", r, "path", c.URI(), "stack", stackString(3))
					err = InternalError("服务器内部错误")
				}
			}()
			return next(c)
		}
	}
}

// MiddlewareConfig 对应 config/middleware.yaml 的顶层结构（global 为全局中间件别名列表）。
type MiddlewareConfig struct {
	Global []string          `json:"global"`
	Alias  map[string]string `json:"alias"`
}
