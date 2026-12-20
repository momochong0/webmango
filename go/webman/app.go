package webman

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/momochong0/webmango/go/event"
)

// RouteFunc 注册应用路由。
type RouteFunc func(r *Router)

// SetupFunc 在 worker 启动时执行：绑定容器服务、注册中间件别名等。
type SetupFunc func(rt *Runtime) error

// Options 描述一个 webmango 应用（对应 webman 的 start.php + 应用引导代码）。
type Options struct {
	Name     string
	Version  string
	BasePath string // 应用根目录（含 config/ route/ app/ public/ runtime/）
	Setup    SetupFunc
	Routes   RouteFunc
}

// Runtime 在 worker 启动阶段传给 Setup / Routes / 插件。
type Runtime struct {
	*App
	WorkerID    int
	WorkerCount int
	Role        string // "http" 或 "process:<name>"
}

// ErrorConfig 对应 config/exception.json。
type ErrorConfig struct {
	JSONPrefixes []string `json:"json_prefixes"`
	Title        string   `json:"title"`
}

// App 是一个 worker 进程内的 HTTP 应用：持有路由、容器、视图、会话、日志。
type App struct {
	opts        Options
	cfg         *Config
	logger      *Logger
	container   *Container
	router      *Router
	events      *event.Dispatcher
	view        *View
	sessions    *SessionManager
	exc         ErrorConfig
	debug       bool
	rootDir     string
	rtDir       string
	workerID    int
	workerCount int

	notFoundChain Handler
	methodAllower Handler
	autoOptions   Handler
	pool          sync.Pool
	wg            sync.WaitGroup
}

// NewApp 创建一个最小可用的应用实例（主要用于测试或嵌入式使用；完整初始化见 buildApp）。
func NewApp(router *Router, cfg *Config, logger *Logger) *App {
	if router == nil {
		router = NewRouter()
	}
	if logger == nil {
		logger = Log()
	}
	container := NewContainer()
	a := &App{
		cfg:       cfg,
		logger:    logger,
		container: container,
		router:    router,
		events:    event.New(),
		exc:       ErrorConfig{Title: "服务异常"},
	}
	a.pool.New = func() any {
		return &Context{header: make(http.Header, 8), body: new(bytes.Buffer)}
	}
	return a
}

// Config 返回配置对象。
func (a *App) Config() *Config { return a.cfg }

// Logger 返回日志器。
func (a *App) Logger() *Logger { return a.logger }

// Container 返回容器。
func (a *App) Container() *Container { return a.container }

// Router 返回路由器。
func (a *App) Router() *Router { return a.router }

// Events 返回事件分发器。
func (a *App) Events() *event.Dispatcher { return a.events }

// View 返回视图渲染器。
func (a *App) View() *View { return a.view }

// Sessions 返回会话管理器。
func (a *App) Sessions() *SessionManager { return a.sessions }

// Debug 返回是否调试模式。
func (a *App) Debug() bool { return a.debug }

// SetWorkerInfo 由 worker 入口写入当前 worker 序号与总数。
func (a *App) SetWorkerInfo(id, count int) { a.workerID, a.workerCount = id, count }

// WorkerID 返回当前 worker 序号（从 0 开始）。
func (a *App) WorkerID() int { return a.workerID }

// WorkerCount 返回配置的 worker 总数。
func (a *App) WorkerCount() int { return a.workerCount }

// RootDir 返回应用根目录绝对路径。
func (a *App) RootDir() string { return a.rootDir }

// RuntimeDir 返回运行时目录绝对路径。
func (a *App) RuntimeDir() string { return a.rtDir }

// PublicDir 返回 public 目录绝对路径。
func (a *App) PublicDir() string { return a.rootDir + "/public" }

// ServeHTTP 实现 http.Handler。最外层统一恢复 panic，保证单个请求异常不影响常驻进程。
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c := a.pool.Get().(*Context)
	c.reset(w, r, a)
	defer func() {
		if rec := recover(); rec != nil {
			stack := string(debug.Stack())
			a.logger.Error("请求处理 panic", "panic", fmt.Sprint(rec), "method", r.Method, "path", r.URL.Path, "stack", stack)
			if !c.raw {
				c.resetResponse()
				_ = a.renderError(c, &HTTPError{Status: http.StatusInternalServerError, Message: "服务器内部错误", Err: fmt.Errorf("panic: %v", rec)})
			}
		}
		if c.session != nil && a.sessions != nil {
			a.sessions.commit(c, c.session)
		}
		c.finish()
		c.reset(nil, nil, nil)
		a.pool.Put(c)
	}()

	if err := a.dispatch(c); err != nil {
		if c.raw {
			a.logger.Error("流式响应过程中出错", "error", err.Error(), "path", r.URL.Path)
			return
		}
		c.resetResponse()
		if rerr := a.renderError(c, err); rerr != nil {
			a.logger.Error("渲染错误响应失败", "error", rerr.Error())
			c.status = http.StatusInternalServerError
			_ = c.String(http.StatusInternalServerError, "Internal Server Error")
		}
	}
}

