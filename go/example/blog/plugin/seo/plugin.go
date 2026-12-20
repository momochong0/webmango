// Package seo 是 SEO 插件：向 HTML 响应注入 meta / Open Graph / canonical /
// JSON-LD 结构化数据 / 扩展 head 内容，提供 URL 重定向、404 noindex，以及 /sitemap.xml 与 /robots.txt。
//
// 合并的代表插件能力：Yoast SEO / Rank Math（meta、OG、JSON-LD、重定向、404 noindex）、
// Halo plugin-sitemap、Spatie laravel-sitemap、Redirection（精确路径 301）。
//   - 过滤器 seo.meta  : value 为 map[string]string 形式的 meta 表，args[0] 为 *webman.Context
//   - 过滤器 seo.schema: value 为 []webman.M（schema.org 对象），args[0] 为 *webman.Context
//   - 过滤器 seo.head  : value 为追加到 </head> 前的原始 HTML 字符串
//   - 过滤器 seo.sitemap: value 为 []webman.M（键 loc/lastmod/changefreq/priority），用于追加 URL
package seo

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "seo"

func init() { webman.RegisterPlugin(New()) }

// New 创建 SEO 插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "SEO 工具箱",
		Version:     "1.0.0",
		Description: "自动注入 description/keywords/robots/Open Graph/canonical，并提供 /sitemap.xml 与 /robots.txt",
		Author:      "webmango",
		Homepage:    "https://www.workerman.net/apps",
		Tags:        []string{"seo", "sitemap", "robots"},
		Priority:    20,
		Defaults: webman.M{
			"site_name":       "",
			"site_url":        "",
			"description":     "",
			"keywords":        []any{},
			"robots":          "index,follow",
			"disallow":        []any{},
			"sitemap_enabled": true,
			"structured_data": true,
			"redirects":       webman.M{}, // 精确路径 301 重定向：{"/old": "/new"}
			"noindex_on_404":  true,
		},
		Init: initPlugin,
	}
}

type config struct {
	siteName       string
	siteURL        string
	description    string
	robots         string
	keywords       []string
	disallow       []string
	redirects      map[string]string
	sitemapEnabled bool
	structuredData bool
	noindexOn404   bool
}

func readConfig(a *webman.App) config {
	kw, _ := a.PluginSetting(Name, "keywords")
	dis, _ := a.PluginSetting(Name, "disallow")
	red, _ := a.PluginSetting(Name, "redirects")
	redMap := webman.MapSetting(red)
	redirects := make(map[string]string, len(redMap))
	for from, to := range redMap {
		if s := metaString(to); s != "" {
			redirects[normalizeFrom(from)] = s
		}
	}
	return config{
		siteName:       a.PluginString(Name, "site_name", ""),
		siteURL:        strings.TrimRight(a.PluginString(Name, "site_url", ""), "/"),
		description:    a.PluginString(Name, "description", ""),
		robots:         a.PluginString(Name, "robots", "index,follow"),
		keywords:       webman.SliceStrings(kw),
		disallow:       webman.SliceStrings(dis),
		redirects:      redirects,
		sitemapEnabled: a.PluginBool(Name, "sitemap_enabled", true),
		structuredData: a.PluginBool(Name, "structured_data", true),
		noindexOn404:   a.PluginBool(Name, "noindex_on_404", true),
	}
}

func normalizeFrom(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	return p
}

func initPlugin(a *webman.App) error {
	a.Router().Use(seoMiddleware(a))
	a.Router().GET("/sitemap.xml", sitemapHandler(a)).Name("seo.sitemap")
	a.Router().GET("/robots.txt", robotsHandler(a)).Name("seo.robots")
	return nil
}

// seoMiddleware 合并三件事：精确路径 301 重定向、404 响应加 X-Robots-Tag: noindex、
// 响应穿出阶段把 SEO head 注入 HTML 的 </head> 之前。
func seoMiddleware(a *webman.App) webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			cfg := readConfig(a)
			if c.Method() == http.MethodGet || c.Method() == http.MethodHead {
				if target, ok := cfg.redirects[c.Path()]; ok && target != c.Path() {
					return c.Redirect(http.StatusMovedPermanently, target)
				}
			}
			err := next(c)
			if err != nil {
				// 错误响应（如 404）由框架统一渲染，这里先写入响应头，渲染时不会被清除
				if cfg.noindexOn404 {
					if he, ok := webman.AsHTTPError(err); ok && he.Status == http.StatusNotFound {
						c.WithHeader("X-Robots-Tag", "noindex")
					}
				}
				return err
			}
			if cfg.noindexOn404 && c.ResponseStatus() == http.StatusNotFound && c.ResponseHeaders().Get("X-Robots-Tag") == "" {
				c.WithHeader("X-Robots-Tag", "noindex")
			}
			if c.Method() != http.MethodGet || c.ResponseStatus() != http.StatusOK {
				return nil
			}
			ct := strings.ToLower(c.ResponseHeaders().Get("Content-Type"))
			if !strings.HasPrefix(ct, "text/html") {
				return nil
			}
			body := string(c.ResponseBody())
			head, err := renderHead(a, c)
			if err != nil {
				return err
			}
			if head == "" {
				return nil
			}
			idx := strings.Index(strings.ToLower(body), "</head>")
			if idx < 0 {
				return nil
			}
			return c.HTML(http.StatusOK, body[:idx]+head+body[idx:])
		}
	}
}

var orderedMeta = []string{
	"description", "keywords", "robots",
	"og:title", "og:description", "og:type", "og:url", "og:site_name",
}

