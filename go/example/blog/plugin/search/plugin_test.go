package search

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

const searchYAML = `
search:
  admin_token: search-secret
  max_results: 10
  reindex_events: [article.created]
`

func decodeSearch(t *testing.T, body []byte) (items []map[string]any, total float64) {
	t.Helper()
	var payload struct {
		Data struct {
			Total float64          `json:"total"`
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("响应非 JSON: %v (%s)", err, body)
	}
	return payload.Data.Items, payload.Data.Total
}

func TestSearchChineseEnglishRankingAndSnippet(t *testing.T) {
	docs := []webman.M{
		{"id": "1", "title": "webmango 页面缓存插件", "content": "对 GET 响应做进程内 TTL 缓存，支持 cache.purge 动作与 ETag 条件请求。", "url": "/docs/cache", "tags": "performance cache"},
		{"id": "2", "title": "Go 并发编程", "content": "goroutine 与 channel，webman 风格框架使用 Go 编写。", "url": "/docs/go", "tags": "go"},
		{"id": "3", "title": "全文搜索", "content": "search documents with webman framework and 缓存 invalidation", "url": "/docs/search", "tags": "search"},
		{"id": "4", "title": "备份与恢复", "content": "backup snapshot restore webman data", "url": "/docs/backup", "tags": "backup"},
	}
	app := plugintest.Build(t, searchYAML, plugintest.Option{
		Routes: func(r *webman.Router) {},
	})
	app.Hooks().AddFilter("search.documents", func(v any, args ...any) any { return docs })

	// 1. 英文查询：4 篇文档都出现 webman，标题命中的文档 1 排第一
	rec := plugintest.Do(app, http.MethodGet, "/api/search?q=webman", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("搜索失败: %d %s", rec.Code, rec.Body.String())
	}
	items, total := decodeSearch(t, rec.Body.Bytes())
	if total != 4 || len(items) != 4 {
		t.Fatalf("webman 应命中 4 篇: total=%v items=%d", total, len(items))
	}
	if items[0]["id"] != "1" || !strings.Contains(items[0]["title"].(string), "缓存") {
		t.Fatalf("标题命中应排第一: %v", items[0])
	}
	if items[0]["snippet"].(string) == "" || items[0]["score"].(float64) <= 0 {
		t.Fatalf("摘要/分数异常: %v", items[0])
	}

	// 2. 中文查询：缓存命中标题+正文（文档1）与正文（文档3）
	rec = plugintest.Do(app, http.MethodGet, "/api/search?q="+url.QueryEscape("缓存"), nil, nil)
	items, total = decodeSearch(t, rec.Body.Bytes())
	if total != 2 || len(items) != 2 || items[0]["id"] != "1" {
		t.Fatalf("中文搜索异常: total=%v items=%v", total, items)
	}
	snip := items[0]["snippet"].(string)
	if !strings.Contains(snip, "缓存") {
		t.Fatalf("中文摘要应包含查询词: %q", snip)
	}

	// 3. 大小写不敏感 + 英文前缀补全（webma → webman）
	rec = plugintest.Do(app, http.MethodGet, "/api/search?q=WEBMAN", nil, nil)
	items, total = decodeSearch(t, rec.Body.Bytes())
	if total != 4 {
		t.Fatalf("大小写不敏感失败: total=%v", total)
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/search?q=webma", nil, nil)
	items, total = decodeSearch(t, rec.Body.Bytes())
	if total == 0 || len(items) == 0 {
		t.Fatalf("英文前缀搜索应命中: %s", rec.Body.String())
	}

	// 4. limit 截断但 total 返回匹配总数
	rec = plugintest.Do(app, http.MethodGet, "/api/search?q=webman&limit=2", nil, nil)
	items, total = decodeSearch(t, rec.Body.Bytes())
	if total != 4 || len(items) != 2 {
		t.Fatalf("limit 截断异常: total=%v len=%d", total, len(items))
	}

	// 5. 未命中与非法参数
	rec = plugintest.Do(app, http.MethodGet, "/api/search?q=zzzznotfound", nil, nil)
	items, total = decodeSearch(t, rec.Body.Bytes())
	if total != 0 || len(items) != 0 {
		t.Fatalf("未命中应返回空列表: %s", rec.Body.String())
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/search", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺少 q 应 400: %d", rec.Code)
	}

	// 6. 建议词
	rec = plugintest.Do(app, http.MethodGet, "/api/search/suggest?q="+url.QueryEscape("缓存")+"&limit=1", nil, nil)
	items, _ = decodeSearch(t, rec.Body.Bytes())
	if len(items) != 1 || items[0]["url"] != "/docs/cache" || items[0]["snippet"] != "" {
		t.Fatalf("suggest 异常: %s", rec.Body.String())
	}

	// 7. 事件/动作/管理接口触发重建
	docs = append(docs, webman.M{"id": "5", "title": "对象存储", "content": "local 与 S3 驱动，支持 webman 媒体上传。", "url": "/docs/storage", "tags": "storage"})
	// 未重建前仍是旧索引
	rec = plugintest.Do(app, http.MethodGet, "/api/search?q=webman", nil, nil)
	_, total = decodeSearch(t, rec.Body.Bytes())
	if total != 4 {
		t.Fatalf("重建前不应出现新文档: total=%v", total)
	}
	// article.created 事件标记过期，下次搜索自动重建
	app.Events().Emit("article.created", nil)
	rec = plugintest.Do(app, http.MethodGet, "/api/search?q=webman", nil, nil)
	items, total = decodeSearch(t, rec.Body.Bytes())
	if total != 5 {
		t.Fatalf("事件后应自动重建索引: total=%v", total)
	}
	// 管理接口鉴权与重建
	rec = plugintest.Do(app, http.MethodPost, "/api/search/reindex", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reindex 无 token 应 403: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/search/reindex", nil, map[string]string{"X-Admin-Token": "search-secret"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"documents":5`) {
		t.Fatalf("reindex 异常: %d %s", rec.Code, rec.Body.String())
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/search/status", nil, map[string]string{"X-Admin-Token": "search-secret"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"documents":5`) || !strings.Contains(rec.Body.String(), `"dirty":false`) {
		t.Fatalf("status 异常: %d %s", rec.Code, rec.Body.String())
	}
	// 动作 search.reindex 同样使索引过期
	docs = docs[:4]
	app.Hooks().DoAction("search.reindex")
	rec = plugintest.Do(app, http.MethodGet, "/api/search?q=webman", nil, nil)
	_, total = decodeSearch(t, rec.Body.Bytes())
	if total != 4 {
		t.Fatalf("search.reindex 动作后应重建: total=%v", total)
	}
}

func TestSearchEmptyIndexAndAdminDisabled(t *testing.T) {
	app := plugintest.Build(t, "")
	// 无过滤器（空索引）也能正常搜索
	rec := plugintest.Do(app, http.MethodGet, "/api/search?q=webman", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("空索引搜索应 200: %d %s", rec.Code, rec.Body.String())
	}
	if _, total := decodeSearch(t, rec.Body.Bytes()); total != 0 {
		t.Fatalf("空索引 total 应为 0")
	}
	// 未配置 admin_token 时管理接口禁用
	rec = plugintest.Do(app, http.MethodPost, "/api/search/reindex", nil, map[string]string{"X-Admin-Token": "anything"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin_token") {
		t.Fatalf("未配置 admin_token 应禁用: %d %s", rec.Code, rec.Body.String())
	}
}
