// Package cache 是页面缓存插件：对指定前缀的 GET 请求做进程内 TTL 缓存，
// 并在内容变更时通过 cache.purge 动作清理缓存。
//
// 借鉴 LiteSpeed Cache / WP Super Cache（页面缓存）与 Halo plugin-cdn-cache
// （内容发布后自动刷新 CDN/缓存）的常见能力：
//   - 中间件：命中直接返回（X-Cache: HIT），未命中正常执行后缓存（X-Cache: MISS）
//   - 动作  ：DoAction("cache.purge") 清空全部缓存；业务在文章新增/删除后调用
//   - 路由  ：POST /api/cache/purge、GET /api/cache/stats（需 admin_token，默认禁用）
//   - 服务  ：*cache.Store 注册到 DI 容器，可 Resolve[*cache.Store]() 直接操作
package cache

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "cache"

func init() { webman.RegisterPlugin(New()) }

// New 创建页面缓存插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "页面缓存",
		Version:     "1.0.0",
		Description: "对指定前缀的 GET 响应做进程内 TTL 缓存，支持 cache.purge 动作与受保护的后台清理/统计接口",
		Author:      "webmango",
		Tags:        []string{"performance", "cache", "cdn"},
		Priority:    5, // 尽量靠外层：命中缓存时短路后续处理；安全头插件优先级更小，仍在最外层
		Defaults: webman.M{
			"ttl_seconds":    30,
			"max_entries":    512,
			"prefixes":       []any{"/", "/api/articles"},
			"bypass_cookies": []any{},
			"admin_token":    "",
		},
		Init: initPlugin,
	}
}

type cacheEntry struct {
	status      int
	contentType string
	body        []byte
	etag        string
	storedAt    time.Time
	expiresAt   time.Time
	order       uint64 // 写入序号：用于 max_entries 淘汰最旧条目（不受系统时间精度影响）
}

func etagFor(body []byte) string {
	sum := sha1.Sum(body)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// etagMatches 判断 If-None-Match 是否命中（支持 *、逗号列表与 W/ 弱校验前缀）。
func etagMatches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		p := strings.TrimSpace(part)
		if p == "*" {
			return true
		}
		if strings.HasPrefix(p, "W/") {
			p = strings.TrimPrefix(p, "W/")
		}
		if p == etag {
			return true
		}
	}
	return false
}

// Stats 是缓存运行统计快照。
type Stats struct {
	Entries    int    `json:"entries"`
	Hits       uint64 `json:"hits"`
	Misses     uint64 `json:"misses"`
	Purges     uint64 `json:"purges"`
	TTLSeconds int    `json:"ttl_seconds"`
	MaxEntries int    `json:"max_entries"`
}

// Store 是进程内缓存存储（每个 worker 进程独立一份）。
type Store struct {
	app           *webman.App
	mu            sync.Mutex
	entries       map[string]*cacheEntry
	hits          uint64
	misses        uint64
	purges        uint64
	seq           uint64
	ttl           time.Duration
	maxEntries    int
	prefixes      []string
	bypassCookies []string
}

func newStore(a *webman.App) *Store {
	ttlSeconds := a.PluginInt(Name, "ttl_seconds", 30)
	if ttlSeconds <= 0 {
		ttlSeconds = 30
	}
	maxEntries := a.PluginInt(Name, "max_entries", 512)
	if maxEntries <= 0 {
		maxEntries = 512
	}
	pf, _ := a.PluginSetting(Name, "prefixes")
	bc, _ := a.PluginSetting(Name, "bypass_cookies")
	return &Store{
		app:           a,
		entries:       make(map[string]*cacheEntry),
		ttl:           time.Duration(ttlSeconds) * time.Second,
		maxEntries:    maxEntries,
		prefixes:      webman.SliceStrings(pf),
		bypassCookies: webman.SliceStrings(bc),
	}
}

func initPlugin(a *webman.App) error {
	s := newStore(a)
	webman.Set(s) // 注册到 DI 容器，业务代码可 webman.Resolve[*cache.Store]() 后调用 Purge()
	a.Container().Instance("plugin."+Name, s)

	a.Router().Use(s.middleware())
	a.Router().POST("/api/cache/purge", s.purgeHandler).Name("cache.purge")
	a.Router().GET("/api/cache/stats", s.statsHandler).Name("cache.stats")

	// 动作扩展点：任何业务/插件在内容变化后调用 app.Hooks().DoAction("cache.purge")
	a.Hooks().AddAction("cache.purge", func(args ...any) {
		s.Purge()
	})
	return nil
}

