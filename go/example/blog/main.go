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
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/momochong0/webmango/go/example/blog/app/middleware"
	"github.com/momochong0/webmango/go/example/blog/app/service"
	"github.com/momochong0/webmango/go/example/blog/route"
	"github.com/momochong0/webmango/go/webman"

	// 匿名导入：通过 init() 注册插件与自定义进程处理器（对应 webman 的 config/plugin 与 config/process）。
	_ "github.com/momochong0/webmango/go/example/blog/app/process"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/admin"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/ai"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/backup"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/cache"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/demo"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/forms"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/i18n"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/search"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/security"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/seo"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/stats"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/storage"
	_ "github.com/momochong0/webmango/go/example/blog/plugin/users"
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

	// 插件扩展点（Filter 钩子）：为 seo 插件提供文章页面 URL，为 backup 插件提供待备份数据。
	rt.Hooks().AddFilter("seo.sitemap", func(v any, args ...any) any {
		list, _ := v.([]webman.M)
		items, _ := svc.List(1, 100)
		for _, art := range items {
			list = append(list, webman.M{
				"loc":      "/api/articles/" + strconv.Itoa(art.ID) + "/view",
				"lastmod":  art.CreatedAt.Format("2006-01-02"),
				"priority": "0.8",
			})
		}
		return list
	})
	rt.Hooks().AddFilter("backup.collect", func(v any, args ...any) any {
		data, ok := v.(webman.M)
		if !ok {
			data = webman.M{}
		}
		items, total := svc.List(1, 100)
		data["articles"] = webman.M{"total": total, "items": items}
		return data
	})
	// 备份恢复：把快照里的 articles 写回常驻内存仓库，并使缓存/搜索索引失效
	rt.Hooks().AddFilter("backup.restore", func(v any, args ...any) any {
		if len(args) == 0 {
			return fmt.Errorf("缺少快照数据")
		}
		data, ok := args[0].(webman.M)
		if !ok {
			return fmt.Errorf("快照数据格式错误")
		}
		raw, err := json.Marshal(data["articles"])
		if err != nil {
			return fmt.Errorf("读取 articles 失败: %w", err)
		}
		var payload struct {
			Items []service.Article `json:"items"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return fmt.Errorf("解析 articles 失败: %w", err)
		}
		if payload.Items == nil {
			return nil // 快照不含文章数据时跳过
		}
		n := svc.ReplaceAll(payload.Items)
		rt.Logger().Infof("备份恢复：已导入 %d 篇文章", n)
		rt.Hooks().DoAction("cache.purge", "backup.restore")
		rt.Hooks().DoAction("search.reindex")
		return nil
	})
	// 全文搜索：为 search 插件提供文章文档
	rt.Hooks().AddFilter("search.documents", func(v any, args ...any) any {
		list, _ := v.([]webman.M)
		items, _ := svc.List(1, 100)
		for _, art := range items {
			list = append(list, webman.M{
				"id":      strconv.Itoa(art.ID),
				"title":   art.Title,
				"content": art.Summary + " " + art.Content,
				"url":     "/api/articles/" + strconv.Itoa(art.ID) + "/view",
				"tags":    "article blog " + art.Author,
			})
		}
		return list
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
