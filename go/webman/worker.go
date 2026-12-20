package webman

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type workerEnv struct {
	base        string
	role        string // "http" 或 "process:<name>"
	index       int
	count       int
	generation  int
	acceptLoops int
	masterAddr  string
	token       string
}

func loadWorkerEnv() (workerEnv, error) {
	base := os.Getenv(envBaseDir)
	if base == "" {
		return workerEnv{}, errors.New("缺少环境变量 " + envBaseDir)
	}
	env := workerEnv{
		base:        base,
		role:        os.Getenv(envRole),
		index:       envInt(envWorkerIndex, 0),
		count:       envInt(envWorkerCount, 1),
		generation:  envInt(envWorkerGen, 0),
		acceptLoops: envInt(envAcceptLoops, 1),
		masterAddr:  os.Getenv(envMasterControl),
		token:       os.Getenv(envControlToken),
	}
	if env.role == "" {
		env.role = "http"
	}
	if env.count < 1 {
		env.count = 1
	}
	if env.acceptLoops < 1 {
		env.acceptLoops = 1
	}
	return env, nil
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// runWorker 在 master 拉起的子进程中运行（`__worker` 内部模式）。
func runWorker(opts Options) int {
	env, err := loadWorkerEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, "[worker] 启动失败:", err)
		return 1
	}
	if env.masterAddr == "" && env.role == "http" {
		fmt.Fprintln(os.Stderr, "[worker] 缺少环境变量 "+envMasterControl)
		return 1
	}
	cfgDir := filepath.Join(env.base, "config")
	if v := os.Getenv("WEBMANGO_CONFIG_DIR"); v != "" {
		cfgDir = absPath(env.base, v)
	}
	cfg, err := LoadConfig(cfgDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[worker] 加载配置失败:", err)
		return 1
	}
	sc := loadServerConfig(cfg, env.base)
	sc.Count = env.count

	// 每个 worker 进程持有独立的应用实例（常驻内存）。
	app, rt, err := buildApp(opts, cfg, env.base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[worker] 初始化应用失败:", err)
		return 1
	}
	rt.WorkerID = env.index
	rt.WorkerCount = env.count
	rt.Role = env.role
	app.SetWorkerInfo(env.index, env.count)

	if strings.HasPrefix(env.role, "process:") {
		return runProcessWorker(env, sc, app, rt, strings.TrimPrefix(env.role, "process:"))
	}
	return runHTTPWorker(env, sc, app)
}

// workerControlServer 是 worker 的内部控制端口（仅 127.0.0.1），master 通过它优雅停止 worker 与查询统计。
type workerControlServer struct {
	ln       net.Listener
	srv      *http.Server
	addr     string
	onStop   func()
	closed   chan struct{}
	closeOne sync.Once
}

func startWorkerControl(token string, onStop func(), status func() map[string]any) (*workerControlServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	wc := &workerControlServer{ln: ln, addr: ln.Addr().String(), onStop: onStop, closed: make(chan struct{})}
	mux := http.NewServeMux()
	okToken := func(r *http.Request) bool {
		t := r.Header.Get(headerToken)
		if t == "" {
			t = r.URL.Query().Get("token")
		}
		return token == "" || t == token
	}
	mux.HandleFunc("/__ping", func(w http.ResponseWriter, r *http.Request) {
		if !okToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("pong"))
	})
	mux.HandleFunc("/__status", func(w http.ResponseWriter, r *http.Request) {
		if !okToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, status())
	})
	mux.HandleFunc("/__shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !okToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, M{"ok": true})
		go func() {
			// 稍等响应刷出后再触发退出
			time.Sleep(15 * time.Millisecond)
			wc.onStop()
		}()
	})
	wc.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second, ErrorLog: log.New(discardWriter{}, "", 0)}
	go func() { _ = wc.srv.Serve(ln) }()
	return wc, nil
}

func (wc *workerControlServer) close() {
	wc.closeOne.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = wc.srv.Shutdown(ctx)
		close(wc.closed)
	})
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// registerWithMaster 向 master 控制端口上报就绪（携带本 worker 的控制端口地址）。
func registerWithMaster(env workerEnv, controlAddr string) error {
	if env.masterAddr == "" {
		return nil
	}
	req := readyRequest{
		Token:       env.token,
		PID:         os.Getpid(),
		Role:        env.role,
		Index:       env.index,
		Generation:  env.generation,
		Control:     controlAddr,
		AcceptLoops: env.acceptLoops,
	}
	var lastErr error
	for attempt := 0; attempt < 25; attempt++ {
		code, raw, err := postJSON(env.masterAddr, "/__ready", env.token, req, 3*time.Second)
		if err == nil && code == http.StatusOK {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("master 返回 %d: %s", code, strings.TrimSpace(string(raw)))
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("向 master 上报就绪失败: %w", lastErr)
}

// watchMaster 定期探测 master 是否存活；master 异常消失后 worker 自动退出，避免残留孤儿进程。
func watchMaster(env workerEnv, onLost func()) func() {
	if env.masterAddr == "" {
		return func() {}
	}
	stop := make(chan struct{})
	stopOnce := sync.Once{}
	go func() {
		tk := time.NewTicker(2 * time.Second)
		defer tk.Stop()
		fails := 0
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				if err := pingMaster(env.masterAddr, env.token); err != nil {
					fails++
					if fails >= 10 {
						onLost()
						return
					}
				} else {
					fails = 0
				}
			}
		}
	}()
	return func() { stopOnce.Do(func() { close(stop) }) }
}

