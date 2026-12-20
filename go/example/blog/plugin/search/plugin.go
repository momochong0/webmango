// Package search 是全文搜索插件：对通过 search.documents 过滤器提供的文档建立内存倒排索引，
// 支持中英文分词（英文单词 + 前缀、中文单字 + 二元组）、BM25 风格打分、标题/标签加权、
// 摘要片段、搜索建议与事件触发的延迟重建。
//
// 合并的代表插件能力：Laravel Scout（索引与搜索抽象）、WordPress 站内搜索、YznCMS 迅搜/Meilisearch、
// 王.market 站内搜索。
package search

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "search"

func init() { webman.RegisterPlugin(New()) }

// New 创建全文搜索插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "全文搜索",
		Version:     "1.0.0",
		Description: "内存倒排索引全文搜索：中英文分词、BM25 打分、标题加权、摘要、建议词与自动重建",
		Author:      "webmango",
		Tags:        []string{"search", "fulltext", "index"},
		Priority:    50,
		Defaults: webman.M{
			"admin_token":    "",
			"max_results":    50,
			"reindex_events": []any{}, // 例如 [article.created, article.deleted]：事件触发后下次搜索自动重建
		},
		Init: initPlugin,
	}
}

// Document 是一篇可检索文档。由 search.documents 过滤器提供：
// filter 的 value 为 []webman.M，每个元素可含 id/title/content/url/tags 键。
type Document struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content,omitempty"`
	URL     string `json:"url,omitempty"`
	Tags    string `json:"tags,omitempty"`
}

// Hit 是一条搜索结果。
type Hit struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	URL     string  `json:"url"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"score"`
}

type indexedDoc struct {
	doc          Document
	lowerTitle   string
	lowerContent string
	lowerTags    string
	tokens       map[string]float64
	length       float64
}

// Manager 持有倒排索引（每个 worker 进程独立一份）。
type Manager struct {
	app        *webman.App
	maxResults int
	reindexMu  sync.Mutex
	mu         sync.RWMutex
	dirty      bool
	docs       []*indexedDoc
	postings   map[string]map[int]float64
	avgLen     float64
	indexedAt  time.Time
	lastError  string
}

func newManager(a *webman.App) *Manager {
	maxResults := a.PluginInt(Name, "max_results", 50)
	if maxResults <= 0 {
		maxResults = 50
	}
	return &Manager{app: a, maxResults: maxResults, dirty: true, postings: map[string]map[int]float64{}}
}

