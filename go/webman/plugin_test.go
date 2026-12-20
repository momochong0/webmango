package webman

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withTestPlugins 临时替换全局插件注册表，测试结束后恢复。
func withTestPlugins(t *testing.T, ps ...*Plugin) {
	t.Helper()
	pluginMu.Lock()
	saved := append([]*Plugin(nil), plugins...)
	plugins = nil
	pluginMu.Unlock()
	t.Cleanup(func() {
		pluginMu.Lock()
		plugins = saved
		pluginMu.Unlock()
	})
	for _, p := range ps {
		RegisterPlugin(p)
	}
}

// buildTestAppWithFiles 写入配置与额外文件后构建应用。
func buildTestAppWithFiles(t *testing.T, extraConfig map[string]string, files map[string]string) (*App, string, error) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range defaultTestConfig {
		writeTestFile(t, filepath.Join(dir, "config", name), content)
	}
	for name, content := range extraConfig {
		writeTestFile(t, filepath.Join(dir, "config", name), content)
	}
	for name, content := range files {
		writeTestFile(t, filepath.Join(dir, name), content)
	}
	cfg, err := LoadConfig(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	app, _, err := buildApp(Options{Name: "test", Version: "0.0.1", BasePath: dir}, cfg, dir)
	if err == nil {
		t.Cleanup(func() { _ = app.logger.Close() })
	}
	return app, dir, err
}

func TestPluginStatePrecedenceAndSettings(t *testing.T) {
	var inited []string
	withTestPlugins(t,
		&Plugin{
			Name: "alpha", Version: "1.2.3", Title: "Alpha", Tags: []string{"seo", "demo"},
			Defaults: map[string]any{"a": "default", "b": "default", "nested": map[string]any{"k": "v"}},
			Init: func(a *App) error {
				inited = append(inited, "alpha")
				// Init 阶段即可读取合并后的设置
				if got := a.PluginString("alpha", "a", ""); got != "from-yaml" {
					t.Errorf("Init 中读取设置错误: %q", got)
				}
				return nil
			},
		},
		&Plugin{
			Name: "beta", Version: "0.1.0",
			Defaults: map[string]any{"x": "default"},
			Init: func(a *App) error {
				inited = append(inited, "beta")
				return nil
			},
		},
	)

	app, _, err := buildTestAppWithFiles(t,
		map[string]string{
			"app.yaml":     "name: test\ndebug: true\nruntime_path: runtime\nplugins:\n  - '*'\n",
			"plugins.yaml": "alpha:\n  a: from-yaml\n  b: from-yaml\nbeta:\n  x: from-yaml\n",
		},
		map[string]string{
			// 运行期状态：禁用 beta，并覆盖 alpha 的 b
			"runtime/plugins.json": `{"plugins":{"alpha":{"enabled":true,"installed":true,"version":"1.2.3","settings":{"b":"from-runtime"}},"beta":{"enabled":false}}}`,
		})
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	if strings.Join(inited, ",") != "alpha" {
		t.Fatalf("启用列表错误: %v", inited)
	}
	// 设置优先级：Defaults < config/plugins.yaml < runtime/plugins.json
	if got := app.PluginString("alpha", "a", ""); got != "from-yaml" {
		t.Fatalf("a = %q", got)
	}
	if got := app.PluginString("alpha", "b", ""); got != "from-runtime" {
		t.Fatalf("b = %q", got)
	}
	if got := app.PluginInt("alpha", "missing", 7); got != 7 {
		t.Fatalf("missing int = %d", got)
	}
	if !app.PluginBool("alpha", "missing", true) {
		t.Fatalf("missing bool 默认值错误")
	}
	// 设置副本隔离：外部修改不影响插件内部
	s := app.PluginSettings("alpha")
	s["nested"].(map[string]any)["k"] = "mutated"
	if got := app.PluginSettings("alpha")["nested"].(map[string]any)["k"]; got != "v" {
		t.Fatalf("PluginSettings 未返回深拷贝: %v", got)
	}
	if !app.IsPluginEnabled("alpha") || app.IsPluginEnabled("beta") {
		t.Fatalf("启用状态错误: alpha=%v beta=%v", app.IsPluginEnabled("alpha"), app.IsPluginEnabled("beta"))
	}
	infos := app.Plugins()
	if len(infos) != 2 || infos[0].Name != "alpha" || !infos[0].Installed || infos[1].Reason != "disabled" {
		t.Fatalf("Plugins 快照错误: %+v", infos)
	}
}

