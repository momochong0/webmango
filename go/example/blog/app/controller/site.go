package controller

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/momochong0/webmango/go/example/blog/app/service"
	"github.com/momochong0/webmango/go/webman"
)

// SiteController 演示：视图渲染、JSON、路由参数、WebSocket、异常恢复。
type SiteController struct {
	repo *service.ArticleService
}

// NewSiteController 通过 DI 容器解析依赖（对应 webman 的依赖注入）。
func NewSiteController() *SiteController {
	repo, _ := webman.Resolve[*service.ArticleService]()
	return &SiteController{repo: repo}
}

// Home 渲染视图 app/view/home/index.html。
func (s *SiteController) Home(c *webman.Context) error {
	var latest []service.Article
	if s.repo != nil {
		latest, _ = s.repo.List(1, 5)
	}
	return c.View("home/index", webman.M{
		"Title":    "webmango 博客示例",
		"Year":     time.Now().Year(),
		"Articles": latest,
	})
}

// Ping 健康检查：返回 worker 运行时信息，可用于压测与验证多进程负载分发。
func (s *SiteController) Ping(c *webman.Context) error {
	host, _ := os.Hostname()
	return c.JSON(200, webman.M{
		"code":    0,
		"message": "pong",
		"data": webman.M{
			"time":         time.Now().Format(time.RFC3339Nano),
			"pid":          os.Getpid(),
			"worker_id":    c.App().WorkerID(),
			"worker_count": c.App().WorkerCount(),
			"go_version":   runtime.Version(),
			"hostname":     host,
		},
	})
}

// Hello 演示路由参数：GET /api/hello/{name}。
func (s *SiteController) Hello(c *webman.Context) error {
	name := c.Param("name")
	if name == "" {
		name = "world"
	}
	return c.JSON(200, webman.M{"code": 0, "message": "hello " + name, "data": webman.M{"name": name}})
}

// Redirect 演示重定向。
func (s *SiteController) Redirect(c *webman.Context) error {
	return c.Redirect(302, "/")
}

// NotFoundJSON 演示返回 *HTTPError，由框架统一渲染为 JSON。
func (s *SiteController) NotFoundJSON(c *webman.Context) error {
	return webman.NotFound("自定义的 404 消息")
}

// RequestInfo 演示读取请求信息、表单/查询参数。
func (s *SiteController) RequestInfo(c *webman.Context) error {
	body, _ := c.Body()
	return c.JSON(200, webman.M{
		"method":  c.Method(),
		"uri":     c.URI(),
		"ip":      c.ClientIP(),
		"query":   c.QueryAll(),
		"post":    c.PostAll(),
		"header":  c.Header("User-Agent"),
		"body":    string(body),
		"is_json": c.WantsJSON(),
	})
}

// Panic 演示框架最外层 recover：常驻进程不会因单个请求 panic 而退出。
func (s *SiteController) Panic(c *webman.Context) error {
	panic("示例 panic：这个请求会返回 500，但 worker 继续正常工作")
}

// Ws 演示 WebSocket：升级后回显客户端消息，例如 {"msg":"hi"} -> {"echo":"hi","pid":...}。
func (s *SiteController) Ws(c *webman.Context) error {
	conn, err := c.Hijack()
	if err != nil {
		return webman.BadRequest("WebSocket 升级失败: " + err.Error())
	}
	defer conn.Close()
	conn.WriteJSON(webman.M{"type": "welcome", "pid": os.Getpid(), "message": "webmango websocket echo"})
	for {
		op, data, err := conn.ReadMessage()
		if err != nil {
			return nil
		}
		if op != webman.WSText && op != webman.WSBinary {
			continue
		}
		// 回显：文本消息原样返回 JSON，二进制原样返回
		if op == webman.WSText {
			if err := conn.WriteJSON(webman.M{"echo": string(data), "pid": os.Getpid()}); err != nil {
				return nil
			}
			continue
		}
		if err := conn.WriteMessage(webman.WSBinary, data); err != nil {
			return nil
		}
	}
}

// StreamSSE 演示流式响应：每隔 200ms 推送一条事件。
func (s *SiteController) StreamSSE(c *webman.Context) error {
	c.WithHeader("Cache-Control", "no-cache")
	return c.Stream("text/event-stream; charset=utf-8", func(w io.Writer) error {
		for i := 1; i <= 3; i++ {
			if _, err := fmt.Fprintf(w, "data: tick %d\n\n", i); err != nil {
				return err
			}
			if f, ok := c.Writer.(http.Flusher); ok {
				f.Flush()
			}
			time.Sleep(200 * time.Millisecond)
		}
		return nil
	})
}