// Purge 清空全部缓存并返回被清除的条目数。
func (s *Store) Purge() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.entries)
	s.entries = make(map[string]*cacheEntry)
	s.purges++
	return n
}

// Stats 返回缓存统计快照。
func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{
		Entries:    len(s.entries),
		Hits:       s.hits,
		Misses:     s.misses,
		Purges:     s.purges,
		TTLSeconds: int(s.ttl / time.Second),
		MaxEntries: s.maxEntries,
	}
}

func matchPrefix(path, prefix string) bool {
	prefix = strings.TrimRight(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		return path == "/"
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func (s *Store) cacheablePath(path string) bool {
	for _, prefix := range s.prefixes {
		if matchPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func (s *Store) middleware() webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			if c.Method() != http.MethodGet || !s.cacheablePath(c.Path()) {
				return next(c)
			}
			// 带认证信息或显式禁缓存的请求不缓存
			if c.Header("Authorization") != "" || strings.Contains(strings.ToLower(c.Header("Cache-Control")), "no-cache") {
				return next(c)
			}
			for _, name := range s.bypassCookies {
				if c.Cookie(name) != "" {
					return next(c)
				}
			}
			key := c.Request.Host + c.Request.URL.RequestURI()
			if e, ok := s.get(key); ok {
				c.WithHeader("X-Cache", "HIT")
				c.WithHeader("ETag", e.etag)
				// 条件请求（If-None-Match）命中时直接返回 304，不传输响应体
				if etagMatches(c.Header("If-None-Match"), e.etag) {
					c.Status(http.StatusNotModified)
					return nil
				}
				return c.Blob(e.status, e.contentType, e.body)
			}
			if err := next(c); err != nil {
				return err
			}
			status := c.ResponseStatus()
			if status != http.StatusOK {
				return nil
			}
			ct := c.ResponseHeaders().Get("Content-Type")
			if strings.Contains(strings.ToLower(c.ResponseHeaders().Get("Cache-Control")), "no-store") {
				c.WithHeader("X-Cache", "BYPASS")
				return nil
			}
			body := append([]byte(nil), c.ResponseBody()...)
			etag := c.ResponseHeaders().Get("ETag")
			if etag == "" {
				etag = etagFor(body)
				c.WithHeader("ETag", etag)
			}
			s.set(key, &cacheEntry{
				status:      status,
				contentType: ct,
				body:        body,
				etag:        etag,
			})
			c.WithHeader("X-Cache", "MISS")
			return nil
		}
	}
}

func (s *Store) get(key string) (*cacheEntry, bool) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok {
		s.misses++
		return nil, false
	}
	if !now.Before(e.expiresAt) {
		delete(s.entries, key)
		s.misses++
		return nil, false
	}
	s.hits++
	return e, true
}

func (s *Store) set(key string, e *cacheEntry) {
	now := time.Now()
	e.storedAt = now
	e.expiresAt = now.Add(s.ttl)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= s.maxEntries {
		for k, v := range s.entries {
			if !now.Before(v.expiresAt) {
				delete(s.entries, k)
			}
		}
		for len(s.entries) >= s.maxEntries {
			var oldestKey string
			var oldest uint64
			for k, v := range s.entries {
				if oldestKey == "" || v.order < oldest {
					oldestKey, oldest = k, v.order
				}
			}
			delete(s.entries, oldestKey)
		}
	}
	s.seq++
	e.order = s.seq
	s.entries[key] = e
}

func (s *Store) requireAdmin(c *webman.Context) error {
	token := s.app.PluginString(Name, "admin_token", "")
	if token == "" {
		return webman.Forbidden("未配置 cache.admin_token，缓存管理接口已禁用")
	}
	if !webman.AdminTokenValid(c, token) {
		return webman.Forbidden("无效的管理令牌")
	}
	return nil
}

func (s *Store) purgeHandler(c *webman.Context) error {
	if err := s.requireAdmin(c); err != nil {
		return err
	}
	n := s.Purge()
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "缓存已清空", "data": webman.M{"purged": n}})
}

func (s *Store) statsHandler(c *webman.Context) error {
	if err := s.requireAdmin(c); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok", "data": s.Stats()})
}
