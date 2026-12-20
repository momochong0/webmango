package controller

import (
	"strconv"
	"strings"
	"time"

	"github.com/momochong0/webmango/go/example/blog/app/service"
	"github.com/momochong0/webmango/go/webman"
)

// ArticleController 演示 JSON API：列表分页、详情、创建（Bind + 事件触发）、删除。
type ArticleController struct {
	svc *service.ArticleService
}

// NewArticleController 通过 DI 容器解析文章服务单例。
func NewArticleController() *ArticleController {
	svc, _ := webman.Resolve[*service.ArticleService]()
	return &ArticleController{svc: svc}
}

// Index GET /api/articles?page=1&size=10
func (a *ArticleController) Index(c *webman.Context) error {
	page := c.QueryInt("page", 1)
	size := c.QueryInt("size", 10)
	items, total := a.svc.List(page, size)
	return c.JSON(200, webman.M{
		"code":    0,
		"message": "ok",
		"data": webman.M{
			"items": items,
			"total": total,
			"page":  page,
			"size":  size,
		},
	})
}

// Show GET /api/articles/{id}
func (a *ArticleController) Show(c *webman.Context) error {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		return webman.BadRequest("文章 ID 必须是数字")
	}
	art, ok := a.svc.Get(id)
	if !ok {
		return webman.NotFound("文章不存在")
	}
	// 命名路由生成 URL 示例
	url := c.App().Router().URL("article.show", map[string]string{"id": strconv.Itoa(art.ID)})
	return c.JSON(200, webman.M{"code": 0, "message": "ok", "data": webman.M{"article": art, "url": url}})
}

// createArticleReq 是创建文章的请求体（JSON 或表单均可绑定）。
type createArticleReq struct {
	Title   string `json:"title" form:"title" validate:"required"`
	Summary string `json:"summary" form:"summary"`
	Content string `json:"content" form:"content"`
	Author  string `json:"author" form:"author"`
}

// Store POST /api/articles
func (a *ArticleController) Store(c *webman.Context) error {
	var req createArticleReq
	if err := c.Bind(&req); err != nil {
		return err
	}
	if strings.TrimSpace(req.Title) == "" {
		return webman.BadRequest("title 不能为空")
	}
	if req.Author == "" {
		if u, ok := c.Get("auth.user").(string); ok && u != "" {
			req.Author = u
		} else {
			req.Author = "anonymous"
		}
	}
	created := a.svc.Create(service.Article{
		Title:     req.Title,
		Summary:   req.Summary,
		Content:   req.Content,
		Author:    req.Author,
		CreatedAt: time.Now(),
	})
	// 触发事件（Application Events）与缓存清理动作（插件扩展点：cache 插件监听）
	c.App().Events().Emit("article.created", created)
	c.App().Hooks().DoAction("cache.purge", "article.created")
	return c.JSON(201, webman.M{"code": 0, "message": "created", "data": created})
}

// Delete DELETE /api/articles/{id}（auth 中间件保护）
func (a *ArticleController) Delete(c *webman.Context) error {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		return webman.BadRequest("文章 ID 必须是数字")
	}
	if !a.svc.Delete(id) {
		return webman.NotFound("文章不存在")
	}
	c.App().Events().Emit("article.deleted", id)
	c.App().Hooks().DoAction("cache.purge", "article.deleted")
	return c.NoContent()
}

// View 演示通过控制器渲染视图（HTML）。
func (a *ArticleController) View(c *webman.Context) error {
	id, _ := strconv.Atoi(c.Param("id"))
	art, ok := a.svc.Get(id)
	if !ok {
		return webman.NotFound("文章不存在")
	}
	return c.View("article/show", webman.M{"Title": art.Title, "Article": art})
}