func (a *App) dispatch(c *Context) error {
	m := a.router.Match(c.Request.Method, c.Request.URL.Path)
	if m.route != nil {
		c.route = m.route
		c.params = m.params
		return m.route.chain(c)
	}
	if len(m.allowed) > 0 {
		c.header.Set("Allow", strings.Join(m.allowed, ", "))
		if c.Request.Method == http.MethodOptions {
			return a.autoOptions(c)
		}
		return a.methodAllower(c)
	}
	return a.notFoundChain(c)
}

// resetResponse 清空已缓冲的响应（错误处理前调用）。
func (c *Context) resetResponse() {
	c.body.Reset()
	c.status = http.StatusOK
	c.raw = false
	c.header.Del("Content-Type")
	c.header.Del("Content-Length")
	c.header.Del("Content-Encoding")
}

// renderError 把 error 渲染为 JSON 或 HTML 错误响应。
func (a *App) renderError(c *Context, err error) error {
	status := http.StatusInternalServerError
	msg := "服务器内部错误"
	var data any
	var cause error
	if he, ok := AsHTTPError(err); ok {
		status = he.Status
		if he.Message != "" {
			msg = he.Message
		}
		data = he.Data
		cause = he.Err
	} else {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			status = http.StatusRequestEntityTooLarge
			msg = "请求体过大"
		} else {
			cause = err
		}
	}
	if cause != nil {
		a.logger.Errorf("请求错误 %s %s status=%d error=%s", c.Method(), c.Path(), status, cause.Error())
	}
	wantJSON := c.WantsJSON()
	for _, prefix := range a.exc.JSONPrefixes {
		if strings.HasPrefix(c.Path(), prefix) {
			wantJSON = true
			break
		}
	}
	if wantJSON {
		payload := M{"code": status, "message": msg}
		if data != nil {
			payload["data"] = data
		}
		if a.debug && cause != nil {
			payload["error"] = cause.Error()
		}
		return c.JSON(status, payload)
	}
	title := a.exc.Title
	if title == "" {
		title = "服务异常"
	}
	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>")
	b.WriteString(fmt.Sprintf("%d %s", status, html.EscapeString(title)))
	b.WriteString("</title><style>body{font-family:system-ui,-apple-system,'Segoe UI',sans-serif;background:#f5f6f8;color:#1f2329;margin:0;padding:48px 16px}main{max-width:820px;margin:0 auto;background:#fff;border-radius:10px;padding:32px;box-shadow:0 2px 12px rgba(0,0,0,.06)}h1{margin:0 0 8px;font-size:22px}p{margin:8px 0;color:#555}pre{background:#0f172a;color:#e2e8f0;padding:16px;border-radius:8px;overflow:auto;font-size:13px;line-height:1.5}</style></head><body><main>")
	b.WriteString(fmt.Sprintf("<h1>%d</h1><p>%s</p>", status, html.EscapeString(msg)))
	if a.debug && cause != nil {
		b.WriteString("<pre>" + html.EscapeString(cause.Error()) + "</pre>")
	}
	b.WriteString("</main></body></html>")
	return c.HTML(status, b.String())
}

// Wait 等待后台任务结束（优雅退出时由 worker 调用）。
func (a *App) Wait() { a.wg.Wait() }

// WaitTimeout 带超时等待后台任务。
func (a *App) WaitTimeout(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop 辅助：给自定义进程的 ctx 取消信号。
type stopChan chan struct{}

// ---------- 插件注册表 ----------

var (
	pluginMu sync.RWMutex
	plugins  []*Plugin
)

// Plugin 对应 webman 应用插件：可注册路由、中间件、服务与进程。
type Plugin struct {
	Name string
	Init func(a *App) error
}

// RegisterPlugin 注册插件（通常在插件包 init() 中调用，由 main 匿名导入）。
func RegisterPlugin(p *Plugin) {
	if p == nil || p.Name == "" {
		panic("webman: 插件名不能为空")
	}
	pluginMu.Lock()
	plugins = append(plugins, p)
	pluginMu.Unlock()
}

// RegisteredPlugins 返回已注册插件（按注册顺序）。
func RegisteredPlugins() []*Plugin {
	pluginMu.RLock()
	defer pluginMu.RUnlock()
	return append([]*Plugin(nil), plugins...)
}

// AddPluginRoutes 是插件注册路由的便捷方法。
func (a *App) AddPluginRoutes(fn func(r *Router)) { fn(a.router) }
