package webman

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// FrameworkVersion 是框架版本号。
const FrameworkVersion = "0.2.0"

// Main 是应用入口：解析命令行并执行（start/stop/restart/reload/status/route:list/make:controller ...）。
func Main(opts Options) {
	os.Exit(runCLI(opts, os.Args[1:]))
}

func resolveBase(p string) string {
	if p == "" {
		p = "."
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func runCLI(opts Options, args []string) int {
	// master 拉起的内部子进程模式（环境变量 WEBMANGO_ROLE 由 master 注入）
	if os.Getenv(envRole) != "" || (len(args) > 0 && args[0] == "__worker") {
		return runWorker(opts)
	}
	opts.BasePath = resolveBase(opts.BasePath)
	if opts.Name == "" {
		opts.Name = "webmango-app"
	}
	if opts.Version == "" {
		opts.Version = FrameworkVersion
	}

	cmd := "start"
	var rest []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		rest = args[1:]
	} else {
		rest = args
	}

	switch cmd {
	case "start":
		return cmdStart(opts, rest)
	case "stop":
		return cmdStop(opts)
	case "restart":
		return cmdRestart(opts, rest)
	case "reload":
		return cmdReload(opts)
	case "status":
		return cmdStatus(opts)
	case "route:list", "routes":
		return cmdRouteList(opts)
	case "make:controller":
		return cmdMakeController(opts, rest)
	case "make:middleware":
		return cmdMakeMiddleware(opts, rest)
	case "plugin:list", "plugins":
		return cmdPluginList(opts)
	case "plugin:enable":
		return cmdPluginToggle(opts, rest, true)
	case "plugin:disable":
		return cmdPluginToggle(opts, rest, false)
	case "plugin:install":
		return cmdPluginInstall(opts, rest)
	case "plugin:uninstall":
		return cmdPluginUninstall(opts, rest)
	case "make:plugin":
		return cmdMakePlugin(opts, rest)
	case "version", "--version", "-V":
		fmt.Printf("%s v%s (webmango framework v%s, goto webman-style for Go)\n", opts.Name, opts.Version, FrameworkVersion)
		return 0
	case "help", "--help", "-h":
		printHelp(opts)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n\n", cmd)
		printHelp(opts)
		return 2
	}
}

func printHelp(opts Options) {
	fmt.Printf(`%s v%s - webmango (webman 风格的 Go 常驻内存框架)

用法:
  %s <command> [options]

命令:
  start [-d] [-w|--no-watch] [--workers N] [--listen ADDR]
                         前台启动（默认）；-d 后台守护运行
  stop                   优雅停止所有 worker 与主进程
  restart [-w|--no-watch] [--workers N] [--listen ADDR]
                         重启服务（stop + 守护方式 start；--foreground 可前台重启）
  reload                 平滑重载：滚动重启全部 worker，重新加载配置与代码
                           （支持 SO_REUSEPORT 的平台先起新进程再停旧进程，零停机）
  status                 查看主进程与各 worker 状态
  route:list             列出全部已注册路由
  make:controller <Name> 生成控制器骨架 app/controller/<Name>.go
  make:middleware <Name> 生成中间件骨架 app/middleware/<Name>.go
  make:plugin <name>     生成插件骨架 plugin/<name>/plugin.go
  plugin:list            列出全部已注册插件及启用/安装状态
  plugin:enable <name>   启用插件（写入 runtime/plugins.json，reload/restart 后生效）
  plugin:disable <name>  禁用插件（写入 runtime/plugins.json，reload/restart 后生效）
  plugin:install <name>  安装并启用插件（执行插件 Install 回调，记录版本与安装时间）
  plugin:uninstall <name> 卸载插件（执行插件 Uninstall 回调并移除状态记录）
  version                显示版本
  help                   显示帮助

环境变量:
  WEBMANGO_LISTEN           覆盖 server.listen
  WEBMANGO_WORKERS          覆盖 server.count
  WEBMANGO_CONFIG_DIR       覆盖配置目录
  WEBMANGO_RUNTIME_DIR      覆盖 runtime 目录
`, opts.Name, opts.Version, filepath.Base(os.Args[0]))
}

// cliServerConfig 读取配置并计算运行时路径（供 CLI 命令定位控制文件）。
func cliServerConfig(opts Options) (serverConfig, *Config, error) {
	cfgDir := filepath.Join(opts.BasePath, "config")
	if v := os.Getenv("WEBMANGO_CONFIG_DIR"); v != "" {
		cfgDir = absPath(opts.BasePath, v)
	}
	cfg, err := LoadConfig(cfgDir)
	if err != nil {
		return serverConfig{}, nil, err
	}
	return loadServerConfig(cfg, opts.BasePath), cfg, nil
}

// runningControl 返回正在运行的 master 控制信息；未运行时打印提示并返回 nil。
func runningControl(opts Options) (*controlFile, serverConfig) {
	sc, _, err := cliServerConfig(opts)
	if err != nil {
		sc = serverConfig{RuntimeDir: filepath.Join(opts.BasePath, "runtime"), GracefulTimeout: 10 * time.Second}
	}
	ctlPath := filepath.Join(sc.RuntimeDir, "webmango.ctl.json")
	cf, err := readControlFile(ctlPath)
	if err != nil {
		return nil, sc
	}
	if err := pingMaster(cf.Control, cf.Token); err != nil {
		return nil, sc
	}
	return cf, sc
}

// ---------- start ----------

func cmdStart(opts Options, args []string) int {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	daemon := fs.Bool("d", false, "后台运行")
	fs.BoolVar(daemon, "daemon", false, "后台运行")
	watch := fs.Bool("w", false, "开启文件监控自动重载")
	noWatch := fs.Bool("no-watch", false, "关闭文件监控")
	workers := fs.Int("workers", 0, "覆盖 HTTP worker 数量")
	listen := fs.String("listen", "", "覆盖监听地址，如 http://0.0.0.0:8787")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "参数错误:", err)
		return 2
	}
	if *workers > 0 {
		_ = os.Setenv("WEBMANGO_WORKERS", itoa(*workers))
	}
	if *listen != "" {
		_ = os.Setenv("WEBMANGO_LISTEN", *listen)
	}
	var watchFlag *bool
	if *watch {
		t := true
		watchFlag = &t
	}
	if *noWatch {
		f := false
		watchFlag = &f
	}
	if *daemon {
		return startDaemon(opts, watchFlag)
	}
	if err := runMaster(opts, watchFlag); err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		return 1
	}
	return 0
}

