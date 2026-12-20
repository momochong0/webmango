package webman

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type workerProc struct {
	id          int
	role        string // "http" 或 "process:<name>"
	index       int
	count       int
	generation  int
	cmd         *exec.Cmd
	pid         int
	startedAt   time.Time
	readyCh     chan struct{}
	readyOnce   sync.Once
	waitDone    chan struct{}
	acceptLoops int

	mu            sync.Mutex
	ctlAddr       string
	exitErr       error
	stopRequested bool
}

func (w *workerProc) markReady(ctl string, loops int) {
	w.mu.Lock()
	w.ctlAddr = ctl
	if loops > 0 {
		w.acceptLoops = loops
	}
	w.mu.Unlock()
	w.readyOnce.Do(func() { close(w.readyCh) })
}

func (w *workerProc) requestStop() {
	w.mu.Lock()
	w.stopRequested = true
	w.mu.Unlock()
}

func (w *workerProc) isStopRequested() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stopRequested
}

func (w *workerProc) controlAddr() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ctlAddr
}

// master 是主进程（守护进程）：负责拉起/监控/平滑重载所有 worker，并提供控制端口给 CLI。
type master struct {
	opts   Options
	base   string
	cfg    *Config
	sc     serverConfig
	logger *Logger
	exe    string
	token  string

	controlAddr string
	ctlLn       net.Listener
	ctlSrv      *http.Server

	mu           sync.Mutex
	nextID       int
	generation   int
	workers      map[int]*workerProc
	restartCount int
	reloadCount  int
	reloading    bool
	shuttingDown bool
	startedAt    time.Time

	reloadMu  sync.Mutex
	stopCh    chan struct{}
	stopOnce  sync.Once
	doneCh    chan struct{}
	watchDirs []string
}

func (m *master) isShuttingDown() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shuttingDown
}

// ---------- worker 生命周期 ----------

func (m *master) startWorker(role string, index, count, gen, acceptLoops int) (*workerProc, error) {
	m.mu.Lock()
	m.nextID++
	id := m.nextID
	m.mu.Unlock()

	cmd := exec.Command(m.exe, "__worker")
	cmd.Dir = m.base
	cmd.Env = append(os.Environ(),
		envBaseDir+"="+m.base,
		envRole+"="+role,
		envWorkerIndex+"="+strconv.Itoa(index),
		envWorkerCount+"="+strconv.Itoa(count),
		envWorkerGen+"="+strconv.Itoa(gen),
		envMasterControl+"="+m.controlAddr,
		envControlToken+"="+m.token,
		envAcceptLoops+"="+strconv.Itoa(acceptLoops),
	)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = childProcAttr()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	wp := &workerProc{
		id:          id,
		role:        role,
		index:       index,
		count:       count,
		generation:  gen,
		cmd:         cmd,
		pid:         cmd.Process.Pid,
		startedAt:   time.Now(),
		readyCh:     make(chan struct{}),
		waitDone:    make(chan struct{}),
		acceptLoops: acceptLoops,
	}
	m.mu.Lock()
	m.workers[id] = wp
	m.mu.Unlock()
	go m.waitWorker(wp)

	select {
	case <-wp.readyCh:
		return wp, nil
	case <-wp.waitDone:
		// 标记为主动停止，避免 waitWorker 把“启动失败”误判为异常退出并无限自动拉起
		wp.requestStop()
		return nil, fmt.Errorf("worker %s[%d] 启动即退出: %v", role, index, wp.exitErr)
	case <-time.After(20 * time.Second):
		wp.requestStop()
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("worker %s[%d] 启动超时（20s）", role, index)
	}
}

func (m *master) waitWorker(wp *workerProc) {
	err := wp.cmd.Wait()
	wp.mu.Lock()
	wp.exitErr = err
	wp.mu.Unlock()
	close(wp.waitDone)

	m.mu.Lock()
	delete(m.workers, wp.id)
	shuttingDown := m.shuttingDown
	siblings := 0
	for _, w := range m.workers {
		if w.role == wp.role && w.index == wp.index {
			siblings++
		}
	}
	m.mu.Unlock()

	if shuttingDown || wp.isStopRequested() || siblings > 0 {
		return
	}
	// 非预期退出：自动拉起（workerman 风格守护）
	m.mu.Lock()
	m.restartCount++
	m.mu.Unlock()
	m.logger.Errorf("worker %s[%d] (pid=%d) 异常退出: %v，1 秒后自动拉起", wp.role, wp.index, wp.pid, err)
	go func() {
		select {
		case <-time.After(time.Second):
		case <-m.stopCh:
			return
		}
		if m.isShuttingDown() {
			return
		}
		loops := wp.acceptLoops
		if loops < 1 {
			loops = 1
		}
		if _, err := m.startWorker(wp.role, wp.index, wp.count, wp.generation, loops); err != nil {
			m.logger.Errorf("自动拉起 worker %s[%d] 失败: %v", wp.role, wp.index, err)
		} else {
			m.logger.Infof("worker %s[%d] 已自动拉起", wp.role, wp.index)
		}
	}()
}

