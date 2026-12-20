package webman

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Plugin 描述一个应用插件（对应 webman 的 plugin 目录 / 应用插件，并借鉴
// WordPress 的插件清单与 Halo 的插件设置模型）。
//
// 插件通过 init() 调用 RegisterPlugin 注册，由 worker 启动时的 buildApp 按
// 「runtime/plugins.json 状态 > config/app.yaml 的 app.plugins 白名单 > 全部启用」
// 的优先级决定是否加载，依赖 checks 通过后按 Priority 升序执行 Init。
//
// 插件的能力全部来自宿主提供的扩展点：
//   - a.Router()            注册路由、路由级中间件、全局中间件（a.Router().Use）
//   - a.Hooks()             Action / Filter 钩子（WordPress 风格扩展点）
//   - a.Events()            进程内事件总线
//   - a.Container()         注册 / 解析服务
//   - a.PluginSettings(...) 读取插件设置（Defaults < config/plugins.yaml < runtime/plugins.json）
type Plugin struct {
	Name        string   // 唯一标识，例如 "seo"
	Title       string   // 展示名称，例如 "SEO 工具箱"
	Version     string   // 插件版本号（语义化版本）
	Description string   // 一句话描述
	Author      string   // 作者
	Homepage    string   // 主页 / 仓库地址
	Tags        []string // 分类标签，便于插件市场检索
	Priority    int      // 加载顺序：数值越小越先加载（默认 10）

	Requires []string       // 依赖的其他插件名（依赖必须处于启用状态）
	Defaults map[string]any // 默认设置（只读，运行期会被合并与拷贝）

	Init      func(a *App) error // 插件启用时调用：注册路由、钩子、中间件、服务等
	Install   func(a *App) error // 安装时调用一次（可选）：初始化数据等
	Uninstall func(a *App) error // 卸载时调用一次（可选）：清理数据等
}

var (
	pluginMu sync.RWMutex
	plugins  []*Plugin
)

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

// LookupPlugin 按名称查找已注册插件。
func LookupPlugin(name string) (*Plugin, bool) {
	pluginMu.RLock()
	defer pluginMu.RUnlock()
	for _, p := range plugins {
		if p.Name == name {
			return p, true
		}
	}
	return nil, false
}

// AddPluginRoutes 是插件注册路由的便捷方法。
func (a *App) AddPluginRoutes(fn func(r *Router)) { fn(a.router) }

// ---------- 持久化状态 ----------

// PluginRecord 是某个插件在 runtime/plugins.json 中的持久化记录。
type PluginRecord struct {
	Enabled     bool           `json:"enabled"`
	Installed   bool           `json:"installed,omitempty"`
	Version     string         `json:"version,omitempty"`
	InstalledAt string         `json:"installed_at,omitempty"`
	Settings    map[string]any `json:"settings,omitempty"`
}

// PluginState 是插件状态文件（每个应用一份，跨 worker 共享；修改后需 reload/restart 生效）。
type PluginState struct {
	Plugins map[string]*PluginRecord `json:"plugins"`
}

func newPluginState() *PluginState {
	return &PluginState{Plugins: make(map[string]*PluginRecord)}
}

func pluginStateFile(rtDir string) string {
	return filepath.Join(rtDir, "plugins.json")
}

// LoadPluginState 读取运行时目录下的 plugins.json；文件不存在时返回空状态。
func LoadPluginState(rtDir string) (*PluginState, error) {
	st := newPluginState()
	path := pluginStateFile(rtDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return nil, fmt.Errorf("读取插件状态 %s 失败: %w", path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return st, nil
	}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("解析插件状态 %s 失败: %w", path, err)
	}
	if st.Plugins == nil {
		st.Plugins = make(map[string]*PluginRecord)
	}
	return st, nil
}