// startDaemon 以后台方式拉起本程序的 `start` 命令（不带 -d），并等待 master 控制端口就绪。
func startDaemon(opts Options, watchFlag *bool) int {
	sc, _, err := cliServerConfig(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败:", err)
		return 1
	}
	if cf, err := readControlFile(sc.CTLFile); err == nil && pingMaster(cf.Control, cf.Token) == nil {
		fmt.Printf("%s 已在运行 (pid=%d)\n", opts.Name, cf.PID)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "获取可执行文件路径失败:", err)
		return 1
	}
	logDir := filepath.Join(sc.RuntimeDir, "logs")
	_ = os.MkdirAll(logDir, 0o755)
	logPath := filepath.Join(logDir, "daemon.out")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, "打开后台日志失败:", err)
		return 1
	}
	defer lf.Close()

	args := []string{"start"}
	if watchFlag != nil {
		if *watchFlag {
			args = append(args, "-w")
		} else {
			args = append(args, "--no-watch")
		}
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = opts.BasePath
	cmd.Env = append(os.Environ(), envDaemon+"=1")
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.SysProcAttr = detachProcAttr()
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "后台启动失败:", err)
		return 1
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cf, err := readControlFile(sc.CTLFile); err == nil && (cf.PID == pid || pingMaster(cf.Control, cf.Token) == nil) {
			if pingMaster(cf.Control, cf.Token) == nil {
				fmt.Printf("%s 已在后台启动 (pid=%d)\n日志文件: %s\n", opts.Name, cf.PID, logPath)
				return 0
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	fmt.Fprintf(os.Stderr, "后台启动超时，请查看日志: %s\n", logPath)
	return 1
}

// ---------- stop / reload / restart / status ----------

func cmdStop(opts Options) int {
	cf, sc := runningControl(opts)
	if cf == nil {
		fmt.Printf("%s 未运行\n", opts.Name)
		return 1
	}
	code, raw, err := postJSON(cf.Control, "/stop", cf.Token, nil, 5*time.Second)
	if err != nil || code != http.StatusOK {
		fmt.Fprintf(os.Stderr, "停止失败: err=%v resp=%s\n", err, string(raw))
		return 1
	}
	fmt.Printf("正在停止 %s (pid=%d)...\n", opts.Name, cf.PID)
	deadline := time.Now().Add(sc.GracefulTimeout + 15*time.Second)
	for time.Now().Before(deadline) {
		if err := pingMaster(cf.Control, cf.Token); err != nil {
			fmt.Printf("%s 已停止\n", opts.Name)
			return 0
		}
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Fprintf(os.Stderr, "等待进程退出超时 (pid=%d)\n", cf.PID)
	return 1
}

func cmdReload(opts Options) int {
	cf, _ := runningControl(opts)
	if cf == nil {
		fmt.Printf("%s 未运行\n", opts.Name)
		return 1
	}
	code, raw, err := postJSON(cf.Control, "/reload", cf.Token, nil, 180*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "重载失败:", err)
		return 1
	}
	if code != http.StatusOK {
		fmt.Fprintf(os.Stderr, "重载失败: %s\n", strings.TrimSpace(string(raw)))
		return 1
	}
	fmt.Printf("%s 平滑重载完成\n", opts.Name)
	return 0
}

// cmdRestart 重启服务：默认以守护方式重新启动（避免在终端里阻塞），
// 传入 -f/--foreground 可前台运行；-w/--no-watch 与 --workers/--listen 会透传给新进程。
func cmdRestart(opts Options, args []string) int {
	if cf, _ := runningControl(opts); cf != nil {
		if code := cmdStop(opts); code != 0 {
			return code
		}
	}
	fs := flag.NewFlagSet("restart", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	foreground := fs.Bool("f", false, "前台运行（默认后台）")
	fs.BoolVar(foreground, "foreground", false, "前台运行（默认后台）")
	watch := fs.Bool("w", false, "开启文件监控自动重载")
	noWatch := fs.Bool("no-watch", false, "关闭文件监控")
	workers := fs.Int("workers", 0, "覆盖 HTTP worker 数量")
	listen := fs.String("listen", "", "覆盖监听地址")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "参数错误:", err)
		return 2
	}
	if *workers > 0 {
		_ = os.Setenv("WEBMANGO_WORKERS", itoa(*workers))
	}
	if *listen != "" {
		_ = os.Setenv("WEBMANGO_LISTEN", *listen)
	}
	var watchFlag *bool
	if *watch {
		t := true
		watchFlag = &t
	}
	if *noWatch {
		f := false
		watchFlag = &f
	}
	if *foreground {
		if err := runMaster(opts, watchFlag); err != nil {
			fmt.Fprintln(os.Stderr, "启动失败:", err)
			return 1
		}
		return 0
	}
	return startDaemon(opts, watchFlag)
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d.Seconds())
	day := s / 86400
	s %= 86400
	h := s / 3600
	s %= 3600
	m := s / 60
	sec := s % 60
	var b strings.Builder
	if day > 0 {
		fmt.Fprintf(&b, "%dd ", day)
	}
	if h > 0 || day > 0 {
		fmt.Fprintf(&b, "%dh ", h)
	}
	if m > 0 || h > 0 || day > 0 {
		fmt.Fprintf(&b, "%dm ", m)
	}
	fmt.Fprintf(&b, "%ds", sec)
	return b.String()
}

