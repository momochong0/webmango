package webman

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/momochong0/webmango/go/event"
)

// serverConfig 对应 config/server.yaml。
type serverConfig struct {
	Listen            string
	Count             int
	ReusePort         bool
	GracefulTimeout   time.Duration
	Watch             bool
	WatchInterval     time.Duration
	ReadHeaderTimeout time.Duration
	IdleTimeout       time.Duration
	RuntimeDir        string
	ConfigDir         string
	PIDFile           string
	CTLFile           string
}

func absPath(base, p string) string {
	if p == "" {
		return base
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

func loadServerConfig(cfg *Config, basePath string) serverConfig {
	sc := serverConfig{
		Listen:            cfg.String("server.listen", "http://0.0.0.0:8787"),
		Count:             cfg.Int("server.count", 4),
		ReusePort:         cfg.Bool("server.reuse_port", true),
		GracefulTimeout:   cfg.Duration("server.graceful_timeout", 10*time.Second),
		Watch:             cfg.Bool("server.watch", false),
		WatchInterval:     time.Duration(cfg.Int("server.watch_interval_ms", 500)) * time.Millisecond,
		ReadHeaderTimeout: cfg.Duration("server.read_header_timeout", 5*time.Second),
		IdleTimeout:       cfg.Duration("server.idle_timeout", 120*time.Second),
		RuntimeDir:        absPath(basePath, cfg.String("app.runtime_path", "runtime")),
		ConfigDir:         filepath.Join(basePath, "config"),
	}
	if v := os.Getenv("WEBMANGO_LISTEN"); v != "" {
		sc.Listen = v
	}
	if v := os.Getenv("WEBMANGO_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			sc.Count = n
		}
	}
	if v := os.Getenv("WEBMANGO_RUNTIME_DIR"); v != "" {
		sc.RuntimeDir = absPath(basePath, v)
	}
	if v := os.Getenv("WEBMANGO_CONFIG_DIR"); v != "" {
		sc.ConfigDir = absPath(basePath, v)
	}
	if sc.Count < 1 {
		sc.Count = 1
	}
	sc.ReusePort = sc.ReusePort && reusePortSupported
	sc.PIDFile = filepath.Join(sc.RuntimeDir, "webmango.pid")
	sc.CTLFile = filepath.Join(sc.RuntimeDir, "webmango.ctl.json")
	return sc
}

// listenAddr 把 "http://0.0.0.0:8787" 形式的配置转换为 net.Listen 地址。
func listenAddr(listen string) string {
	addr := strings.TrimSpace(listen)
	if i := strings.Index(addr, "://"); i >= 0 {
		addr = addr[i+3:]
	}
	if addr == "" {
		addr = "0.0.0.0:8787"
	}
	return addr
}

// processDef 是 config/process.yaml 中一个自定义进程的描述。
type processDef struct {
	Name       string
	Handler    string
	Count      int
	Listen     string
	Reloadable bool
	Enable     bool
}

func loadProcessDefs(cfg *Config) []processDef {
	section := cfg.Section("process")
	if section == nil {
		return nil
	}
	names := make([]string, 0, len(section))
	for n := range section {
		names = append(names, n)
	}
	sort.Strings(names)
	defs := make([]processDef, 0, len(names))
	for _, n := range names {
		prefix := "process." + n
		d := processDef{
			Name:       n,
			Handler:    cfg.String(prefix+".handler", n),
			Count:      cfg.Int(prefix+".count", 1),
			Listen:     cfg.String(prefix+".listen", ""),
			Reloadable: cfg.Bool(prefix+".reloadable", true),
			Enable:     cfg.Bool(prefix+".enable", true),
		}
		if d.Count < 1 {
			d.Count = 1
		}
		if !d.Enable {
			continue
		}
		defs = append(defs, d)
	}
	return defs
}

// buildApp 在 worker 进程内加载配置并构建应用。
func buildApp(opts Options, cfg *Config, basePath string) (*App, *Runtime, error) {
	debug := cfg.Bool("app.debug", false)
	rtDir := absPath(basePath, cfg.String("app.runtime_path", "runtime"))
	_ = os.MkdirAll(rtDir, 0o755)

	var lc LogConfig
	if cfg.Has("log") {
		_ = cfg.Unmarshal("log", &lc)
	}
	if lc.Level == "" {
		lc.Level = "info"
	}
	if lc.Dir != "" && !filepath.IsAbs(lc.Dir) {
		lc.Dir = filepath.Join(basePath, lc.Dir)
	}
	if lc.Dir == "" {
		lc.Dir = filepath.Join(rtDir, "logs")
	}
	logger := NewLogger(lc, basePath)
	SetLogger(logger)

	container := NewContainer()
	SetDefaultContainer(container)
	container.Instance(typeName[*Config](), cfg)
	container.Instance(typeName[*Logger](), logger)
	container.Instance(typeName[*Container](), container)

	router := NewRouter()
	events := event.New()
	container.Instance(typeName[*Router](), router)
	container.Instance(typeName[*event.Dispatcher](), events)

	app := NewApp(router, cfg, logger)
	app.container = container
	app.debug = debug
	app.rootDir = basePath
	app.rtDir = rtDir
	app.exc = ErrorConfig{JSONPrefixes: []string{"/api"}, Title: "服务异常"}
	if cfg.Has("exception") {
		_ = cfg.Unmarshal("exception", &app.exc)
	}
	app.pool.New = func() any {
		return &Context{header: make(http.Header, 8), body: new(bytes.Buffer)}
	}

	// 视图
	vc := ViewConfig{Dir: "app/view", Ext: ".html", Cache: !debug}
	if cfg.Has("view") {
		_ = cfg.Unmarshal("view", &vc)
		if !cfg.Has("view.cache") {
			vc.Cache = !debug
		}
	}
	app.view = NewView(vc, basePath)

	// 会话
	sc := SessionConfig{Driver: "file", Path: "runtime/session", Cookie: "webmango_session", Lifetime: 86400, HttpOnly: true, SameSite: "lax"}
	if cfg.Has("session") {
		_ = cfg.Unmarshal("session", &sc)
	}
	app.sessions = NewSessionManager(sc, basePath)

	// 内置中间件别名
	registerBuiltinMiddlewares(cfg, logger, basePath)

	// 全局中间件（config/middleware.yaml 的 global 列表）
	for _, name := range cfg.Strings("middleware.global") {
		mw, ok := LookupMiddleware(name)
		if !ok {
			return nil, nil, fmt.Errorf("全局中间件别名 %q 未注册（已注册: %s）", name, strings.Join(MiddlewareNames(), ", "))
		}
		router.Use(mw)
	}

	rt := &Runtime{App: app}

	// 应用 Setup
	if opts.Setup != nil {
		if err := opts.Setup(rt); err != nil {
			return nil, nil, fmt.Errorf("应用初始化失败: %w", err)
		}
	}

	// 插件
	enabled := cfg.Strings("app.plugins")
	hasFilter := cfg.Has("app.plugins")
	for _, p := range RegisteredPlugins() {
		if hasFilter && !containsString(enabled, p.Name) && !containsString(enabled, "*") {
			logger.Debugf("插件 %s 未在启用列表中，跳过", p.Name)
			continue
		}
		if p.Init == nil {
			continue
		}
		if err := p.Init(app); err != nil {
			return nil, nil, fmt.Errorf("插件 %s 初始化失败: %w", p.Name, err)
		}
		logger.Debugf("插件已加载: %s", p.Name)
	}

	// 路由
	if opts.Routes != nil {
		opts.Routes(router)
	}
	router.Compile()

	// 兜底链（经过全局中间件，保证 404/405 也带 CORS 等响应头）
	notFound := Handler(func(c *Context) error { return NotFound("页面不存在") })
	if router.fallback != nil {
		notFound = router.fallback
	}
	app.notFoundChain = Chain(notFound, router.global...)
	app.methodAllower = Chain(func(c *Context) error { return MethodNotAllowed("请求方法不被允许") }, router.global...)
	app.autoOptions = Chain(func(c *Context) error { c.status = http.StatusNoContent; return nil }, router.global...)
	return app, rt, nil
}

// BuildApp 在进程内构建完整应用（读取配置、中间件、视图、Session、插件与路由），
// 但不启动 worker。适用于测试、CLI 命令与嵌入式使用；返回的 App 可直接作为 http.Handler。
func BuildApp(opts Options) (*App, *Runtime, error) {
	base := resolveBase(opts.BasePath)
	opts.BasePath = base
	if opts.Name == "" {
		opts.Name = "webmango-app"
	}
	if opts.Version == "" {
		opts.Version = FrameworkVersion
	}
	cfgDir := filepath.Join(base, "config")
	if v := os.Getenv("WEBMANGO_CONFIG_DIR"); v != "" {
		cfgDir = absPath(base, v)
	}
	cfg, err := LoadConfig(cfgDir)
	if err != nil {
		return nil, nil, err
	}
	SetConfig(cfg)
	return buildApp(opts, cfg, base)
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func registerBuiltinMiddlewares(cfg *Config, logger *Logger, basePath string) {
	var stCfg StaticConfig
	if cfg.Has("static") {
		_ = cfg.Unmarshal("static", &stCfg)
	}
	if stCfg.Enable {
		RegisterMiddleware("static", Static(stCfg, basePath))
	} else {
		RegisterMiddleware("static", func(next Handler) Handler { return next })
	}

	corsCfg := DefaultCORSConfig()
	if cfg.Has("middleware.cors") {
		_ = cfg.Unmarshal("middleware.cors", &corsCfg)
	}
	RegisterMiddleware("cors", CORS(corsCfg))
	RegisterMiddleware("access_log", AccessLog(logger, cfg.Strings("log.skip_prefixes")))
	RegisterMiddleware("body_limit", BodyLimit(int64(cfg.Int("server.body_limit", 8<<20))))
}