func TestPluginPriorityOrderAndDependency(t *testing.T) {
	var order []string
	mk := func(name string, pri int, requires ...string) *Plugin {
		return &Plugin{
			Name: name, Priority: pri, Requires: requires,
			Init: func(a *App) error { order = append(order, name); return nil },
		}
	}
	withTestPlugins(t,
		mk("z-late", 0), // 默认优先级 10
		mk("a-late", 0),
		mk("early", 1),
		mk("mid", 5),
	)
	app, _, err := buildTestAppWithFiles(t, map[string]string{
		"app.yaml": "name: test\ndebug: true\nruntime_path: runtime\n",
	}, nil)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	// priority 升序，同优先级按名称排序
	if got := strings.Join(order, ","); got != "early,mid,a-late,z-late" {
		t.Fatalf("加载顺序 = %s", got)
	}
	if app.Plugins()[0].Priority != 1 {
		t.Fatalf("快照顺序错误")
	}

	// 依赖未启用 → 启动失败并给出明确原因
	order = nil
	withTestPlugins(t, mk("base", 1), mk("child", 2, "base"))
	_, _, err = buildTestAppWithFiles(t, map[string]string{
		"app.yaml": "name: test\ndebug: true\nruntime_path: runtime\nplugins:\n  - child\n",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "base") {
		t.Fatalf("缺少依赖应失败: %v", err)
	}

	// 依赖已启用 → 正常加载
	order = nil
	_, _, err = buildTestAppWithFiles(t, map[string]string{
		"app.yaml": "name: test\ndebug: true\nruntime_path: runtime\nplugins:\n  - '*'\n",
	}, nil)
	if err != nil {
		t.Fatalf("依赖满足时不应失败: %v", err)
	}
	if strings.Join(order, ",") != "base,child" {
		t.Fatalf("依赖顺序错误: %v", order)
	}
}

func TestPluginHooksIntegrationAndIsolation(t *testing.T) {
	withTestPlugins(t, &Plugin{
		Name: "hooked",
		Init: func(a *App) error {
			a.Hooks().AddAction("demo.action", func(args ...any) {
				if len(args) == 1 {
					if s, ok := args[0].(*[]string); ok {
						*s = append(*s, "plugin-action")
					}
				}
			})
			a.Hooks().AddFilter("demo.value", func(v any, args ...any) any {
				return v.(int) + 1
			}, 5)
			a.Router().GET("/api/hooked", func(c *Context) error {
				v := c.App().Hooks().ApplyFilters("demo.value", 41)
				return c.JSON(http.StatusOK, M{"value": v})
			})
			return nil
		},
	})
	app, _, err := buildTestAppWithFiles(t, map[string]string{
		"app.yaml": "name: test\ndebug: true\nruntime_path: runtime\n",
	}, nil)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	// 应用侧注册的过滤器优先级更高（后执行）
	app.Hooks().AddFilter("demo.value", func(v any, args ...any) any { return v.(int) * 2 })
	var log []string
	app.Hooks().DoAction("demo.action", &log)
	if len(log) != 1 || log[0] != "plugin-action" {
		t.Fatalf("动作未执行: %v", log)
	}
	if got := app.Hooks().ApplyFilters("demo.value", 41); got != 84 {
		t.Fatalf("过滤器链结果: %v", got)
	}
	rec := doRequest(app, "GET", "/api/hooked", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "84") {
		t.Fatalf("插件路由响应: %d %s", rec.Code, rec.Body.String())
	}
	// 另一个 App 的 Hooks 相互隔离
	other := NewApp(NewRouter(), nil, nil)
	if other.Hooks().HasAction("demo.action") || other.Hooks().ApplyFilters("demo.value", 1) != 1 {
		t.Fatalf("不同 App 的 Hooks 应互相隔离")
	}
}

func TestPluginCLIToggleInstallUninstall(t *testing.T) {
	var events []string
	withTestPlugins(t, &Plugin{
		Name: "cli-demo", Version: "2.0.0",
		Init:      func(a *App) error { events = append(events, "init"); return nil },
		Install:   func(a *App) error { events = append(events, "install"); return nil },
		Uninstall: func(a *App) error { events = append(events, "uninstall"); return nil },
	})

	dir := t.TempDir()
	for name, content := range defaultTestConfig {
		writeTestFile(t, filepath.Join(dir, "config", name), content)
	}
	writeTestFile(t, filepath.Join(dir, "config", "app.yaml"), "name: test\ndebug: true\nruntime_path: runtime\nplugins:\n  - '*'\n")
	opts := Options{Name: "test", Version: "1.0.0", BasePath: dir}

	// 禁用 → 写入 runtime/plugins.json
	if code := cmdPluginToggle(opts, []string{"cli-demo"}, false); code != 0 {
		t.Fatalf("disable exit=%d", code)
	}
	st, err := LoadPluginState(filepath.Join(dir, "runtime"))
	if err != nil {
		t.Fatalf("LoadPluginState: %v", err)
	}
	if rec := st.Plugins["cli-demo"]; rec == nil || rec.Enabled {
		t.Fatalf("禁用状态未写入: %+v", st.Plugins)
	}
	cfg, _ := LoadConfig(filepath.Join(dir, "config"))
	app, _, err := buildApp(opts, cfg, dir)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	if app.IsPluginEnabled("cli-demo") || len(events) != 0 {
		t.Fatalf("禁用后不应 Init: enabled=%v events=%v", app.IsPluginEnabled("cli-demo"), events)
	}
	_ = app.logger.Close()

	// 启用并安装：Install 执行且记录版本/安装时间
	events = nil
	if code := cmdPluginInstall(opts, []string{"cli-demo"}); code != 0 {
		t.Fatalf("install exit=%d", code)
	}
	if strings.Join(events, ",") != "init,install" {
		t.Fatalf("安装流程事件 = %v", events)
	}
	st, _ = LoadPluginState(filepath.Join(dir, "runtime"))
	rec := st.Plugins["cli-demo"]
	if rec == nil || !rec.Enabled || !rec.Installed || rec.Version != "2.0.0" || rec.InstalledAt == "" {
		t.Fatalf("安装记录异常: %+v", rec)
	}

	// 卸载：Uninstall 执行并移除记录
	events = nil
	if code := cmdPluginUninstall(opts, []string{"cli-demo"}); code != 0 {
		t.Fatalf("uninstall exit=%d", code)
	}
	if strings.Join(events, ",") != "init,uninstall" {
		t.Fatalf("卸载流程事件 = %v", events)
	}
	st, _ = LoadPluginState(filepath.Join(dir, "runtime"))
	if _, ok := st.Plugins["cli-demo"]; ok {
		t.Fatalf("卸载后状态记录应被移除")
	}

	// 未知插件/参数错误
	if code := cmdPluginToggle(opts, []string{"not-exist"}, true); code != 1 {
		t.Fatalf("未知插件应返回 1: %d", code)
	}
	if code := cmdPluginToggle(opts, nil, true); code != 2 {
		t.Fatalf("缺少参数应返回 2: %d", code)
	}
	if code := cmdPluginUninstall(opts, []string{"cli-demo"}); code != 1 {
		t.Fatalf("未安装插件卸载应返回 1: %d", code)
	}
}

func TestPluginInstallRollbackOnError(t *testing.T) {
	withTestPlugins(t, &Plugin{
		Name: "broken-install", Version: "1.0.0",
		Init:      func(a *App) error { return nil },
		Install:   func(a *App) error { return os.ErrInvalid },
		Uninstall: func(a *App) error { return nil },
	})
	dir := t.TempDir()
	for name, content := range defaultTestConfig {
		writeTestFile(t, filepath.Join(dir, "config", name), content)
	}
	writeTestFile(t, filepath.Join(dir, "config", "app.yaml"), "name: test\ndebug: true\nruntime_path: runtime\n")
	opts := Options{Name: "test", Version: "1.0.0", BasePath: dir}
	if code := cmdPluginInstall(opts, []string{"broken-install"}); code != 1 {
		t.Fatalf("Install 失败应返回 1: %d", code)
	}
	st, err := LoadPluginState(filepath.Join(dir, "runtime"))
	if err != nil {
		t.Fatalf("LoadPluginState: %v", err)
	}
	if _, ok := st.Plugins["broken-install"]; ok {
		t.Fatalf("安装失败后应回滚状态: %+v", st.Plugins)
	}
}