func cmdStatus(opts Options) int {
	cf, _ := runningControl(opts)
	if cf == nil {
		fmt.Printf("%s 未运行\n", opts.Name)
		return 1
	}
	st, err := fetchStatus(cf.Control, cf.Token, 5*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "获取状态失败:", err)
		return 1
	}
	fmt.Printf("%s v%s  (框架 webmango v%s)\n", st.Name, st.Version, FrameworkVersion)
	fmt.Printf("主进程 PID: %d    监听: %s    平台: %s\n", st.PID, st.Listen, st.Platform)
	fmt.Printf("运行时长: %s    累计重载: %d    异常自愈重启: %d\n", formatDuration(time.Duration(st.Uptime)*time.Second), st.Reloads, st.Restarts)
	fmt.Printf("SO_REUSEPORT 多进程: %v    文件监控自动重载: %v    worker 进程数: %d\n\n", st.ReusePort, st.Watch, len(st.Workers))
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ROLE\tINDEX\tPID\tSTATE\tGENERATION\tACCEPT_LOOPS\tUPTIME")
	nowUnix := time.Now().Unix()
	for _, wk := range st.Workers {
		state := wk.State
		switch state {
		case "running":
			state = "运行中"
		case "starting":
			state = "启动中"
		case "stopping":
			state = "停止中"
		}
		fmt.Fprintf(w, "%s\t%d\t%d\t%s\t%d\t%d\t%s\n", wk.Role, wk.Index, wk.PID, state, wk.Generation, wk.AcceptLoops,
			formatDuration(time.Duration(nowUnix-wk.StartedAt)*time.Second))
	}
	_ = w.Flush()
	return 0
}