func runHTTPWorker(env workerEnv, sc serverConfig, app *App) int {
	logger := app.Logger()
	var requests atomic.Int64
	startedAt := time.Now()

	shutdownCh := make(chan struct{})
	var shutdownOnce sync.Once
	triggerShutdown := func() { shutdownOnce.Do(func() { close(shutdownCh) }) }

	wc, err := startWorkerControl(env.token, triggerShutdown, func() map[string]any {
		return map[string]any{
			"pid": os.Getpid(), "role": env.role, "index": env.index, "generation": env.generation,
			"requests": requests.Load(), "started_at": startedAt.Unix(), "goroutines": runtime.NumGoroutine(),
		}
	})
	if err != nil {
		logger.Errorf("worker 控制端口监听失败: %v", err)
		return 1
	}
	defer wc.close()

	addr := listenAddr(sc.Listen)
	ln, err := listenTCP(addr)
	if err != nil {
		logger.Errorf("HTTP worker[%d] 监听 %s 失败: %v", env.index, addr, err)
		return 1
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		app.ServeHTTP(w, r)
	})
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: sc.ReadHeaderTimeout,
		IdleTimeout:       sc.IdleTimeout,
		ErrorLog:          log.New(&serverErrorLog{logger: logger}, "", 0),
	}

	// 管理信号：收到信号 / master 指令 / master 失联都走优雅退出流程
	stopSignals := notifyWorkerSignals(triggerShutdown)
	defer stopSignals()
	stopWatch := watchMaster(env, triggerShutdown)
	defer stopWatch()

	// 先监听成功，再向 master 上报就绪
	if err := registerWithMaster(env, wc.addr); err != nil {
		logger.Errorf("HTTP worker[%d] 就绪上报失败: %v", env.index, err)
		_ = ln.Close()
		return 1
	}
	logger.Infof("HTTP worker[%d] 已监听 http://%s (pid=%d, gen=%d, accept_loops=%d, reuse_port=%v)",
		env.index, addr, os.Getpid(), env.generation, env.acceptLoops, reusePortSupported)

	serveErr := make(chan error, env.acceptLoops)
	for i := 0; i < env.acceptLoops; i++ {
		go func() {
			err := srv.Serve(ln)
			if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
				err = nil
			}
			serveErr <- err
		}()
	}

	var fatal error
	select {
	case <-shutdownCh:
	case fatal = <-serveErr:
		if fatal != nil {
			logger.Errorf("HTTP worker[%d] 服务异常: %v", env.index, fatal)
			triggerShutdown()
		}
	}

	// 优雅退出：停止接收新连接，等待在途请求与后台任务结束
	ctx, cancel := context.WithTimeout(context.Background(), sc.GracefulTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Warnf("HTTP worker[%d] 优雅退出超时，强制关闭剩余连接: %v", env.index, err)
		_ = srv.Close()
	}
	_ = app.WaitTimeout(ctx)
	_ = wc.srv.Shutdown(context.Background())
	logger.Infof("HTTP worker[%d] 已退出 (pid=%d)", env.index, os.Getpid())
	if fatal != nil {
		return 1
	}
	return 0
}

// serverErrorLog 把 net/http 内部日志（如 TLS 握手失败）转入框架日志。
type serverErrorLog struct {
	logger *Logger
}

func (s *serverErrorLog) Write(p []byte) (int, error) {
	if s.logger != nil {
		s.logger.Debugf("http.Server: %s", strings.TrimSpace(string(p)))
	}
	return len(p), nil
}

func runProcessWorker(env workerEnv, sc serverConfig, app *App, rt *Runtime, name string) int {
	logger := app.Logger()
	var def *processDef
	for _, d := range loadProcessDefs(app.Config()) {
		if d.Name == name {
			dd := d
			def = &dd
			break
		}
	}
	if def == nil {
		logger.Errorf("进程 %s 未在 config/process.yaml 中配置或未启用", name)
		return 1
	}
	factory, ok := LookupProcess(def.Handler)
	if !ok {
		logger.Errorf("进程 %s 的处理器 %q 未注册 (已注册: %s)", name, def.Handler, strings.Join(ProcessNames(), ", "))
		return 1
	}

	ctx, cancel := context.WithCancel(context.Background())
	var stopOnce sync.Once
	triggerStop := func() { stopOnce.Do(cancel) }

	wc, err := startWorkerControl(env.token, triggerStop, func() map[string]any {
		return map[string]any{"pid": os.Getpid(), "role": env.role, "index": env.index, "generation": env.generation}
	})
	if err != nil {
		logger.Errorf("进程 %s 控制端口监听失败: %v", name, err)
		return 1
	}
	defer wc.close()

	stopSignals := notifyWorkerSignals(triggerStop)
	defer stopSignals()
	stopWatch := watchMaster(env, triggerStop)
	defer stopWatch()

	if err := registerWithMaster(env, wc.addr); err != nil {
		logger.Errorf("进程 %s 就绪上报失败: %v", name, err)
		return 1
	}

	handle := &WorkerHandle{
		Name:      def.Name,
		Index:     env.index,
		Count:     env.count,
		Listen:    def.Listen,
		Logger:    logger,
		Config:    app.Config(),
		Container: app.Container(),
	}
	p := factory()
	logger.Infof("自定义进程 %s[%d/%d] 已启动 (pid=%d, gen=%d)", name, env.index+1, env.count, os.Getpid(), env.generation)
	if err := p.Start(ctx, handle); err != nil && ctx.Err() == nil {
		logger.Errorf("自定义进程 %s[%d] 运行出错: %v", name, env.index, err)
		return 1
	}
	logger.Infof("自定义进程 %s[%d] 已退出", name, env.index)
	return 0
}
