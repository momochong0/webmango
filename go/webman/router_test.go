package webman

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func okHandler(c *Context) error { return c.String(http.StatusOK, "ok") }

func TestRouterStaticParamRegexWildcard(t *testing.T) {
	r := NewRouter()
	r.GET("/", okHandler)
	r.GET("/users/me", okHandler)
	r.GET("/users/{id:[0-9]+}", okHandler)
	r.GET("/users/{name}", okHandler)
	r.GET("/users/{id}/posts/{post}", okHandler)
	r.GET("/files/{path:*}", okHandler)
	r.GET("/download/*", okHandler)
	r.Compile()

	cases := []struct {
		path   string
		route  string
		params map[string]string
	}{
		{"/", "/", nil},
		{"/users/me", "/users/me", nil},
		{"/users/123", "/users/{id:[0-9]+}", map[string]string{"id": "123"}},
		{"/users/alice", "/users/{name}", map[string]string{"name": "alice"}},
		{"/users/42/posts/9", "/users/{id}/posts/{post}", map[string]string{"id": "42", "post": "9"}},
		{"/files/a/b/c.txt", "/files/{path:*}", map[string]string{"path": "a/b/c.txt"}},
		{"/download/x/y", "/download/*", map[string]string{"*": "x/y"}},
		// 尾部斜杠归一化
		{"/users/me/", "/users/me", nil},
	}
	for _, tc := range cases {
		m := r.Match(http.MethodGet, tc.path)
		if m.route == nil {
			t.Fatalf("GET %s 未匹配到路由", tc.path)
		}
		if m.route.Path != tc.route {
			t.Errorf("GET %s 匹配到 %s，期望 %s", tc.path, m.route.Path, tc.route)
		}
		if !reflect.DeepEqual(m.params, tc.params) {
			t.Errorf("GET %s 参数=%v，期望 %v", tc.path, m.params, tc.params)
		}
	}

	// 无法匹配的路径
	for _, p := range []string{"/nope", "/users/123/unknown", "/files"} {
		m := r.Match(http.MethodGet, p)
		if m.route != nil || m.matched {
			t.Errorf("GET %s 不应匹配，得到 route=%v matched=%v", p, m.route, m.matched)
		}
	}
}

func TestRouterHeadFallsBackToGet(t *testing.T) {
	r := NewRouter()
	r.GET("/only-get", okHandler)
	r.Compile()

	if m := r.Match(http.MethodHead, "/only-get"); m.route == nil || m.route.Path != "/only-get" {
		t.Fatalf("HEAD 应回退到 GET 路由，实际: %+v", m)
	}
	// 显式注册的 HEAD 路由优先于 GET 回退
	r2 := NewRouter()
	r2.GET("/x", okHandler)
	r2.HEAD("/x", func(c *Context) error { return nil })
	r2.Compile()
	if m := r2.Match(http.MethodHead, "/x"); m.route == nil || m.route.Method != http.MethodHead {
		t.Fatalf("显式 HEAD 路由应优先，实际: %+v", m)
	}
}

func TestRouterMethodNotAllowedAllowedList(t *testing.T) {
	r := NewRouter()
	r.GET("/items/{id}", okHandler)
	r.POST("/items/{id}", okHandler)
	r.DELETE("/items/{id}", okHandler)
	r.Compile()

	m := r.Match(http.MethodPut, "/items/7")
	if m.route != nil {
		t.Fatal("PUT 不应匹配到路由")
	}
	if !m.matched {
		t.Fatal("PUT 应命中“路径存在但方法不允许”")
	}
	want := []string{"DELETE", "GET", "HEAD", "POST"}
	if !reflect.DeepEqual(m.allowed, want) {
		t.Fatalf("Allow=%v，期望 %v", m.allowed, want)
	}
}

func TestRouterAnyRouteMatchesEveryMethod(t *testing.T) {
	r := NewRouter()
	r.ANY("/webhook", okHandler)
	r.Compile()
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD"} {
		if m := r.Match(method, "/webhook"); m.route == nil || m.route.Method != "*" {
			t.Errorf("%s /webhook 应匹配 ANY 路由", method)
		}
	}
}

func TestRouterStaticBeatsParamEvenWhenMethodDiffers(t *testing.T) {
	// 静态段优先于参数段，但静态分支没有对应方法时应继续尝试参数分支
	r := NewRouter()
	r.GET("/users/me", okHandler)
	r.POST("/users/{name}", okHandler)
	r.Compile()

	m := r.Match(http.MethodPost, "/users/me")
	if m.route == nil || m.route.Path != "/users/{name}" {
		t.Fatalf("POST /users/me 应回退匹配参数路由，实际: %+v", m)
	}
	if m.params["name"] != "me" {
		t.Fatalf("params=%v", m.params)
	}
	// GET 命中静态路由
	m = r.Match(http.MethodGet, "/users/me")
	if m.route == nil || m.route.Path != "/users/me" {
		t.Fatalf("GET /users/me 应匹配静态路由，实际: %+v", m)
	}
}

