package service

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// Article 是博客文章模型。
type Article struct {
	ID        int       `json:"id"`
	Title     string    `json:"title"`
	Summary   string    `json:"summary"`
	Content   string    `json:"content,omitempty"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// ArticleService 是进程内常驻内存的文章仓库（对应 webman 中常驻内存的服务单例）。
// 每个 worker 进程各有一份，用读写锁保证并发安全。
type ArticleService struct {
	mu       sync.RWMutex
	nextID   int
	articles map[int]*Article
}

// NewArticleService 创建并填充示例数据。
func NewArticleService() *ArticleService {
	s := &ArticleService{nextID: 1, articles: map[int]*Article{}}
	for i := 1; i <= 25; i++ {
		s.Create(Article{
			Title:   fmt.Sprintf("webmango 示例文章 #%02d", i),
			Summary: fmt.Sprintf("这是第 %d 篇示例文章，用于演示路由、JSON 响应与常驻内存数据。", i),
			Content: fmt.Sprintf("正文内容 %d：webmango 是一个 webman 风格的 Go 常驻内存多进程框架。", i),
			Author:  "webmango",
		})
	}
	return s
}

// Create 新增文章并返回带 ID 的副本。
func (s *ArticleService) Create(a Article) Article {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.ID = s.nextID
	s.nextID++
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	cp := a
	s.articles[a.ID] = &cp
	return cp
}

// Get 按 ID 查询文章。
func (s *ArticleService) Get(id int) (Article, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.articles[id]
	if !ok {
		return Article{}, false
	}
	return *a, true
}

// Delete 按 ID 删除文章，返回是否删除了已存在的文章。
func (s *ArticleService) Delete(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.articles[id]; !ok {
		return false
	}
	delete(s.articles, id)
	return true
}

// List 分页查询文章列表（按 ID 倒序），同时返回总数。
func (s *ArticleService) List(page, size int) ([]Article, int) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 10
	}
	s.mu.RLock()
	out := make([]Article, 0, len(s.articles))
	for _, a := range s.articles {
		out = append(out, *a)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	total := len(out)
	start := (page - 1) * size
	if start >= total {
		return []Article{}, total
	}
	end := start + size
	if end > total {
		end = total
	}
	return out[start:end], total
}

// ReplaceAll 用给定文章整体替换现有数据（用于备份恢复），返回导入后的文章数量。
// 调用方负责触发后续动作（如 cache.purge / search.reindex）。
func (s *ArticleService) ReplaceAll(articles []Article) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.articles = make(map[int]*Article, len(articles))
	s.nextID = 1
	now := time.Now()
	for _, a := range articles {
		cp := a
		if cp.ID <= 0 {
			cp.ID = s.nextID
		}
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = now
		}
		s.articles[cp.ID] = &cp
		if cp.ID >= s.nextID {
			s.nextID = cp.ID + 1
		}
	}
	return len(s.articles)
}

// ============ 依赖注入容器示例 ============
// main.go 的 Setup 中通过 webman.Set(svc) 以类型名注册单例，
// 控制器构造函数里用 webman.Resolve[*service.ArticleService]() 解析（见 controller.NewSiteController）。