// ---------- route:list ----------

func cmdRouteList(opts Options) int {
	sc, cfg, err := cliServerConfig(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败:", err)
		return 1
	}
	_ = sc
	SetConfig(cfg)
	app, _, err := buildApp(opts, cfg, opts.BasePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "加载应用失败:", err)
		return 1
	}
	routes := append([]*Route(nil), app.Router().Routes()...)
	sort.SliceStable(routes, func(i, j int) bool {
		if routes[i].Path != routes[j].Path {
			return routes[i].Path < routes[j].Path
		}
		return routes[i].Method < routes[j].Method
	})
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "METHOD\tPATH\tNAME\tMIDDLEWARES\tHANDLER")
	for _, rt := range routes {
		name := rt.RouteName
		if name == "" {
			name = "-"
		}
		mws := "-"
		if len(rt.middlewares) > 0 {
			mws = itoa(len(rt.middlewares)) + " 个"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", rt.Method, rt.Path, name, mws, rt.HandlerName())
	}
	_ = w.Flush()
	fmt.Printf("\n共 %d 条路由\n", len(routes))
	return 0
}

// ---------- make:* 脚手架 ----------

func camelName(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '_' || r == '-' || r == '/' || r == '\\' || r == ' '
	})
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	out := b.String()
	if out == "" {
		out = "New"
	}
	return out
}

func cmdMakeController(opts Options, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: make:controller <Name>")
		return 2
	}
	name := camelName(args[len(args)-1])
	if !strings.HasSuffix(name, "Controller") {
		name += "Controller"
	}
	dir := filepath.Join(opts.BasePath, "app", "controller")
	path := filepath.Join(dir, name+".go")
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(os.Stderr, "文件已存在: %s\n", path)
		return 1
	}
	_ = os.MkdirAll(dir, 0o755)
	content := fmt.Sprintf(`package controller

import "github.com/momochong0/webmango/go/webman"

// %s 由 make:controller 生成。
type %s struct{}

// Index 示例方法：GET 请求返回 JSON。
func (h *%s) Index(c *webman.Context) error {
	return c.JSON(200, webman.M{"code": 0, "message": "ok"})
}

var _ = webman.M{}
`, name, name, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "写入失败:", err)
		return 1
	}
	fmt.Println("已创建控制器:", path)
	return 0
}

func cmdMakeMiddleware(opts Options, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: make:middleware <Name>")
		return 2
	}
	name := camelName(args[len(args)-1])
	dir := filepath.Join(opts.BasePath, "app", "middleware")
	path := filepath.Join(dir, strings.ToLower(name[:1])+name[1:]+".go")
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(os.Stderr, "文件已存在: %s\n", path)
		return 1
	}
	_ = os.MkdirAll(dir, 0o755)
	content := fmt.Sprintf(`package middleware

import "github.com/momochong0/webmango/go/webman"

// %s 由 make:middleware 生成：在 Setup 中通过 webman.RegisterMiddleware("%s", middleware.%s()) 注册别名。
func %s() webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			// 请求进入阶段
			err := next(c)
			// 响应返回阶段（洋葱模型：可在此修改 c.Status / c.WithHeader）
			return err
		}
	}
}
`, name, name, name, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "写入失败:", err)
		return 1
	}
	fmt.Println("已创建中间件:", path)
	return 0
}

