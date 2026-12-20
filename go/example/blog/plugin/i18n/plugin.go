// Package i18n 是多语言插件：按 ?lang= / Cookie / Accept-Language 协商当前语言，
// 设置 Content-Language 响应头，提供消息目录（内置设置 + <lang_dir>/<locale>.json 文件）与 /api/i18n 接口。
//
// 合并的代表插件能力：Polylang（语言协商与 Cookie）、Spatie laravel-translatable（消息目录）、
// DoraCMS localeDetector 中间件、YznCMS 多语言。
package i18n

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "i18n"

func init() { webman.RegisterPlugin(New()) }

// New 创建多语言插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "多语言",
		Version:     "1.0.0",
		Description: "按查询参数/Cookie/Accept-Language 协商语言，提供消息目录与 /api/i18n 接口",
		Author:      "webmango",
		Tags:        []string{"i18n", "locale", "translation"},
		Priority:    4, // 位于 cache(5) 外层：缓存命中的响应也能得到正确的 Content-Language
		Defaults: webman.M{
			"default_locale":    "zh-CN",
			"supported_locales": []any{"zh-CN", "en"},
			"cookie":            "locale",
			"lang_dir":          "lang",
			"messages": webman.M{
				"zh-CN": webman.M{"greeting": "你好", "farewell": "再见"},
				"en":    webman.M{"greeting": "Hello", "farewell": "Goodbye"},
			},
		},
		Init: initPlugin,
	}
}

// Manager 持有语言配置与消息目录。
type Manager struct {
	mu            sync.RWMutex
	defaultLocale string
	supported     []string
	cookie        string
	messages      map[string]map[string]string
}

func newManager(a *webman.App) *Manager {
	m := &Manager{
		defaultLocale: strings.TrimSpace(a.PluginString(Name, "default_locale", "zh-CN")),
		supported:     webman.SliceStrings(mustSetting(a, "supported_locales")),
		cookie:        strings.TrimSpace(a.PluginString(Name, "cookie", "locale")),
		messages:      make(map[string]map[string]string),
	}
	if m.defaultLocale == "" {
		m.defaultLocale = "zh-CN"
	}
	if m.cookie == "" {
		m.cookie = "locale"
	}
	if len(m.supported) == 0 {
		m.supported = []string{m.defaultLocale}
	}
	// 1) 插件设置中的 messages
	if raw, ok := a.PluginSetting(Name, "messages"); ok {
		for locale, v := range webman.MapSetting(raw) {
			for k, text := range webman.MapSetting(v) {
				m.setMessage(locale, k, fmt.Sprint(text))
			}
		}
	}
	// 2) <lang_dir>/<locale>.json 文件（覆盖设置中的同名键）
	dir := a.PluginString(Name, "lang_dir", "lang")
	if dir != "" {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(a.RootDir(), dir)
		}
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
					continue
				}
				raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
				if err != nil {
					continue
				}
				var msgs map[string]string
				if json.Unmarshal(raw, &msgs) != nil {
					continue
				}
				locale := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
				for k, text := range msgs {
					m.setMessage(locale, k, text)
				}
			}
		}
	}
	return m
}

func mustSetting(a *webman.App, key string) any {
	v, _ := a.PluginSetting(Name, key)
	return v
}

func (m *Manager) setMessage(locale, key, text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.messages[locale] == nil {
		m.messages[locale] = make(map[string]string)
	}
	m.messages[locale][key] = text
}

// DefaultLocale 返回默认语言。
func (m *Manager) DefaultLocale() string { return m.defaultLocale }

// Supported 返回支持的语言列表（副本）。
func (m *Manager) Supported() []string { return append([]string(nil), m.supported...) }

// SetMessage 在运行期追加/覆盖一条翻译（并发安全）。
func (m *Manager) SetMessage(locale, key, text string) { m.setMessage(locale, key, text) }

// resolveLocale 把任意语言标记解析为受支持的语言（大小写、下划线与主语言前缀兼容）。
func (m *Manager) resolveLocale(raw string) string {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "_", "-"))
	if raw == "" {
		return ""
	}
	low := strings.ToLower(raw)
	for _, s := range m.supported {
		if strings.ToLower(s) == low {
			return s
		}
	}
	primary := strings.SplitN(low, "-", 2)[0]
	for _, s := range m.supported {
		sl := strings.ToLower(s)
		sPrimary := strings.SplitN(sl, "-", 2)[0]
		if strings.HasPrefix(sl, low+"-") || strings.HasPrefix(low, sl+"-") || sPrimary == primary {
			return s
		}
	}
	return ""
}