func TestRouteGroupsAndURLGeneration(t *testing.T) {
	r := NewRouter()
	var enter []string
	mw := func(name string) Middleware {
		return func(next Handler) Handler {
			return func(c *Context) error {
				enter = append(enter, name)
				return next(c)
			}
		}
	}
	api := r.Group("/api/", func(g *Group) {
		g.GET("/ping", okHandler)
		g.Group("v1", func(v *Group) {
			v.GET("/users/{id:[0-9]+}", okHandler).Name("user.show")
			v.GET("/files/{path:*}", okHandler).Name("file.show")
			v.POST("/users", okHandler)
		}, mw("v1"))
	}, mw("api"))
	api.Use(mw("late")) // 只影响之后注册的路由，此时没有新路由

	paths := make([]string, 0, len(r.Routes()))
	for _, rt := range r.Routes() {
		paths = append(paths, rt.Method+" "+rt.Path)
	}
	wantPaths := []string{
		"GET /api/ping",
		"GET /api/v1/users/{id:[0-9]+}",
		"GET /api/v1/files/{path:*}",
		"POST /api/v1/users",
	}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("分组路由=%v，期望 %v", paths, wantPaths)
	}
	// 分组中间件只作用于组内路由
	if n := len(r.Match(http.MethodGet, "/api/ping").route.middlewares); n != 1 {
		t.Errorf("/api/ping 中间件数=%d，期望 1", n)
	}
	userRoute := r.Match(http.MethodGet, "/api/v1/users/42").route
	if len(userRoute.middlewares) != 2 {
		t.Errorf("/api/v1/users/{id} 中间件数=%d，期望 2", len(userRoute.middlewares))
	}

	r.Compile()
	// 执行链：外层 api -> 内层 v1 -> handler
	app := NewApp(r, nil, nil)
	rec := httptest.NewRecorder()
	c := newContext(rec, httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil), app)
	c.params = map[string]string{"id": "42"}
	if err := userRoute.chain(c); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(enter, []string{"api", "v1"}) {
		t.Errorf("中间件执行顺序=%v，期望 [api v1]", enter)
	}
	if c.Param("id") != "42" {
		t.Errorf("Param(id)=%q", c.Param("id"))
	}

	// 命名路由 URL 生成
	if got := r.URL("user.show", map[string]string{"id": "42"}); got != "/api/v1/users/42" {
		t.Errorf("URL(user.show)=%q", got)
	}
	if got := r.URL("file.show", map[string]string{"path": "a/b.txt"}); got != "/api/v1/files/a/b.txt" {
		t.Errorf("URL(file.show)=%q", got)
	}
	if got := r.URL("missing", nil); got != "" {
		t.Errorf("未命名路由 URL 应为空，得到 %q", got)
	}
}

func TestGroupUseAppliesToSubsequentRoutes(t *testing.T) {
	r := NewRouter()
	mw := func(next Handler) Handler { return next }
	r.Group("/g", func(g *Group) {
		g.GET("/a", okHandler)
		g.Use(mw)
		g.GET("/b", okHandler)
	})
	r.Compile()
	if n := len(r.Match(http.MethodGet, "/g/a").route.middlewares); n != 0 {
		t.Errorf("Use 之前注册的路由不应带中间件，实际 %d 个", n)
	}
	if n := len(r.Match(http.MethodGet, "/g/b").route.middlewares); n != 1 {
		t.Errorf("Use 之后注册的路由应带 1 个中间件，实际 %d 个", n)
	}
}

func TestRouterPanicsOnInvalidRegistration(t *testing.T) {
	assertPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s 应该 panic", name)
			}
		}()
		fn()
	}

	assertPanic("重复注册", func() {
		r := NewRouter()
		r.GET("/a", okHandler)
		r.GET("/a", okHandler)
	})
	assertPanic("重复 ANY", func() {
		r := NewRouter()
		r.ANY("/a", okHandler)
		r.ANY("/a", okHandler)
	})
	assertPanic("空处理器", func() {
		NewRouter().GET("/a", nil)
	})
	assertPanic("通配符不在末尾", func() {
		NewRouter().GET("/files/*/raw", okHandler)
	})
	assertPanic("非法正则", func() {
		NewRouter().GET("/u/{id:[}", okHandler)
	})
	assertPanic("空参数名", func() {
		NewRouter().GET("/u/{}", okHandler)
	})
	assertPanic("编译后注册", func() {
		r := NewRouter()
		r.GET("/a", okHandler)
		r.Compile()
		r.GET("/b", okHandler)
	})
	assertPanic("命名路由重名", func() {
		r := NewRouter()
		r.GET("/a", okHandler).Name("same")
		r.GET("/b", okHandler).Name("same")
	})
	assertPanic("非法路由段", func() {
		NewRouter().GET("/u/{id", okHandler)
	})
}

