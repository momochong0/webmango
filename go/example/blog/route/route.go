// Package route 注册示例应用的全部 HTTP 路由（对应 webman 的 config/route.php）。
package route

import (
	"github.com/momochong0/webmango/go/example/blog/app/controller"
	"github.com/momochong0/webmango/go/example/blog/app/middleware"
	"github.com/momochong0/webmango/go/webman"
)

// Register 注册路由：分组、路径参数、正则约束、命名路由、路由级中间件。
func Register(r *webman.Router) {
	site := controller.NewSiteController()
	// 控制器内部通过 DI 容器解析文章服务（main.go 的 Setup 中通过 webman.Set 注册）。
	article := controller.NewArticleController()
	auth := controller.NewAuthController()

	// 页面与演示
	r.GET("/", site.Home)
	r.GET("/redirect", site.Redirect)
	r.GET("/request", site.RequestInfo)
	r.GET("/ws", site.Ws)
	r.GET("/sse", site.StreamSSE)

	// Session 演示：首次访问 /session/set 会种下签名的 Session Cookie
	r.GET("/session/set", auth.SessionSet)
	r.GET("/session/get", auth.SessionGet)

	// /api 分组：JSON 接口
	r.Group("/api", func(api *webman.Group) {
		api.GET("/ping", site.Ping)
		api.GET("/hello/{name}", site.Hello)

		// REST 文章接口
		api.GET("/articles", article.Index)
		api.GET("/articles/{id:\\d+}", article.Show).Name("article.show")
		api.GET("/articles/{id:\\d+}/view", article.View)
		api.POST("/articles", article.Store, webman.MustMiddleware("auth"), middleware.Timing())
		api.DELETE("/articles/{id:\\d+}", article.Delete, webman.MustMiddleware("auth"))

		// 会话认证
		api.POST("/login", auth.Login)
		api.GET("/me", auth.Me, webman.MustMiddleware("auth"))
		api.POST("/logout", auth.Logout, webman.MustMiddleware("auth"))
		api.POST("/upload", auth.Upload, webman.MustMiddleware("auth"))

		// 异常演示：panic 由框架统一恢复为 500 JSON
		api.GET("/boom", site.Panic)
		api.GET("/missing", site.NotFoundJSON)
	})

	// 自定义兜底处理器：对未命中路由的请求返回 JSON（会经过全局中间件）
	r.Fallback(func(c *webman.Context) error {
		return webman.NotFound("路由不存在: " + c.Method() + " " + c.Path())
	})
}