func metaStr(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func isASCIIWord(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}

// tokenize 把文本切分为检索词：英文/数字按单词（转小写），连续汉字拆为单字与二元组。
func tokenize(s string) []string {
	lower := strings.ToLower(s)
	var tokens []string
	var word []rune
	var han []rune
	flushWord := func() {
		if len(word) > 0 {
			tokens = append(tokens, string(word))
			word = word[:0]
		}
	}
	flushHan := func() {
		if len(han) == 0 {
			return
		}
		for i, r := range han {
			tokens = append(tokens, string(r))
			if i+1 < len(han) {
				tokens = append(tokens, string(han[i:i+2]))
			}
		}
		han = han[:0]
	}
	for _, r := range lower {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word = append(word, r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return tokens
}

func indexDoc(d Document) *indexedDoc {
	tokens := make(map[string]float64)
	add := func(text string, weight float64) {
		for _, tok := range tokenize(text) {
			if isASCIIWord(tok) && len(tok) >= 4 {
				// 英文前缀索引：查询 "web" 也能命中 "webman"
				for l := 3; l < len(tok); l++ {
					tokens[tok[:l]] += weight * 0.3
				}
			}
			tokens[tok] += weight
		}
	}
	add(d.Title, 3)
	add(d.Tags, 2)
	add(d.Content, 1)
	length := 0.0
	for _, tf := range tokens {
		length += tf
	}
	return &indexedDoc{
		doc:          d,
		lowerTitle:   strings.ToLower(d.Title),
		lowerContent: strings.ToLower(d.Content),
		lowerTags:    strings.ToLower(d.Tags),
		tokens:       tokens,
		length:       length,
	}
}

// MarkDirty 标记索引需要重建（下次搜索或显式 reindex 时重建）。
func (m *Manager) MarkDirty() {
	m.mu.Lock()
	m.dirty = true
	m.mu.Unlock()
}

func collectDocuments(app *webman.App) []Document {
	raw := app.Hooks().ApplyFilters("search.documents", []webman.M{})
	var items []webman.M
	switch v := raw.(type) {
	case []webman.M:
		items = v
	case []any:
		for _, it := range v {
			if m, ok := it.(webman.M); ok {
				items = append(items, m)
			} else if m, ok := it.(map[string]any); ok {
				items = append(items, webman.M(m))
			}
		}
	}
	out := make([]Document, 0, len(items))
	for i, item := range items {
		d := Document{
			ID:      metaStr(item["id"]),
			Title:   metaStr(item["title"]),
			Content: metaStr(item["content"]),
			URL:     metaStr(item["url"]),
			Tags:    metaStr(item["tags"]),
		}
		if d.ID == "" {
			d.ID = strconv.Itoa(i + 1)
		}
		if d.Title == "" && d.Content == "" {
			continue
		}
		out = append(out, d)
	}
	return out
}

// Reindex 立即根据 search.documents 过滤器重建索引。
func (m *Manager) Reindex() error {
	m.reindexMu.Lock()
	defer m.reindexMu.Unlock()
	docs := collectDocuments(m.app)
	indexed := make([]*indexedDoc, 0, len(docs))
	postings := make(map[string]map[int]float64)
	totalLen := 0.0
	for _, d := range docs {
		idx := indexDoc(d)
		di := len(indexed)
		indexed = append(indexed, idx)
		for tok, tf := range idx.tokens {
			if postings[tok] == nil {
				postings[tok] = make(map[int]float64)
			}
			postings[tok][di] = tf
		}
		totalLen += idx.length
	}
	avg := 0.0
	if len(indexed) > 0 {
		avg = totalLen / float64(len(indexed))
	}
	m.mu.Lock()
	m.docs = indexed
	m.postings = postings
	m.avgLen = avg
	m.dirty = false
	m.indexedAt = time.Now()
	m.lastError = ""
	m.mu.Unlock()
	return nil
}

func (m *Manager) ensureIndex() error {
	m.mu.RLock()
	dirty := m.dirty
	m.mu.RUnlock()
	if dirty {
		return m.Reindex()
	}
	return nil
}

func uniqueTokens(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, t := range in {
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// Search 执行搜索，返回前 limit 条结果与匹配总数。
func (m *Manager) Search(query string, limit int) ([]Hit, int, error) {
	if err := m.ensureIndex(); err != nil {
		return nil, 0, err
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return []Hit{}, 0, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > m.maxResults {
		limit = m.maxResults
	}
	lowerQ := strings.ToLower(q)
	qtoks := uniqueTokens(tokenize(q))

	m.mu.RLock()
	defer m.mu.RUnlock()
	n := float64(len(m.docs))
	if n == 0 {
		return []Hit{}, 0, nil
	}
	scores := make(map[int]float64)
	const k1 = 1.2
	const b = 0.75
	addPosting := func(plist map[int]float64, factor float64) {
		df := float64(len(plist))
		idf := 1 + (n-df)/(df+0.5)
		for idx, tf := range plist {
			length := m.docs[idx].length
			denom := tf + k1*(1-b+b*length/maxFloat(m.avgLen, 0.001))
			scores[idx] += factor * idf * (tf * (k1 + 1)) / denom
		}
	}
	for _, tok := range qtoks {
		if plist, ok := m.postings[tok]; ok {
			addPosting(plist, 1)
			continue
		}
		// 查询词没有精确命中时，对英文词做索引前缀补全（如 "webma" 命中 "webman" 相关前缀词项）
		if isASCIIWord(tok) && len(tok) >= 2 {
			for key, plist := range m.postings {
				if len(key) > len(tok) && strings.HasPrefix(key, tok) {
					addPosting(plist, 0.5)
				}
			}
		}
	}
	// 短语/子串加权：完整查询串出现在标题、标签、正文中额外加分
	for idx := range m.docs {
		d := m.docs[idx]
		bonus := 0.0
		if strings.Contains(d.lowerTitle, lowerQ) {
			bonus += 6
		}
		if strings.Contains(d.lowerTags, lowerQ) {
			bonus += 3
		}
		if strings.Contains(d.lowerContent, lowerQ) {
			bonus += 2
		}
		if bonus > 0 {
			scores[idx] += bonus
		}
	}
	type scored struct {
		idx   int
		score float64
	}
	list := make([]scored, 0, len(scores))
	for idx, sc := range scores {
		if sc > 0 {
			list = append(list, scored{idx, sc})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return m.docs[list[i].idx].doc.ID < m.docs[list[j].idx].doc.ID
	})
	total := len(list)
	if len(list) > limit {
		list = list[:limit]
	}
	hits := make([]Hit, 0, len(list))
	for _, s := range list {
		d := m.docs[s.idx].doc
		hits = append(hits, Hit{
			ID:      d.ID,
			Title:   d.Title,
			URL:     d.URL,
			Snippet: snippet(d.Content, q, 80),
			Score:   float64(int(s.score*1000+0.5)) / 1000,
		})
	}
	return hits, total, nil
}

// Suggest 返回搜索建议（只含 id/title/url）。
func (m *Manager) Suggest(query string, limit int) ([]Hit, error) {
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}
	hits, _, err := m.Search(query, limit)
	if err != nil {
		return nil, err
	}
	for i := range hits {
		hits[i].Snippet = ""
		hits[i].Score = 0
	}
	return hits, nil
}

// Status 返回索引状态快照。
func (m *Manager) Status() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := map[string]any{
		"documents":  len(m.docs),
		"tokens":     len(m.postings),
		"dirty":      m.dirty,
		"avg_length": float64(int(m.avgLen*100)) / 100,
	}
	if !m.indexedAt.IsZero() {
		st["indexed_at"] = m.indexedAt.Format(time.RFC3339)
	}
	if m.lastError != "" {
		st["last_error"] = m.lastError
	}
	return st
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func indexRunes(haystack, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return -1
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// snippet 截取包含查询串的摘要片段（默认宽度 80 个字符），首尾加省略号。
func snippet(content, query string, width int) string {
	runes := []rune(strings.Join(strings.Fields(content), " "))
	if len(runes) == 0 {
		return ""
	}
	low := []rune(strings.ToLower(string(runes)))
	qr := []rune(strings.ToLower(strings.TrimSpace(query)))
	pos := indexRunes(low, qr)
	if pos < 0 {
		for _, tok := range tokenize(query) {
			if idx := indexRunes(low, []rune(tok)); idx >= 0 {
				pos = idx
				break
			}
		}
	}
	if pos < 0 {
		pos = 0
	}
	start := pos - width/3
	if start < 0 {
		start = 0
	}
	end := start + width
	if end > len(runes) {
		end = len(runes)
		start = end - width
		if start < 0 {
			start = 0
		}
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

func initPlugin(a *webman.App) error {
	m := newManager(a)
	webman.Set(m)
	a.Container().Instance("plugin."+Name, m)

	// 事件触发延迟重建（事件名由设置 reindex_events 配置）
	if raw, ok := a.PluginSetting(Name, "reindex_events"); ok {
		for _, ev := range webman.SliceStrings(raw) {
			ev := ev
			if ev == "" {
				continue
			}
			a.Events().On(ev, func(payload any) { m.MarkDirty() })
		}
	}
	// 动作扩展点：任何业务/插件可 DoAction("search.reindex") 标记索引过期
	a.Hooks().AddAction("search.reindex", func(args ...any) { m.MarkDirty() })

	a.Router().GET("/api/search", func(c *webman.Context) error {
		q := strings.TrimSpace(c.Query("q"))
		if q == "" {
			return webman.BadRequest("缺少查询参数 q")
		}
		start := time.Now()
		hits, total, err := m.Search(q, c.QueryInt("limit", 10))
		if err != nil {
			return webman.InternalError("搜索失败")
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data": webman.M{
				"query":   q,
				"total":   total,
				"items":   hits,
				"took_ms": time.Since(start).Milliseconds(),
			},
		})
	}).Name("search.query")
	a.Router().GET("/api/search/suggest", func(c *webman.Context) error {
		q := strings.TrimSpace(c.Query("q"))
		if q == "" {
			return webman.BadRequest("缺少查询参数 q")
		}
		hits, err := m.Suggest(q, c.QueryInt("limit", 5))
		if err != nil {
			return webman.InternalError("搜索失败")
		}
		return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok", "data": webman.M{"query": q, "items": hits}})
	}).Name("search.suggest")
	adminOnly := func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			token := a.PluginString(Name, "admin_token", "")
			if token == "" {
				return webman.Forbidden("未配置 search.admin_token，搜索管理接口已禁用")
			}
			if !webman.AdminTokenValid(c, token) {
				return webman.Forbidden("无效的管理令牌")
			}
			return next(c)
		}
	}
	a.Router().POST("/api/search/reindex", func(c *webman.Context) error {
		start := time.Now()
		if err := m.Reindex(); err != nil {
			return webman.InternalError("重建索引失败")
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "索引已重建",
			"data":    webman.M{"documents": m.Status()["documents"], "tokens": m.Status()["tokens"], "took_ms": time.Since(start).Milliseconds()},
		})
	}, adminOnly).Name("search.reindex")
	a.Router().GET("/api/search/status", func(c *webman.Context) error {
		if err := m.ensureIndex(); err != nil {
			return webman.InternalError("重建索引失败")
		}
		return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok", "data": m.Status()})
	}, adminOnly).Name("search.status")
	return nil
}