// stopWorkers 并发停止一组 worker：先请求优雅退出，超时后强制结束。
func (m *master) stopWorkers(ws []*workerProc) {
	var wg sync.WaitGroup
	for _, w := range ws {
		if w == nil {
			continue
		}
		w.requestStop()
		wg.Add(1)
		go func(w *workerProc) {
			defer wg.Done()
			addr := w.controlAddr()
			if addr == "" {
				// 尚未上报就绪，直接结束
				_ = w.cmd.Process.Kill()
				<-w.waitDone
				return
			}
			if err := notifyWorkerShutdown(addr, m.token); err != nil {
				// 控制端口不可达时退回强杀，避免拖住停止流程
				m.logger.Warnf("通知 worker %s[%d] 优雅退出失败: %v，改为强制结束", w.role, w.index, err)
				_ = w.cmd.Process.Kill()
				<-w.waitDone
				return
			}
			select {
			case <-w.waitDone:
			case <-time.After(m.sc.GracefulTimeout + 4*time.Second):
				m.logger.Warnf("worker %s[%d] (pid=%d) 优雅退出超时，强制结束", w.role, w.index, w.pid)
				_ = w.cmd.Process.Kill()
				<-w.waitDone
			}
		}(w)
	}
	wg.Wait()
}

type workerTarget struct {
	role  string
	index int
	count int
	loops int
}

// desiredTargets 根据最新配置计算期望运行的 worker 列表。
func (m *master) desiredTargets(cfg *Config, sc serverConfig) []workerTarget {
	var out []workerTarget
	httpCount := sc.Count
	if sc.ReusePort && reusePortSupported {
		for i := 0; i < httpCount; i++ {
			out = append(out, workerTarget{role: "http", index: i, count: httpCount, loops: 1})
		}
	} else {
		// 不支持 SO_REUSEPORT（如 Windows）：折叠为单个 HTTP 进程，由 Go 运行时按 GOMAXPROCS
		// 并发调度连接（net/http 每个连接一个 goroutine）；仍上报 count 供应用感知。
		out = append(out, workerTarget{role: "http", index: 0, count: httpCount, loops: 1})
	}
	for _, d := range loadProcessDefs(cfg) {
		if _, ok := LookupProcess(d.Handler); !ok {
			m.logger.Warnf("进程 %s 的处理器 %s 未注册，跳过", d.Name, d.Handler)
			continue
		}
		for i := 0; i < d.Count; i++ {
			out = append(out, workerTarget{role: "process:" + d.Name, index: i, count: d.Count, loops: 1})
		}
	}
	return out
}

func targetKey(role string, index int) string {
	return role + "#" + strconv.Itoa(index)
}

func procKey(w *workerProc) string { return targetKey(w.role, w.index) }