// SavePluginState 原子写入 runtime/plugins.json。
func SavePluginState(rtDir string, st *PluginState) error {
	if st == nil {
		return errors.New("webman: 插件状态不能为空")
	}
	if st.Plugins == nil {
		st.Plugins = make(map[string]*PluginRecord)
	}
	if err := os.MkdirAll(rtDir, 0o755); err != nil {
		return fmt.Errorf("创建运行时目录 %s 失败: %w", rtDir, err)
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("编码插件状态失败: %w", err)
	}
	raw = append(raw, '\n')
	path := pluginStateFile(rtDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return fmt.Errorf("写入插件状态 %s 失败: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换插件状态 %s 失败: %w", path, err)
	}
	return nil
}

// ---------- 应用内的插件视图 ----------

// PluginInfo 是插件在某个 App 内的运行时快照（供 CLI 与诊断接口展示）。
type PluginInfo struct {
	Plugin
	Enabled   bool
	Installed bool
	Settings  map[string]any
	Reason    string // 未加载原因（disabled / dependency 等），已加载时为空
}

// Plugins 返回当前 App 的全部已注册插件快照（按加载顺序）。
func (a *App) Plugins() []*PluginInfo {
	if a == nil {
		return nil
	}
	return append([]*PluginInfo(nil), a.pluginInfos...)
}

// Plugin 按名称查找当前 App 的插件快照。
func (a *App) Plugin(name string) (*PluginInfo, bool) {
	if a == nil {
		return nil, false
	}
	for _, info := range a.pluginInfos {
		if info.Name == name {
			return info, true
		}
	}
	return nil, false
}

// IsPluginEnabled 判断插件是否处于启用（已加载）状态。
func (a *App) IsPluginEnabled(name string) bool {
	info, ok := a.Plugin(name)
	return ok && info.Enabled && info.Reason == ""
}

// PluginSettings 返回插件生效设置（合并后的副本）：Defaults < config/plugins.yaml < runtime/plugins.json。
func (a *App) PluginSettings(name string) map[string]any {
	info, ok := a.Plugin(name)
	if !ok {
		return map[string]any{}
	}
	return clonePluginSettings(info.Settings)
}

// PluginSetting 读取单个设置项。
func (a *App) PluginSetting(name, key string) (any, bool) {
	info, ok := a.Plugin(name)
	if !ok {
		return nil, false
	}
	v, ok := info.Settings[key]
	return v, ok
}

// PluginString 读取字符串设置。
func (a *App) PluginString(name, key, def string) string {
	v, ok := a.PluginSetting(name, key)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

// PluginBool 读取布尔设置。
func (a *App) PluginBool(name, key string, def bool) bool {
	v, ok := a.PluginSetting(name, key)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(t)); err == nil {
			return b
		}
	case int:
		return t != 0
	case float64:
		return t != 0
	}
	return def
}

// PluginInt 读取整数设置（YAML 的 int 与 JSON 的 float64 均兼容）。
func (a *App) PluginInt(name, key string, def int) int {
	v, ok := a.PluginSetting(name, key)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	}
	return def
}

// SliceStrings 把设置项（[]any / []string / 单个 string）规整为 []string。
func SliceStrings(v any) []string {
	switch t := v.(type) {
	case nil:
		return nil
	case []string:
		return append([]string(nil), t...)
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if item == nil {
				continue
			}
			out = append(out, fmt.Sprint(item))
		}
		return out
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	}
	return nil
}

// MapSetting 把设置项规整为 map[string]any（YAML 嵌套映射 / webman.M）。
func MapSetting(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case M:
		return map[string]any(t)
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = val
		}
		return out
	}
	return nil
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case M:
		out := make(M, len(t))
		for k, val := range t {
			out[k] = cloneValue(val)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = cloneValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = cloneValue(val)
		}
		return out
	case []string:
		return append([]string(nil), t...)
	default:
		return v
	}
}

func clonePluginSettings(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValue(v)
	}
	return out
}

