package seo

import (
	"net/http"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

func TestSEOInjectionSitemapAndRobots(t *testing.T) {
	app := plugintest.Build(t, `
seo:
  site_name: Test Site
  site_url: https://example.com/
  description: Hello & <world>
  keywords: [go, webman]
  robots: index,follow
  disallow: [/private, /admin]
`, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/page", func(c *webman.Context) error {
				return c.HTML(http.StatusOK, "<html><head><title>P</title></head><body>hi</body></html>")
			})
			r.GET("/api/json", func(c *webman.Context) error {
				return c.JSON(http.StatusOK, webman.M{"ok": true})
			})
			r.GET("/no-head", func(c *webman.Context) error {
				return c.HTML(http.StatusOK, "<p>fragment</p>")
			})
		},
	})
	// 业务/其它插件通过过滤器扩展 meta、head、sitemap
	app.Hooks().AddFilter("seo.meta", func(v any, args ...any) any {
		m := v.(webman.M)
		m["og:title"] = "Custom Title"
		m["twitter:card"] = "summary"
		return m
	}, 20)
	app.Hooks().AddFilter("seo.head", func(v any, args ...any) any {
		return v.(string) + `<script type="application/ld+json">{"@type":"WebSite"}</script>`
	}, 20)
	app.Hooks().AddFilter("seo.sitemap", func(v any, args ...any) any {
		list := v.([]webman.M)
		return append(list,
			webman.M{"loc": "/articles/1", "lastmod": "2026-12-01", "priority": "0.8"},
			webman.M{"loc": "https://cdn.example.com/extra", "changefreq": "weekly"},
			webman.M{"loc": ""}, // 空 loc 应被忽略
		)
	}, 20)
	var sitemapCount int
	app.Hooks().AddAction("seo.sitemap.generated", func(args ...any) {
		if n, ok := args[0].(int); ok {
			sitemapCount = n
		}
	})

	// 1. HTML 响应注入（响应穿出阶段修改缓冲体）
	rec := plugintest.Do(app, http.MethodGet, "/page", nil, map[string]string{"Host": "internal.local"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<meta name="description" content="Hello &amp; &lt;world&gt;">`,
		`<meta name="keywords" content="go,webman">`,
		`<meta name="robots" content="index,follow">`,
		`<link rel="canonical" href="https://example.com/page">`,
		`<meta property="og:title" content="Custom Title">`,
		`<meta property="og:url" content="https://example.com/page">`,
		`<meta property="og:site_name" content="Test Site">`,
		`<meta name="twitter:card" content="summary">`,
		`<script type="application/ld+json">{"@type":"WebSite"}</script>`,
		"</head>",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("HTML 缺少 %s\n实际: %s", want, body)
		}
	}
	if strings.Index(body, `<link rel="canonical"`) > strings.Index(body, "</head>") {
		t.Fatalf("注入内容应在 </head> 之前")
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Length"), "") || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type 异常: %q", rec.Header().Get("Content-Type"))
	}

	// 2. 无 </head> 的 HTML 不注入
	rec = plugintest.Do(app, http.MethodGet, "/no-head", nil, nil)
	if rec.Body.String() != "<p>fragment</p>" {
		t.Fatalf("无 </head> 时不应修改响应: %s", rec.Body.String())
	}
	// 3. JSON 响应不注入
	rec = plugintest.Do(app, http.MethodGet, "/api/json", nil, nil)
	if rec.Body.String() != `{"ok":true}` {
		t.Fatalf("JSON 响应不应被修改: %s", rec.Body.String())
	}

	// 4. sitemap.xml
	rec = plugintest.Do(app, http.MethodGet, "/sitemap.xml", nil, nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/xml") {
		t.Fatalf("sitemap 响应异常: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	sm := rec.Body.String()
	for _, want := range []string{
		`<loc>https://example.com/</loc>`,
		`<loc>https://example.com/articles/1</loc>`,
		`<lastmod>2026-12-01</lastmod>`,
		`<loc>https://cdn.example.com/extra</loc>`,
		`<changefreq>weekly</changefreq>`,
	} {
		if !strings.Contains(sm, want) {
			t.Fatalf("sitemap 缺少 %s\n%s", want, sm)
		}
	}
	if sitemapCount != 3 {
		t.Fatalf("sitemap 生成数量动作 = %d, want 3", sitemapCount)
	}

	// 5. robots.txt
	rec = plugintest.Do(app, http.MethodGet, "/robots.txt", nil, nil)
	rb := rec.Body.String()
	for _, want := range []string{"User-agent: *", "Disallow: /private", "Disallow: /admin", "Sitemap: https://example.com/sitemap.xml"} {
		if !strings.Contains(rb, want) {
			t.Fatalf("robots 缺少 %s\n%s", want, rb)
		}
	}
}

