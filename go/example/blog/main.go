// webmango 示例应用：一个覆盖框架主要特性的 mini 博客服务。
//
// 运行方式（在本目录下）：
//
//	go build -o blog.exe .
//	./blog.exe start            # 前台启动（主进程 + 多 worker 子进程）
//	./blog.exe start -d         # 后台守护运行
//	./blog.exe status           # 查看 worker 状态
//	./blog.exe reload           # 平滑重载
//	./blog.exe stop             # 优雅停止
//	./blog.exe route:list       # 列出全部路由
package main

import (
	"github.com/momochong0/webmango/go/example/blog/app/middleware"
	"github.com/momochong0/webmango/go/example/blog/app/service"
	"github.com/momochong0/webmango/go/example/blog/route"
	"github.com/momochong0/webmango/go/webman"

	// 匿名导入：通过 init() 注册插件与自定义进程处理器（对应 webman 的 config/plugin 与 config/process）。
	_ "github.com/momochong0/webmango/go/example/blog/app/process"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/demo"
)

func setup(rt *webman.Runtime) error {
	// 依赖注入：每个 worker 进程内各有一个单例文章仓库（常驻内存）。
	svc := service.NewArticleService()
	rt.Container().Instance("service.article", svc)
	webman.Set(svc)

	// 注册业务中间件别名，路由与 config/middleware.yaml 均可通过别名引用。
	webman.RegisterMiddleware("auth", middleware.Auth())

	// 事件监听：文章创建后触发。
	rt.Events().On("article.created", func(payload any) {
		rt.Logger().Infof("事件 article.created 触发: %v", payload)
	})
	return nil
}

func main() {
	webman.Main(webman.Options{
		Name:     "webmango-blog",
		Version:  "1.0.0",
		BasePath: ".",
		Setup:    setup,
		Routes:   route.Register,
	})
}
