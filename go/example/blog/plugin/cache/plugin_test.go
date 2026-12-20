package cache

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

func TestCacheHitMissPurgeAndTTL(t *testing.T) {
	var calls int32
	app := plugintest.Build(t, `
cache:
  ttl_seconds: 1
  max_entries: 4
  prefixes:
    - /api/cacheable
  admin_token: cache-secret
`, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/api/cacheable/items", func(c *webman.Context) error {
				n := atomic.AddInt32(&calls, 1)
				return c.JSON(http.StatusOK, webman.M{"calls": n})
			})
			r.GET("/api/cacheable-other", func(c *webman.Context) error {
				n := atomic.AddInt32(&calls, 1)
				return c.JSON(http.StatusOK, webman.M{"calls": n})
			})
			r.POST("/api/cacheable/items", func(c *webman.Context) error {
				return c.String(http.StatusOK, "post")
			})
			r.GET("/api/cacheable/nostore", func(c *webman.Context) error {
				c.WithHeader("Cache-Control", "no-store")
				n := atomic.AddInt32(&calls, 1)
				return c.JSON(http.StatusOK, webman.M{"calls": n})
			})
		},
	})

	// 第一次 MISS，第二次 HIT（处理器只执行一次）
	rec := plugintest.Do(app, http.MethodGet, "/api/cacheable/items?page=1", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Cache") != "MISS" || !strings.Contains(rec.Body.String(), `"calls":1`) {
		t.Fatalf("首次请求异常: %d %q %s", rec.Code, rec.Header().Get("X-Cache"), rec.Body.String())
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable/items?page=1", nil, nil)
	if rec.Header().Get("X-Cache") != "HIT" || !strings.Contains(rec.Body.String(), `"calls":1`) {
		t.Fatalf("二次请求应命中缓存: %q %s", rec.Header().Get("X-Cache"), rec.Body.String())
	}
	// 查询串不同 → 不同缓存键
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable/items?page=2", nil, nil)
	if rec.Header().Get("X-Cache") != "MISS" || !strings.Contains(rec.Body.String(), `"calls":2`) {
		t.Fatalf("不同查询串应重新执行: %q %s", rec.Header().Get("X-Cache"), rec.Body.String())
	}
	// 前缀边界：/api/cacheable-other 不应命中 /api/cacheable 前缀
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable-other", nil, nil)
	if rec.Header().Get("X-Cache") != "" || !strings.Contains(rec.Body.String(), `"calls":3`) {
		t.Fatalf("前缀边界匹配错误: %q %s", rec.Header().Get("X-Cache"), rec.Body.String())
	}
	// POST 不缓存
	rec = plugintest.Do(app, http.MethodPost, "/api/cacheable/items", nil, nil)
	if rec.Header().Get("X-Cache") != "" || rec.Body.String() != "post" {
		t.Fatalf("POST 不应缓存: %q %s", rec.Header().Get("X-Cache"), rec.Body.String())
	}
	// Authorization 请求不缓存
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable/items?page=1", nil, map[string]string{"Authorization": "Bearer x"})
	if rec.Header().Get("X-Cache") != "" || !strings.Contains(rec.Body.String(), `"calls":4`) {
		t.Fatalf("带 Authorization 不应命中/写入缓存: %q %s", rec.Header().Get("X-Cache"), rec.Body.String())
	}
	// no-store 响应不缓存（先记一次未命中，再标记 BYPASS）
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable/nostore", nil, nil)
	if rec.Header().Get("X-Cache") != "BYPASS" {
		t.Fatalf("no-store 响应应标记 BYPASS: %q", rec.Header().Get("X-Cache"))
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable/nostore", nil, nil)
	if rec.Header().Get("X-Cache") != "BYPASS" || !strings.Contains(rec.Body.String(), `"calls":6`) {
		t.Fatalf("no-store 响应不应被缓存: %q %s", rec.Header().Get("X-Cache"), rec.Body.String())
	}

	// 通过容器拿到 Store 并验证统计
	store, err := webman.Resolve[*Store]()
	if err != nil {
		t.Fatalf("Resolve[*Store]: %v", err)
	}
	st := store.Stats()
	if st.Entries != 2 || st.Hits != 1 || st.Misses != 4 || st.TTLSeconds != 1 {
		t.Fatalf("Stats 异常: %+v", st)
	}

	// 动作 cache.purge 清空缓存 → 下一次 MISS
	app.Hooks().DoAction("cache.purge", "test")
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable/items?page=1", nil, nil)
	if rec.Header().Get("X-Cache") != "MISS" || !strings.Contains(rec.Body.String(), `"calls":7`) {
		t.Fatalf("purge 后应重新执行: %q %s", rec.Header().Get("X-Cache"), rec.Body.String())
	}

	// 管理接口：未配置/错误 token 均拒绝
	rec = plugintest.Do(app, http.MethodPost, "/api/cache/purge", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无 token purge 应 403: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/cache/purge", nil, map[string]string{"X-Admin-Token": "wrong"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("错误 token purge 应 403: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/cache/purge", nil, map[string]string{"X-Admin-Token": "cache-secret"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"purged":1`) {
		t.Fatalf("purge 接口异常: %d %s", rec.Code, rec.Body.String())
	}
	// Authorization: Bearer 同样可用
	rec = plugintest.Do(app, http.MethodGet, "/api/cache/stats", nil, map[string]string{"Authorization": "Bearer cache-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("stats 接口异常: %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data Stats `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Data.Purges != 2 || payload.Data.Entries != 0 {
		t.Fatalf("stats 响应异常: %s", rec.Body.String())
	}

	// TTL 过期：写入 → 等待过期 → 重新执行
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable/items?page=9", nil, nil)
	if rec.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("写入缓存失败")
	}
	time.Sleep(1100 * time.Millisecond)
	rec = plugintest.Do(app, http.MethodGet, "/api/cacheable/items?page=9", nil, nil)
	if rec.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("TTL 过期后应 MISS: %q", rec.Header().Get("X-Cache"))
	}
}

func TestCacheETagAndConditional304(t *testing.T) {
	app := plugintest.Build(t, `
cache:
  ttl_seconds: 60
  prefixes:
    - /api/etag
`, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/api/etag/data", func(c *webman.Context) error {
				return c.JSON(http.StatusOK, webman.M{"hello": "etag"})
			})
		},
	})
	rec := plugintest.Do(app, http.MethodGet, "/api/etag/data", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("首次请求异常: %d %q", rec.Code, rec.Header().Get("X-Cache"))
	}
	etag := rec.Header().Get("ETag")
	if len(etag) < 3 || !strings.HasPrefix(etag, `"`) || !strings.HasSuffix(etag, `"`) {
		t.Fatalf("缺少合法 ETag: %q", etag)
	}

	// If-None-Match 命中 → 304 + 空响应体 + HIT
	rec = plugintest.Do(app, http.MethodGet, "/api/etag/data", nil, map[string]string{"If-None-Match": etag})
	if rec.Code != http.StatusNotModified || rec.Header().Get("X-Cache") != "HIT" || rec.Body.Len() != 0 {
		t.Fatalf("条件请求应 304: %d %q body=%q", rec.Code, rec.Header().Get("X-Cache"), rec.Body.String())
	}
	if rec.Header().Get("ETag") != etag {
		t.Fatalf("304 应带相同 ETag: %q", rec.Header().Get("ETag"))
	}
	// 弱校验前缀 W/ 与列表形式也命中
	rec = plugintest.Do(app, http.MethodGet, "/api/etag/data", nil, map[string]string{"If-None-Match": `"other", W/` + etag})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("弱校验 ETag 应 304: %d", rec.Code)
	}
	// 不匹配 → 200 完整响应
	rec = plugintest.Do(app, http.MethodGet, "/api/etag/data", nil, map[string]string{"If-None-Match": `"nomatch"`})
	if rec.Code != http.StatusOK || rec.Header().Get("X-Cache") != "HIT" || !strings.Contains(rec.Body.String(), `"hello":"etag"`) {
		t.Fatalf("ETag 不匹配应返回 200 HIT: %d %q %s", rec.Code, rec.Header().Get("X-Cache"), rec.Body.String())
	}
	// 内容变化（purge 后）ETag 随之变化
	app.Hooks().DoAction("cache.purge")
	rec = plugintest.Do(app, http.MethodGet, "/api/etag/data", nil, map[string]string{"If-None-Match": etag})
	if rec.Code != http.StatusOK || rec.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("purge 后带旧 ETag 应重新返回 200 MISS: %d %q", rec.Code, rec.Header().Get("X-Cache"))
	}
}

func TestCacheDisabledAdminWhenTokenEmpty(t *testing.T) {
	app := plugintest.Build(t, "")
	rec := plugintest.Do(app, http.MethodPost, "/api/cache/purge", nil, map[string]string{"X-Admin-Token": ""})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin_token") {
		t.Fatalf("未配置 token 应禁用后台接口: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCacheMaxEntriesEviction(t *testing.T) {
	var calls int32
	app := plugintest.Build(t, `
cache:
  ttl_seconds: 60
  max_entries: 2
  prefixes:
    - /api/evict
  admin_token: ""
`, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/api/evict/{id}", func(c *webman.Context) error {
				n := atomic.AddInt32(&calls, 1)
				return c.String(http.StatusOK, c.Param("id")+"-"+strconv.Itoa(int(n)))
			})
		},
	})
	for _, id := range []string{"a", "b"} {
		if rec := plugintest.Do(app, http.MethodGet, "/api/evict/"+id, nil, nil); rec.Header().Get("X-Cache") != "MISS" {
			t.Fatalf("首次 %s 应 MISS", id)
		}
	}
	// 写入第三个条目会淘汰最旧的 a
	rec := plugintest.Do(app, http.MethodGet, "/api/evict/c", nil, nil)
	if rec.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("c 应 MISS")
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/evict/a", nil, nil)
	if rec.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("a 已被淘汰，应重新 MISS: %q", rec.Header().Get("X-Cache"))
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/evict/c", nil, nil)
	if rec.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("c 应仍在缓存中: %q", rec.Header().Get("X-Cache"))
	}
	store, _ := webman.Resolve[*Store]()
	if st := store.Stats(); st.Entries != 2 {
		t.Fatalf("缓存条目数应受 max_entries 限制: %+v", st)
	}
}