func TestSEORedirectsSchemaAndNoindex(t *testing.T) {
	htmlRoute := func(c *webman.Context) error {
		return c.HTML(http.StatusOK, "<html><head><title>P</title></head><body>ok</body></html>")
	}
	app := plugintest.Build(t, `
seo:
  site_name: Site
  site_url: https://example.com
  structured_data: true
  redirects:
    /old-page: /new-page
    old2: /target2
`, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/page", htmlRoute)
			r.GET("/new-page", htmlRoute)
			r.GET("/status404", func(c *webman.Context) error {
				return c.String(http.StatusNotFound, "nope")
			})
		},
	})
	app.Hooks().AddFilter("seo.schema", func(v any, args ...any) any {
		list := v.([]webman.M)
		return append(list, webman.M{"@context": "https://schema.org", "@type": "Article", "headline": "Test"})
	}, 20)

	// 精确路径重定向（仅 GET/HEAD）
	rec := plugintest.Do(app, http.MethodGet, "/old-page", nil, nil)
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/new-page" {
		t.Fatalf("重定向异常: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = plugintest.Do(app, http.MethodHead, "/old2", nil, nil)
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/target2" {
		t.Fatalf("HEAD 重定向异常: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = plugintest.Do(app, http.MethodPost, "/old-page", nil, nil)
	if rec.Code == http.StatusMovedPermanently {
		t.Fatalf("POST 不应被重定向")
	}

	// JSON-LD：默认 WebSite + 过滤器追加的 Article
	rec = plugintest.Do(app, http.MethodGet, "/page", nil, nil)
	body := rec.Body.String()
	if !strings.Contains(body, `<script type="application/ld+json">`) ||
		!strings.Contains(body, `"@type":"WebSite"`) ||
		!strings.Contains(body, `"@type":"Article"`) ||
		!strings.Contains(body, `"headline":"Test"`) {
		t.Fatalf("JSON-LD 缺失: %s", body)
	}

	// 404：错误返回路径与直接 404 响应都带 X-Robots-Tag: noindex
	rec = plugintest.Do(app, http.MethodGet, "/missing-page", nil, nil)
	if rec.Code != http.StatusNotFound || rec.Header().Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("404 错误响应应带 noindex: %d %q", rec.Code, rec.Header().Get("X-Robots-Tag"))
	}
	rec = plugintest.Do(app, http.MethodGet, "/status404", nil, nil)
	if rec.Code != http.StatusNotFound || rec.Header().Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("直接 404 响应应带 noindex: %d %q", rec.Code, rec.Header().Get("X-Robots-Tag"))
	}
	// 正常页面不加 noindex
	rec = plugintest.Do(app, http.MethodGet, "/page", nil, nil)
	if rec.Header().Get("X-Robots-Tag") != "" {
		t.Fatalf("正常页面不应带 noindex")
	}

	// 关闭结构化数据与 noindex
	off := plugintest.Build(t, `
seo:
  structured_data: false
  noindex_on_404: false
`, plugintest.Option{Routes: func(r *webman.Router) { r.GET("/page", htmlRoute) }})
	rec = plugintest.Do(off, http.MethodGet, "/page", nil, nil)
	if strings.Contains(rec.Body.String(), "application/ld+json") {
		t.Fatalf("structured_data=false 时不应输出 JSON-LD")
	}
	rec = plugintest.Do(off, http.MethodGet, "/missing", nil, nil)
	if rec.Code != http.StatusNotFound || rec.Header().Get("X-Robots-Tag") != "" {
		t.Fatalf("noindex_on_404=false 时不应带 noindex: %q", rec.Header().Get("X-Robots-Tag"))
	}
}

func TestSEOWithoutSiteURLUsesRequestHostAndDisable(t *testing.T) {
	app := plugintest.Build(t, `
seo:
  site_name: Local
`, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/x", func(c *webman.Context) error {
				return c.HTML(http.StatusOK, "<html><head></head></html>")
			})
		},
	})
	rec := plugintest.Do(app, http.MethodGet, "/x", nil, map[string]string{"Host": "blog.local:8080", "X-Forwarded-Proto": "https"})
	if got := rec.Body.String(); !strings.Contains(got, `<link rel="canonical" href="https://blog.local:8080/x">`) {
		t.Fatalf("未按请求推导 canonical: %s", got)
	}
	rec = plugintest.Do(app, http.MethodGet, "/robots.txt", nil, map[string]string{"Host": "blog.local"})
	if !strings.Contains(rec.Body.String(), "Sitemap: http://blog.local/sitemap.xml") || !strings.Contains(rec.Body.String(), "Allow: /") {
		t.Fatalf("robots 默认值异常: %s", rec.Body.String())
	}

	// 关闭 sitemap：/sitemap.xml 返回 404，robots 不再输出 Sitemap 行
	off := plugintest.Build(t, `
seo:
  sitemap_enabled: false
`)
	rec = plugintest.Do(off, http.MethodGet, "/sitemap.xml", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("关闭 sitemap 应返回 404，实际 %d", rec.Code)
	}
	rec = plugintest.Do(off, http.MethodGet, "/robots.txt", nil, nil)
	if strings.Contains(rec.Body.String(), "Sitemap:") {
		t.Fatalf("关闭 sitemap 后 robots 不应有 Sitemap 行: %s", rec.Body.String())
	}
}