// mergePluginSettings 计算插件生效设置。
func mergePluginSettings(cfg *Config, p *Plugin, rec *PluginRecord) map[string]any {
	out := make(map[string]any, len(p.Defaults))
	for k, v := range p.Defaults {
		out[k] = cloneValue(v)
	}
	// 部署级配置：config/plugins.yaml 中与插件同名的命名空间
	if cfg != nil {
		if sec := cfg.Section("plugins." + p.Name); sec != nil {
			for k, v := range sec {
				out[k] = cloneValue(v)
			}
		}
	}
	// 运行期覆盖：runtime/plugins.json 的 settings
	if rec != nil {
		for k, v := range rec.Settings {
			out[k] = cloneValue(v)
		}
	}
	return out
}

// pluginOrder 返回按 Priority（默认 10）升序、同优先级按名称排序的插件列表。
func pluginOrder() []*Plugin {
	registered := RegisteredPlugins()
	sort.SliceStable(registered, func(i, j int) bool {
		pi, pj := registered[i].Priority, registered[j].Priority
		if pi == 0 {
			pi = 10
		}
		if pj == 0 {
			pj = 10
		}
		if pi != pj {
			return pi < pj
		}
		return registered[i].Name < registered[j].Name
	})
	return registered
}

// loadPlugins 在 buildApp 阶段决定启用列表、校验依赖并执行插件 Init。
func (a *App) loadPlugins(cfg *Config, logger *Logger) error {
	st, err := LoadPluginState(a.rtDir)
	if err != nil {
		return err
	}
	a.pluginState = st

	enabledList := cfg.Strings("app.plugins")
	hasFilter := cfg.Has("app.plugins")
	registered := pluginOrder()

	enabled := make(map[string]bool, len(registered))
	for _, p := range registered {
		if rec := st.Plugins[p.Name]; rec != nil {
			// 运行期状态文件存在记录时以其为准（plugin:enable / plugin:disable 写入）
			enabled[p.Name] = rec.Enabled
			continue
		}
		if hasFilter {
			enabled[p.Name] = containsString(enabledList, p.Name) || containsString(enabledList, "*")
			continue
		}
		enabled[p.Name] = true
	}

	infos := make([]*PluginInfo, 0, len(registered))
	for _, p := range registered {
		rec := st.Plugins[p.Name]
		info := &PluginInfo{
			Plugin:    *p,
			Enabled:   enabled[p.Name],
			Installed: rec != nil && rec.Installed,
			Settings:  mergePluginSettings(cfg, p, rec),
		}
		if !info.Enabled {
			info.Reason = "disabled"
		}
		infos = append(infos, info)
	}
	a.pluginInfos = infos

	for i, p := range registered {
		info := infos[i]
		if !info.Enabled {
			logger.Debugf("插件 %s 未启用，跳过", p.Name)
			continue
		}
		for _, dep := range p.Requires {
			if !enabled[dep] {
				return fmt.Errorf("插件 %s 依赖的插件 %s 未启用", p.Name, dep)
			}
		}
		if p.Init != nil {
			if err := p.Init(a); err != nil {
				return fmt.Errorf("插件 %s 初始化失败: %w", p.Name, err)
			}
		}
		logger.Debugf("插件已加载: %s v%s", p.Name, p.Version)
	}
	return nil
}

// touchPluginRecord 返回可写的插件记录（不存在则创建）。
func touchPluginRecord(st *PluginState, name string) *PluginRecord {
	if st.Plugins == nil {
		st.Plugins = make(map[string]*PluginRecord)
	}
	rec := st.Plugins[name]
	if rec == nil {
		rec = &PluginRecord{}
		st.Plugins[name] = rec
	}
	return rec
}

// AdminTokenValid 校验插件后台令牌：支持请求头 X-Admin-Token 或 Authorization: Bearer <token>，
// 常量时间比较；token 为空时恒为 false（未配置令牌时后台接口应保持禁用）。
func AdminTokenValid(c *Context, token string) bool {
	token = strings.TrimSpace(token)
	if token == "" || c == nil {
		return false
	}
	got := strings.TrimSpace(c.Header("X-Admin-Token"))
	if got == "" {
		auth := c.Header("Authorization")
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

// pluginInstalledStamp 返回安装时间戳。
func pluginInstalledStamp() string { return time.Now().Format(time.RFC3339) }