// doReload 平滑重载：重新读取配置并滚动重建需要更新的 worker。
func (m *master) doReload(trigger string) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	if m.isShuttingDown() {
		return errors.New("服务正在停止")
	}
	m.mu.Lock()
	m.reloading = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.reloading = false
		m.mu.Unlock()
	}()

	newCfg, err := LoadConfig(m.sc.ConfigDir)
	if err != nil {
		m.logger.Errorf("重载失败，配置读取错误: %v", err)
		return err
	}
	newSc := loadServerConfig(newCfg, m.base)
	newSc.Listen = m.sc.Listen // 监听地址变更需 restart，重载时沿用旧地址
	SetConfig(newCfg)

	m.mu.Lock()
	m.generation++
	gen := m.generation
	old := make([]*workerProc, 0, len(m.workers))
	for _, w := range m.workers {
		old = append(old, w)
	}
	m.mu.Unlock()

	targets := m.desiredTargets(newCfg, newSc)
	desiredKeys := map[string]bool{}
	for _, t := range targets {
		desiredKeys[targetKey(t.role, t.index)] = true
	}
	// 不可重载的自定义进程（reloadable: false）在配置仍存在时保持不动
	nonReloadable := map[string]bool{}
	for _, d := range loadProcessDefs(newCfg) {
		if !d.Reloadable {
			nonReloadable["process:"+d.Name] = true
		}
	}
	keep := map[*workerProc]bool{}
	oldByKey := map[string]*workerProc{}
	for _, w := range old {
		oldByKey[procKey(w)] = w
		if nonReloadable[w.role] && desiredKeys[procKey(w)] {
			keep[w] = true
		}
	}
	var toStop []*workerProc
	for _, w := range old {
		if !keep[w] {
			toStop = append(toStop, w)
		}
	}

	m.logger.Infof("开始平滑重载（触发: %s，第 %d 代，目标 worker 数: %d）", trigger, gen, len(targets))
	zeroDowntime := newSc.ReusePort && reusePortSupported

	if zeroDowntime {
		// 先启动新一代 worker（SO_REUSEPORT 共享端口），全部就绪后再优雅停止旧代
		var started []*workerProc
		ok := true
		for _, t := range targets {
			if w, exists := oldByKey[targetKey(t.role, t.index)]; exists && keep[w] {
				continue
			}
			w, err := m.startWorker(t.role, t.index, t.count, gen, t.loops)
			if err != nil {
				m.logger.Errorf("启动新 worker %s[%d] 失败，回滚本次重载: %v", t.role, t.index, err)
				ok = false
				break
			}
			started = append(started, w)
		}
		if !ok {
			m.logger.Infof("回滚：停止已启动的 %d 个新 worker，旧 worker 继续服务", len(started))
			m.stopWorkers(started)
			return errors.New("平滑重载失败，已回滚")
		}
		m.stopWorkers(toStop)
	} else {
		// 先停旧再起新（期间可能有极短中断）
		m.stopWorkers(toStop)
		var failed int
		for _, t := range targets {
			if w, exists := oldByKey[targetKey(t.role, t.index)]; exists && keep[w] {
				continue
			}
			if _, err := m.startWorker(t.role, t.index, t.count, gen, t.loops); err != nil {
				m.logger.Errorf("启动 worker %s[%d] 失败: %v", t.role, t.index, err)
				time.Sleep(500 * time.Millisecond)
				if _, err = m.startWorker(t.role, t.index, t.count, gen, t.loops); err != nil {
					m.logger.Errorf("重试启动 worker %s[%d] 仍失败: %v", t.role, t.index, err)
					failed++
				}
			}
		}
		if failed > 0 {
			return fmt.Errorf("重载完成，但有 %d 个 worker 启动失败", failed)
		}
	}

	m.mu.Lock()
	m.reloadCount++
	m.sc = newSc
	m.cfg = newCfg
	reloads := m.reloadCount
	m.mu.Unlock()
	m.logger.Infof("平滑重载完成（第 %d 代，累计重载 %d 次）", gen, reloads)
	return nil
}

// ---------- 控制端口 ----------

func (m *master) checkToken(r *http.Request) bool {
	tok := r.Header.Get(headerToken)
	if tok == "" {
		tok = r.URL.Query().Get("token")
	}
	return tok != "" && tok == m.token
}