func (m *Manager) fromAcceptLanguage(header string) string {
	if strings.TrimSpace(header) == "" {
		return ""
	}
	type pref struct {
		tag string
		q   float64
		idx int
	}
	var prefs []pref
	for i, part := range strings.Split(header, ",") {
		bits := strings.Split(strings.TrimSpace(part), ";")
		tag := strings.TrimSpace(bits[0])
		if tag == "" {
			continue
		}
		q := 1.0
		for _, b := range bits[1:] {
			b = strings.TrimSpace(b)
			if strings.HasPrefix(strings.ToLower(b), "q=") {
				if v, err := strconv.ParseFloat(strings.TrimSpace(b[2:]), 64); err == nil {
					q = v
				}
			}
		}
		prefs = append(prefs, pref{tag: tag, q: q, idx: i})
	}
	sort.SliceStable(prefs, func(i, j int) bool {
		if prefs[i].q != prefs[j].q {
			return prefs[i].q > prefs[j].q
		}
		return prefs[i].idx < prefs[j].idx
	})
	for _, p := range prefs {
		if p.tag == "*" {
			continue
		}
		if loc := m.resolveLocale(p.tag); loc != "" {
			return loc
		}
	}
	return ""
}

// T 查找翻译：当前语言缺失时回退到默认语言，仍缺失返回 key 本身。
func (m *Manager) T(locale, key string) string {
	if locale == "" {
		locale = m.defaultLocale
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if text, ok := m.messages[locale][key]; ok {
		return text
	}
	if text, ok := m.messages[m.defaultLocale][key]; ok {
		return text
	}
	return key
}

// Catalog 返回某语言的语言包（含默认语言回退后的完整视图）。
func (m *Manager) Catalog(locale string) map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]string, len(m.messages[m.defaultLocale])+len(m.messages[locale]))
	for k, v := range m.messages[m.defaultLocale] {
		out[k] = v
	}
	for k, v := range m.messages[locale] {
		out[k] = v
	}
	return out
}

func (m *Manager) localeFromRequest(c *webman.Context) (locale string, fromQuery bool) {
	if q := strings.TrimSpace(c.Query("lang")); q != "" {
		if loc := m.resolveLocale(q); loc != "" {
			return loc, true
		}
	}
	if ck := c.Cookie(m.cookie); ck != "" {
		if loc := m.resolveLocale(ck); loc != "" {
			return loc, false
		}
	}
	if loc := m.fromAcceptLanguage(c.Header("Accept-Language")); loc != "" {
		return loc, false
	}
	return m.defaultLocale, false
}

func (m *Manager) middleware() webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			locale, fromQuery := m.localeFromRequest(c)
			if fromQuery {
				c.SetCookie(&http.Cookie{Name: m.cookie, Value: locale, Path: "/", MaxAge: 86400 * 365, HttpOnly: false, SameSite: http.SameSiteLaxMode})
			}
			c.Set("i18n.locale", locale)
			c.WithHeader("Content-Language", locale)
			return next(c)
		}
	}
}

func initPlugin(a *webman.App) error {
	m := newManager(a)
	webman.Set(m) // 支持 webman.Resolve[*i18n.Manager]()
	a.Container().Instance("plugin."+Name, m)

	a.Router().Use(m.middleware())
	a.Router().GET("/api/i18n/locales", func(c *webman.Context) error {
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data":    webman.M{"default": m.DefaultLocale(), "supported": m.Supported()},
		})
	}).Name("i18n.locales")
	a.Router().GET("/api/i18n/messages/{locale}", func(c *webman.Context) error {
		loc := m.resolveLocale(c.Param("locale"))
		if loc == "" || !contains(m.supported, loc) {
			return webman.NotFound("不支持的语言: " + c.Param("locale"))
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data":    webman.M{"locale": loc, "messages": m.Catalog(loc)},
		})
	}).Name("i18n.messages")
	a.Router().GET("/api/i18n/translate", func(c *webman.Context) error {
		key := strings.TrimSpace(c.Query("key"))
		if key == "" {
			return webman.BadRequest("缺少参数 key")
		}
		loc, _ := c.Get("i18n.locale").(string)
		if q := strings.TrimSpace(c.Query("lang")); q != "" {
			if l := m.resolveLocale(q); l != "" {
				loc = l
			}
		}
		if loc == "" {
			loc = m.DefaultLocale()
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data":    webman.M{"key": key, "locale": loc, "text": m.T(loc, key)},
		})
	}).Name("i18n.translate")
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Translate 在当前请求的上下文中翻译 key；args 非空时按 fmt.Sprintf 格式化。
// 例如 Translate(c, "greeting")；找不到翻译时返回 key。
func Translate(c *webman.Context, key string, args ...any) string {
	if c == nil {
		return key
	}
	manager, err := c.Container().Get("plugin." + Name)
	if err != nil {
		return key
	}
	m, ok := manager.(*Manager)
	if !ok {
		return key
	}
	loc, _ := c.Get("i18n.locale").(string)
	text := m.T(loc, key)
	if len(args) > 0 {
		return fmt.Sprintf(text, args...)
	}
	return text
}