func renderHead(a *webman.App, c *webman.Context) (string, error) {
	cfg := readConfig(a)
	base := cfg.siteURL
	if base == "" {
		base = requestOrigin(c)
	}
	pageURL := base + c.Path()
	meta := webman.M{
		"description":    cfg.description,
		"keywords":       strings.Join(cfg.keywords, ","),
		"robots":         cfg.robots,
		"canonical":      pageURL,
		"og:title":       cfg.siteName,
		"og:description": cfg.description,
		"og:type":        "website",
		"og:url":         pageURL,
		"og:site_name":   cfg.siteName,
	}
	// 允许业务代码/其它插件修改 meta 表（例如根据文章内容设置 og:title）
	if out := a.Hooks().ApplyFilters("seo.meta", meta, c); out != nil {
		if m, ok := out.(webman.M); ok {
			meta = m
		} else if m, ok := out.(map[string]any); ok {
			meta = m
		}
	}

	seen := make(map[string]bool, len(orderedMeta))
	var b strings.Builder
	writeMeta := func(k, v string) {
		if v == "" {
			return
		}
		esc := html.EscapeString(v)
		switch {
		case k == "canonical":
			fmt.Fprintf(&b, `<link rel="canonical" href="%s">`+"\n", esc)
		case strings.HasPrefix(k, "og:"):
			fmt.Fprintf(&b, `<meta property="%s" content="%s">`+"\n", html.EscapeString(k), esc)
		default:
			fmt.Fprintf(&b, `<meta name="%s" content="%s">`+"\n", html.EscapeString(k), esc)
		}
	}
	for _, k := range orderedMeta {
		seen[k] = true
		writeMeta(k, metaString(meta[k]))
	}
	var extra []string
	for k := range meta {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		writeMeta(k, metaString(meta[k]))
	}
	// 结构化数据（schema.org JSON-LD）：默认输出 WebSite，业务可通过 seo.schema 过滤器追加 Article 等
	if cfg.structuredData {
		siteName := cfg.siteName
		if siteName == "" {
			siteName = c.Host()
		}
		schemas := []webman.M{{
			"@context": "https://schema.org",
			"@type":    "WebSite",
			"name":     siteName,
			"url":      base + "/",
		}}
		if out := a.Hooks().ApplyFilters("seo.schema", schemas, c, meta); out != nil {
			switch list := out.(type) {
			case []webman.M:
				schemas = list
			case []any:
				converted := make([]webman.M, 0, len(list))
				for _, item := range list {
					if m, ok := item.(webman.M); ok {
						converted = append(converted, m)
					}
				}
				schemas = converted
			}
		}
		for _, s := range schemas {
			if len(s) == 0 {
				continue
			}
			// json.Marshal 默认转义 <、>、&，可安全嵌入 <script>
			if raw, err := json.Marshal(s); err == nil {
				b.WriteString(`<script type="application/ld+json">` + string(raw) + "</script>\n")
			}
		}
	}
	if raw := metaString(a.Hooks().ApplyFilters("seo.head", "", c)); raw != "" {
		b.WriteString(raw)
		if !strings.HasSuffix(raw, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

func sitemapHandler(a *webman.App) webman.Handler {
	return func(c *webman.Context) error {
		cfg := readConfig(a)
		if !cfg.sitemapEnabled {
			return webman.NotFound("Sitemap 已禁用")
		}
		base := cfg.siteURL
		if base == "" {
			base = requestOrigin(c)
		}
		entries := []webman.M{{"loc": base + "/", "changefreq": "daily", "priority": "1.0"}}
		if out := a.Hooks().ApplyFilters("seo.sitemap", entries, c); out != nil {
			if list, ok := out.([]webman.M); ok {
				entries = list
			}
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
		b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
		count := 0
		for _, e := range entries {
			loc := metaString(e["loc"])
			if loc == "" {
				continue
			}
			if !strings.HasPrefix(loc, "http://") && !strings.HasPrefix(loc, "https://") {
				loc = base + "/" + strings.TrimLeft(loc, "/")
			}
			b.WriteString("  <url>\n    <loc>" + xmlEscape(loc) + "</loc>\n")
			if v := metaString(e["lastmod"]); v != "" {
				b.WriteString("    <lastmod>" + xmlEscape(v) + "</lastmod>\n")
			}
			if v := metaString(e["changefreq"]); v != "" {
				b.WriteString("    <changefreq>" + xmlEscape(v) + "</changefreq>\n")
			}
			if v := metaString(e["priority"]); v != "" {
				b.WriteString("    <priority>" + xmlEscape(v) + "</priority>\n")
			}
			b.WriteString("  </url>\n")
			count++
		}
		b.WriteString("</urlset>\n")
		a.Hooks().DoAction("seo.sitemap.generated", count)
		return c.Blob(http.StatusOK, "application/xml; charset=utf-8", []byte(b.String()))
	}
}

func robotsHandler(a *webman.App) webman.Handler {
	return func(c *webman.Context) error {
		cfg := readConfig(a)
		base := cfg.siteURL
		if base == "" {
			base = requestOrigin(c)
		}
		var b strings.Builder
		b.WriteString("User-agent: *\n")
		if len(cfg.disallow) == 0 {
			b.WriteString("Allow: /\n")
		} else {
			for _, p := range cfg.disallow {
				fmt.Fprintf(&b, "Disallow: %s\n", p)
			}
		}
		if cfg.sitemapEnabled {
			fmt.Fprintf(&b, "\nSitemap: %s/sitemap.xml\n", base)
		}
		return c.String(http.StatusOK, b.String())
	}
}

func requestOrigin(c *webman.Context) string {
	scheme := "http"
	if proto := strings.TrimSpace(c.Header("X-Forwarded-Proto")); proto != "" {
		scheme = strings.ToLower(strings.Split(proto, ",")[0])
	} else if c.Request != nil && c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + c.Host()
}

// metaString 把 meta 值规整为字符串；nil 与空串返回 ""。
func metaString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}