func (m *master) controlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/__ping", func(w http.ResponseWriter, r *http.Request) {
		if !m.checkToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("pong"))
	})
	mux.HandleFunc("/__ready", m.handleReady)
	mux.HandleFunc("/status", m.handleStatus)
	mux.HandleFunc("/reload", m.handleReload)
	mux.HandleFunc("/stop", m.handleStop)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (m *master) handleReady(w http.ResponseWriter, r *http.Request) {
	if !m.checkToken(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req readyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	var target *workerProc
	for _, wp := range m.workers {
		if wp.pid == req.PID {
			target = wp
			break
		}
	}
	m.mu.Unlock()
	if target == nil {
		http.Error(w, "unknown pid", http.StatusNotFound)
		return
	}
	target.markReady(req.Control, req.AcceptLoops)
	writeJSON(w, http.StatusOK, M{"ok": true})
}

func (m *master) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !m.checkToken(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	m.mu.Lock()
	st := statusResponse{
		Name:      m.opts.Name,
		Version:   m.opts.Version,
		PID:       os.Getpid(),
		Listen:    m.sc.Listen,
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		ReusePort: m.sc.ReusePort,
		Watch:     m.watchEnabled(),
		StartedAt: m.startedAt.Unix(),
		Uptime:    time.Since(m.startedAt).Seconds(),
		Reloads:   m.reloadCount,
		Restarts:  m.restartCount,
	}
	for _, wp := range m.workers {
		state := "running"
		select {
		case <-wp.readyCh:
		default:
			state = "starting"
		}
		if wp.isStopRequested() {
			state = "stopping"
		}
		st.Workers = append(st.Workers, workerStatus{
			ID: wp.id, Role: wp.role, Index: wp.index, PID: wp.pid, State: state,
			Generation: wp.generation, StartedAt: wp.startedAt.Unix(), AcceptLoops: wp.acceptLoops,
		})
	}
	m.mu.Unlock()
	sort.Slice(st.Workers, func(i, j int) bool {
		if st.Workers[i].Role != st.Workers[j].Role {
			return st.Workers[i].Role < st.Workers[j].Role
		}
		return st.Workers[i].Index < st.Workers[j].Index
	})
	writeJSON(w, http.StatusOK, st)
}

func (m *master) watchEnabled() bool { return len(m.watchDirs) > 0 }

func (m *master) handleReload(w http.ResponseWriter, r *http.Request) {
	if !m.checkToken(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := m.doReload("cli/http"); err != nil {
		writeJSON(w, http.StatusInternalServerError, M{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, M{"ok": true})
}

func (m *master) handleStop(w http.ResponseWriter, r *http.Request) {
	if !m.checkToken(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	writeJSON(w, http.StatusOK, M{"ok": true})
	go m.shutdown()
}

// shutdown 优雅停止全部 worker 并清理控制文件。
func (m *master) shutdown() {
	m.stopOnce.Do(func() {
		m.mu.Lock()
		m.shuttingDown = true
		ws := make([]*workerProc, 0, len(m.workers))
		for _, w := range m.workers {
			ws = append(ws, w)
		}
		m.mu.Unlock()

		m.logger.Infof("%s 正在停止（%d 个 worker）...", m.opts.Name, len(ws))
		close(m.stopCh)
		m.stopWorkers(ws)
		if m.ctlSrv != nil {
			_ = m.ctlSrv.Close()
		}
		_ = os.Remove(m.sc.CTLFile)
		_ = os.Remove(m.sc.PIDFile)
		m.logger.Infof("%s 已停止", m.opts.Name)
		close(m.doneCh)
	})
}

// ---------- 文件监控 ----------

type fileStamp struct {
	mod  time.Time
	size int64
}

func (m *master) defaultWatchDirs() []string {
	if dirs := m.cfg.Strings("server.watch_dirs"); len(dirs) > 0 {
		return dirs
	}
	// 只监控源码/配置/视图目录；runtime、public（用户上传）不触发重启
	return []string{"app", "config", "route", "plugin", "plugins", "process", "bootstrap"}
}

func snapshotFiles(base string, dirs []string) map[string]fileStamp {
	out := map[string]fileStamp{}
	for _, d := range dirs {
		full := absPath(base, d)
		fi, err := os.Stat(full)
		if err != nil {
			continue
		}
		if !fi.IsDir() {
			out[d] = fileStamp{mod: fi.ModTime(), size: fi.Size()}
			continue
		}
		_ = filepath.WalkDir(full, func(p string, de fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if de.IsDir() {
				name := de.Name()
				if name == ".git" || name == "node_modules" || name == "vendor" || name == "runtime" || strings.HasPrefix(name, ".") && p != full {
					return filepath.SkipDir
				}
				return nil
			}
			name := de.Name()
			if strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, "~") || strings.HasPrefix(name, ".#") {
				return nil
			}
			info, err := de.Info()
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(base, p)
			out[rel] = fileStamp{mod: info.ModTime(), size: info.Size()}
			return nil
		})
	}
	return out
}

func diffSnapshots(oldSnap, newSnap map[string]fileStamp) []string {
	var changed []string
	for p, ns := range newSnap {
		os, ok := oldSnap[p]
		if !ok || !os.mod.Equal(ns.mod) || os.size != ns.size {
			changed = append(changed, p)
		}
	}
	for p := range oldSnap {
		if _, ok := newSnap[p]; !ok {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	return changed
}

func (m *master) watchLoop() {
	dirs := m.watchDirs
	if len(dirs) == 0 {
		return
	}
	snap := snapshotFiles(m.base, dirs)
	tk := time.NewTicker(m.sc.WatchInterval)
	defer tk.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-tk.C:
			m.mu.Lock()
			busy := m.shuttingDown || m.reloading
			m.mu.Unlock()
			if busy {
				continue
			}
			cur := snapshotFiles(m.base, dirs)
			changed := diffSnapshots(snap, cur)
			if len(changed) == 0 {
				continue
			}
			// 防抖：等待一小段时间让编辑器完成连续写入
			select {
			case <-time.After(250 * time.Millisecond):
			case <-m.stopCh:
				return
			}
			snap = snapshotFiles(m.base, dirs)
			shown := changed
			if len(shown) > 3 {
				shown = shown[:3]
			}
			suffix := ""
			if len(changed) > 3 {
				suffix = fmt.Sprintf(" 等 %d 个文件", len(changed))
			}
			m.logger.Infof("检测到文件变更: %s%s，开始自动重载", strings.Join(shown, ", "), suffix)
			if err := m.doReload("文件变更"); err != nil {
				m.logger.Errorf("自动重载失败: %v", err)
			}
			snap = snapshotFiles(m.base, dirs)
		}
	}
}

// ---------- 主进程启动 ----------

func runMaster(opts Options, watchFlag *bool) error {
	base := opts.BasePath
	cfgDir := filepath.Join(base, "config")
	if v := os.Getenv("WEBMANGO_CONFIG_DIR"); v != "" {
		cfgDir = absPath(base, v)
	}
	cfg, err := LoadConfig(cfgDir)
	if err != nil {
		return err
	}
	SetConfig(cfg)
	sc := loadServerConfig(cfg, base)
	if err := os.MkdirAll(sc.RuntimeDir, 0o755); err != nil {
		return err
	}

	// 检查是否已有实例在运行
	if cf, err := readControlFile(sc.CTLFile); err == nil {
		if err := pingMaster(cf.Control, cf.Token); err == nil {
			return fmt.Errorf("%s 已在运行 (pid=%d, control=%s)", opts.Name, cf.PID, cf.Control)
		}
		_ = os.Remove(sc.CTLFile)
	}

	var lc LogConfig
	if cfg.Has("log") {
		_ = cfg.Unmarshal("log", &lc)
	}
	if lc.Level == "" {
		lc.Level = "info"
	}
	if lc.Dir != "" && !filepath.IsAbs(lc.Dir) {
		lc.Dir = filepath.Join(base, lc.Dir)
	}
	if lc.Dir == "" {
		lc.Dir = filepath.Join(sc.RuntimeDir, "logs")
	}
	lc.Prefix = "[master] "
	lc.Console = cfg.Bool("log.console", true)
	logger := NewLogger(lc, base)

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	token := randomID(16)
	m := &master{
		opts:      opts,
		base:      base,
		cfg:       cfg,
		sc:        sc,
		logger:    logger,
		exe:       exe,
		token:     token,
		ctlLn:     ln,
		workers:   make(map[int]*workerProc),
		startedAt: time.Now(),
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}
	m.controlAddr = ln.Addr().String()
	m.ctlSrv = &http.Server{Handler: m.controlHandler(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = m.ctlSrv.Serve(ln) }()

	// 写入控制文件与 PID 文件
	cf := &controlFile{
		PID: os.Getpid(), Control: m.controlAddr, Token: token, StartedAt: m.startedAt.Unix(),
		Name: opts.Name, Version: opts.Version,
	}
	if err := writeControlFile(sc.CTLFile, cf); err != nil {
		_ = ln.Close()
		return fmt.Errorf("写入控制文件失败: %w", err)
	}
	_ = os.WriteFile(sc.PIDFile, []byte(strconv.Itoa(os.Getpid())), 0o644)

	watch := sc.Watch
	if watchFlag != nil {
		watch = *watchFlag
	}
	if watch {
		m.watchDirs = m.defaultWatchDirs()
	}

	logger.Infof("%s v%s 启动中 (pid=%d, platform=%s, listen=%s, workers=%d, reuse_port=%v, watch=%v)",
		opts.Name, opts.Version, os.Getpid(), runtime.GOOS+"/"+runtime.GOARCH, listenAddr(sc.Listen), sc.Count, sc.ReusePort, watch)

	// 启动初始 worker
	targets := m.desiredTargets(cfg, sc)
	failures := 0
	for _, t := range targets {
		if _, err := m.startWorker(t.role, t.index, t.count, 0, t.loops); err != nil {
			logger.Errorf("启动 worker %s[%d] 失败: %v", t.role, t.index, err)
			failures++
		}
	}
	if failures > 0 {
		m.shutdown()
		return fmt.Errorf("%d/%d 个 worker 启动失败，服务退出（请查看 runtime/logs 下的日志）", failures, len(targets))
	}
	logger.Infof("启动完成: http://%s (%d 个 worker，进程模型=%s)",
		listenAddr(sc.Listen), len(targets),
		map[bool]string{true: "SO_REUSEPORT 多进程", false: "单进程 + Go 并发调度"}[sc.ReusePort])

	if watch {
		go m.watchLoop()
	}

	stopSignals := notifyMasterSignals(
		func() { go m.shutdown() },
		func() { go func() { _ = m.doReload("signal") }() },
	)
	<-m.doneCh
	stopSignals()
	_ = logger.Close()
	return nil
}
