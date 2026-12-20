// Package demo 是一个示例应用插件（对应 webman 的 plugin/ 目录）。
// 插件在 init() 中注册，由 worker 启动时的 buildApp 按 config/app.yaml 的 plugins 列表加载。
package demo

import (
	"net/http"

	"github.com/momochong0/webmango/go/webman"
)

func init() {
	webman.RegisterPlugin(&webman.Plugin{
		Name: "demo",
		Init: func(a *webman.App) error {
			// 插件可以注册自己的路由、中间件、容器服务或事件监听。
			a.Router().GET("/api/plugin", func(c *webman.Context) error {
				return c.JSON(http.StatusOK, webman.M{
					"code":    0,
					"message": "ok",
					"data": webman.M{
						"plugin": "demo",
						"pid":    processID(),
						"route":  "/api/plugin",
					},
				})
			})
			return nil
		},
	})
}
