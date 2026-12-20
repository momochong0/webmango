package webman

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildAppInProcess(t *testing.T) {
	dir := t.TempDir()
	for name, content := range defaultTestConfig {
		writeTestFile(t, filepath.Join(dir, "config", name), content)
	}
	writeTestFile(t, filepath.Join(dir, "app", "view", "hello.html"), `<h1>hello {{.Name}}</h1>`)

	app, rt, err := BuildApp(Options{
		Name:     "demo",
		Version:  "1.0.0",
		BasePath: dir,
		Setup: func(rt *Runtime) error {
			rt.App.Container().Instance("demo", "ok")
			return nil
		},
		Routes: func(r *Router) {
			r.GET("/hello/{name}", func(c *Context) error {
				return c.View("hello", M{"Name": c.Param("name")})
			})
		},
	})
	if err != nil {
		t.Fatalf("BuildApp: %v", err)
	}
	t.Cleanup(func() { _ = app.logger.Close() })
	if rt == nil || rt.App != app {
		t.Fatalf("Runtime 未关联 App")
	}
	if got := Cfg().String("app.name", ""); got != "test" {
		t.Fatalf("全局配置未加载: %q", got)
	}
	if v, err := app.Container().Get("demo"); err != nil || v != "ok" {
		t.Fatalf("Setup 未执行: %v %v", v, err)
	}
	rec := doRequest(app, "GET", "/hello/world", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<h1>hello world</h1>") {
		t.Fatalf("响应异常: %d %s", rec.Code, rec.Body.String())
	}
}