func TestRouterFallbackAndGlobalMiddleware(t *testing.T) {
	// 全局中间件通过 config/middleware.yaml 的 global 列表按别名装配，
	// 404 兜底处理器（router.Fallback）同样经过全局中间件。
	RegisterMiddleware("test.global.trace", func(next Handler) Handler {
		return func(c *Context) error {
			c.WithHeader("X-Trace", "on")
			return next(c)
		}
	})
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/ok", okHandler)
		r.Fallback(func(c *Context) error { return c.String(http.StatusNotFound, "custom 404") })
	}, map[string]string{
		"middleware.yaml": "global:\n  - test.global.trace\n",
	})
	rec := doRequest(app, http.MethodGet, "/missing", nil, nil)
	if rec.Code != http.StatusNotFound || rec.Body.String() != "custom 404" {
		t.Fatalf("Fallback 响应=%d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Trace") != "on" {
		t.Fatalf("Fallback 应经过全局中间件，响应头=%v", rec.Header())
	}
	// 正常路由与 405 也经过全局中间件
	if rec := doRequest(app, http.MethodGet, "/ok", nil, nil); rec.Header().Get("X-Trace") != "on" {
		t.Fatalf("正常路由缺少全局中间件响应头")
	}
	if rec := doRequest(app, http.MethodPost, "/ok", nil, nil); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("X-Trace") != "on" {
		t.Fatalf("405 响应异常: %d headers=%v", rec.Code, rec.Header())
	}
	// 自动 OPTIONS（路径存在、方法不允许）→ 204，且经过全局中间件
	if rec := doRequest(app, http.MethodOptions, "/ok", nil, nil); rec.Code != http.StatusNoContent || rec.Header().Get("X-Trace") != "on" {
		t.Fatalf("自动 OPTIONS 响应异常: %d headers=%v", rec.Code, rec.Header())
	}
}

func TestChainOnionOrder(t *testing.T) {
	var order []string
	mw := func(name string) Middleware {
		return func(next Handler) Handler {
			return func(c *Context) error {
				order = append(order, "enter:"+name)
				err := next(c)
				order = append(order, "exit:"+name)
				return err
			}
		}
	}
	h := Chain(func(c *Context) error {
		order = append(order, "handler")
		return nil
	}, mw("a"), nil, mw("b"), mw("c"))
	rec := httptest.NewRecorder()
	if err := h(newContext(rec, httptest.NewRequest(http.MethodGet, "/", nil), NewApp(nil, nil, nil))); err != nil {
		t.Fatal(err)
	}
	want := []string{"enter:a", "enter:b", "enter:c", "handler", "exit:c", "exit:b", "exit:a"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("洋葱顺序=%v，期望 %v", order, want)
	}

	// Middlewares(names...) 解析别名并按顺序返回
	RegisterMiddleware("test.mw.one", mw("1"))
	got := Middlewares("test.mw.one")
	if len(got) != 1 {
		t.Fatalf("Middlewares 解析结果数量=%d", len(got))
	}
	if names := MiddlewareNames(); !containsStr(names, "test.mw.one") {
		t.Fatalf("MiddlewareNames 未包含已注册别名: %v", names)
	}
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestJoinPathAndNormalize(t *testing.T) {
	cases := []struct{ prefix, path, want string }{
		{"", "/a", "/a"},
		{"", "a", "/a"},
		{"/api", "/users", "/api/users"},
		{"/api", "users", "/api/users"},
		{"/api", "/", "/api"},
		{"/api", "", "/api"},
	}
	for _, tc := range cases {
		if got := joinPath(tc.prefix, tc.path); got != tc.want {
			t.Errorf("joinPath(%q,%q)=%q，期望 %q", tc.prefix, tc.path, got, tc.want)
		}
	}
	if got := normalizePrefix("api//v1/"); got != "/api/v1" {
		t.Errorf("normalizePrefix=%q", got)
	}
	if got := normalizePrefix("/"); got != "" {
		t.Errorf("normalizePrefix(/)=%q", got)
	}
}

func TestSplitPath(t *testing.T) {
	if got := splitPath("/"); len(got) != 0 {
		t.Errorf("splitPath(/)=%v", got)
	}
	if got := splitPath("/a/b/c"); strings.Join(got, "|") != "a|b|c" {
		t.Errorf("splitPath=%v", got)
	}
}
