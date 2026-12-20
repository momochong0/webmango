package webman

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Process 是自定义进程：对应 webman 的自定义进程（定时任务、TCP/UDP/WebSocket 服务、队列消费者等）。
// Start 在独立的工作进程中运行，应阻塞直到 ctx 被取消后优雅返回。
type Process interface {
	Start(ctx context.Context, w *WorkerHandle) error
}

// ProcessFactory 创建自定义进程实例。
type ProcessFactory func() Process

var (
	processMu       sync.RWMutex
	processRegistry = map[string]ProcessFactory{}
)

// RegisterProcess 以名称注册自定义进程（通常在 app/process 包的 init 中调用）。
func RegisterProcess(name string, factory ProcessFactory) {
	if name == "" || factory == nil {
		panic("webman: 进程名称与工厂不能为空")
	}
	processMu.Lock()
	processRegistry[name] = factory
	processMu.Unlock()
}

// LookupProcess 查找自定义进程工厂。
func LookupProcess(name string) (ProcessFactory, bool) {
	processMu.RLock()
	defer processMu.RUnlock()
	f, ok := processRegistry[name]
	return f, ok
}

// ProcessNames 返回已注册的自定义进程处理器名称。
func ProcessNames() []string {
	processMu.RLock()
	defer processMu.RUnlock()
	out := make([]string, 0, len(processRegistry))
	for n := range processRegistry {
		out = append(out, n)
	}
	return out
}

// WorkerHandle 是传给自定义进程的运行时句柄：提供进程配置、日志、容器和监听辅助方法。
type WorkerHandle struct {
	Name      string
	Index     int
	Count     int
	Listen    string
	Logger    *Logger
	Config    *Config
	Container *Container
}

// Addr 把 listen 配置（如 "websocket://127.0.0.1:8888"、"tcp://0.0.0.0:9000"、":9000"）转换为可监听地址。
func (w *WorkerHandle) Addr() string {
	s := strings.TrimSpace(w.Listen)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if strings.HasPrefix(s, ":") {
		s = "0.0.0.0" + s
	}
	return s
}

// ServeTCP 在 w.Listen 上启动 TCP 服务，为每个连接调用 handler；ctx 取消时优雅关闭。
func (w *WorkerHandle) ServeTCP(ctx context.Context, handler func(net.Conn)) error {
	addr := w.Addr()
	if addr == "" {
		return errors.New("webman: 进程 " + w.Name + " 未配置 listen 地址")
	}
	ln, err := listenTCP(addr)
	if err != nil {
		return fmt.Errorf("进程 %s 监听 %s 失败: %w", w.Name, addr, err)
	}
	var (
		mu    sync.Mutex
		conns = map[net.Conn]struct{}{}
		wg    sync.WaitGroup
	)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns[conn] = struct{}{}
			mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					mu.Lock()
					delete(conns, conn)
					mu.Unlock()
					_ = conn.Close()
				}()
				handler(conn)
			}()
		}
	}()
	<-ctx.Done()
	_ = ln.Close()
	mu.Lock()
	for c := range conns {
		_ = c.Close()
	}
	mu.Unlock()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	return nil
}

// ServeWS 在 w.Listen 上启动 WebSocket 服务，为每个连接调用 handler；ctx 取消时关闭连接。
func (w *WorkerHandle) ServeWS(ctx context.Context, handler func(*WSConn)) error {
	addr := w.Addr()
	if addr == "" {
		return errors.New("webman: 进程 " + w.Name + " 未配置 listen 地址")
	}
	var (
		mu    sync.Mutex
		conns = map[*WSConn]struct{}{}
	)
	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		conn, err := Upgrade(rw, r)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		conns[conn] = struct{}{}
		mu.Unlock()
		defer func() {
			mu.Lock()
			delete(conns, conn)
			mu.Unlock()
			_ = conn.Close()
		}()
		handler(conn)
	})
	ln, err := listenTCP(addr)
	if err != nil {
		return fmt.Errorf("进程 %s 监听 %s 失败: %w", w.Name, addr, err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()
	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(shCtx)
		cancel()
		mu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		return <-serveErr
	case err := <-serveErr:
		return err
	}
}

// ServeHTTP 在 w.Listen 上启动自定义 HTTP 服务；ctx 取消时优雅关闭。
func (w *WorkerHandle) ServeHTTP(ctx context.Context, handler http.Handler) error {
	addr := w.Addr()
	if addr == "" {
		return errors.New("webman: 进程 " + w.Name + " 未配置 listen 地址")
	}
	ln, err := listenTCP(addr)
	if err != nil {
		return fmt.Errorf("进程 %s 监听 %s 失败: %w", w.Name, addr, err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()
	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = srv.Shutdown(shCtx)
		cancel()
		return <-serveErr
	case err := <-serveErr:
		return err
	}
}