// ---------- 插件管理 CLI ----------

// cliRuntimeDir 按与 buildApp 相同的规则解析运行时目录。
func cliRuntimeDir(opts Options) (string, *Config, error) {
	_, cfg, err := cliServerConfig(opts)
	if err != nil {
		return "", nil, err
	}
	base := resolveBase(opts.BasePath)
	return absPath(base, cfg.String("app.runtime_path", "runtime")), cfg, nil
}

func cmdPluginList(opts Options) int {
	sc, cfg, err := cliServerConfig(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败:", err)
		return 1
	}
	_ = sc
	SetConfig(cfg)
	app, _, err := buildApp(opts, cfg, resolveBase(opts.BasePath))
	if err != nil {
		fmt.Fprintln(os.Stderr, "加载应用失败:", err)
		return 1
	}
	infos := app.Plugins()
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tVERSION\tPRIORITY\tENABLED\tINSTALLED\tTAGS\tTITLE")
	enabled := 0
	for _, info := range infos {
		pri := info.Priority
		if pri == 0 {
			pri = 10
		}
		on, inst := "no", "no"
		if info.Enabled {
			on = "yes"
			enabled++
		}
		if info.Installed {
			inst = "yes"
		}
		ver := info.Version
		if ver == "" {
			ver = "-"
		}
		tags := "-"
		if len(info.Tags) > 0 {
			tags = strings.Join(info.Tags, ",")
		}
		title := info.Title
		if title == "" {
			title = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", info.Name, ver, pri, on, inst, tags, title)
	}
	_ = w.Flush()
	fmt.Printf("\n共 %d 个插件，已启用 %d 个；可用 plugin:disable/enable/install/uninstall <name> 管理，修改后需 reload 或 restart 生效\n", len(infos), enabled)
	return 0
}

func cmdPluginToggle(opts Options, args []string, enable bool) int {
	verb, cmd := "启用", "plugin:enable"
	if !enable {
		verb, cmd = "禁用", "plugin:disable"
	}
	if len(args) == 0 {
		fmt.Fprintf(os.Stderr, "用法: %s <name>\n", cmd)
		return 2
	}
	name := args[0]
	if _, ok := LookupPlugin(name); !ok {
		fmt.Fprintf(os.Stderr, "未注册的插件: %s\n", name)
		return 1
	}
	rtDir, _, err := cliRuntimeDir(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败:", err)
		return 1
	}
	st, err := LoadPluginState(rtDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	rec := touchPluginRecord(st, name)
	rec.Enabled = enable
	if err := SavePluginState(rtDir, st); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("插件 %s 已%s（reload 或 restart 后生效）\n", name, verb)
	return 0
}

func cmdPluginInstall(opts Options, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: plugin:install <name>")
		return 2
	}
	name := args[0]
	p, ok := LookupPlugin(name)
	if !ok {
		fmt.Fprintf(os.Stderr, "未注册的插件: %s\n", name)
		return 1
	}
	rtDir, cfg, err := cliRuntimeDir(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败:", err)
		return 1
	}
	st, err := LoadPluginState(rtDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var prev *PluginRecord
	if old := st.Plugins[name]; old != nil {
		cp := *old
		prev = &cp
	}
	rollback := func() {
		if prev == nil {
			delete(st.Plugins, name)
		} else {
			cp := *prev
			st.Plugins[name] = &cp
		}
		_ = SavePluginState(rtDir, st)
	}
	// 先在启用状态下构建应用，使插件 Init 生效后再执行 Install
	rec := touchPluginRecord(st, name)
	rec.Enabled = true
	if err := SavePluginState(rtDir, st); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	SetConfig(cfg)
	app, _, err := buildApp(opts, cfg, resolveBase(opts.BasePath))
	if err != nil {
		rollback()
		fmt.Fprintln(os.Stderr, "加载插件失败:", err)
		return 1
	}
	if p.Install != nil {
		if err := p.Install(app); err != nil {
			rollback()
			fmt.Fprintln(os.Stderr, "安装失败:", err)
			return 1
		}
	}
	saved, err := LoadPluginState(rtDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	rec = touchPluginRecord(saved, name)
	rec.Enabled = true
	rec.Installed = true
	rec.Version = p.Version
	rec.InstalledAt = pluginInstalledStamp()
	if err := SavePluginState(rtDir, saved); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("插件 %s v%s 安装完成并已启用（reload 或 restart 后生效）\n", name, p.Version)
	return 0
}

func cmdPluginUninstall(opts Options, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: plugin:uninstall <name>")
		return 2
	}
	name := args[0]
	p, ok := LookupPlugin(name)
	if !ok {
		fmt.Fprintf(os.Stderr, "未注册的插件: %s\n", name)
		return 1
	}
	rtDir, cfg, err := cliRuntimeDir(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败:", err)
		return 1
	}
	st, err := LoadPluginState(rtDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	rec := st.Plugins[name]
	if rec == nil || !rec.Installed {
		fmt.Fprintf(os.Stderr, "插件 %s 尚未安装\n", name)
		return 1
	}
	if p.Uninstall != nil {
		prev := *rec
		restore := func() {
			cp := prev
			st.Plugins[name] = &cp
			_ = SavePluginState(rtDir, st)
		}
		rec.Enabled = true
		if err := SavePluginState(rtDir, st); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		SetConfig(cfg)
		app, _, err := buildApp(opts, cfg, resolveBase(opts.BasePath))
		if err != nil {
			restore()
			fmt.Fprintln(os.Stderr, "加载插件失败:", err)
			return 1
		}
		if err := p.Uninstall(app); err != nil {
			restore()
			fmt.Fprintln(os.Stderr, "卸载失败:", err)
			return 1
		}
	}
	saved, err := LoadPluginState(rtDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	delete(saved.Plugins, name)
	if err := SavePluginState(rtDir, saved); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("插件 %s 已卸载（reload 或 restart 后生效）\n", name)
	return 0
}

func validPluginName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func cmdMakePlugin(opts Options, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: make:plugin <name>")
		return 2
	}
	name := strings.ToLower(strings.TrimSpace(args[len(args)-1]))
	if !validPluginName(name) {
		fmt.Fprintln(os.Stderr, "插件名只能包含小写字母、数字、- 和 _")
		return 2
	}
	dir := filepath.Join(opts.BasePath, "plugin", name)
	path := filepath.Join(dir, "plugin.go")
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(os.Stderr, "文件已存在: %s\n", path)
		return 1
	}
	pkg := strings.ReplaceAll(name, "-", "")
	if pkg[0] >= '0' && pkg[0] <= '9' {
		pkg = "p" + pkg
	}
	title := camelName(name)
	_ = os.MkdirAll(dir, 0o755)
	content := fmt.Sprintf(`// Package %s 是 make:plugin 生成的插件骨架。
// 在 main.go 中匿名导入本包（_ "模块路径/plugin/%s"），
// 并在 config/app.yaml 的 app.plugins 中加入 "%s"（或 '*'）即可启用。
package %s

import (
	"fmt"
	"net/http"

	"github.com/momochong0/webmango/go/webman"
)

func init() { webman.RegisterPlugin(New()) }

// New 创建插件 %s。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        "%s",
		Title:       "%s",
		Version:     "0.1.0",
		Description: "%s 插件（由 make:plugin 生成）",
		Tags:        []string{"demo"},
		Defaults: webman.M{
			"greeting": "hello",
		},
		Init: func(a *webman.App) error {
			// 示例过滤器：a.Hooks().ApplyFilters("demo.greeting", "hi")
			a.Hooks().AddFilter("demo.greeting", func(v any, args ...any) any {
				return fmt.Sprint(v) + " from %s"
			})
			a.Router().GET("/api/plugins/%s/ping", func(c *webman.Context) error {
				return c.JSON(http.StatusOK, webman.M{
					"code":    0,
					"message": "ok",
					"data": webman.M{
						"plugin":   "%s",
						"greeting": c.App().PluginString("%s", "greeting", "hello"),
					},
				})
			})
			return nil
		},
	}
}
`, pkg, name, name, pkg, title, name, title, title, name, name, name, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "写入失败:", err)
		return 1
	}
	fmt.Println("已创建插件:", path)
	fmt.Printf("下一步：在 main.go 匿名导入本包，并在 config/app.yaml 的 plugins 中加入 %q\n", name)
	return 0
}

var _ = json.Marshal
