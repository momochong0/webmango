// Package plugintest 为示例插件包的测试提供最小应用环境：
// 在临时目录写入最小配置并调用 webman.BuildApp（与 worker 启动路径一致），
// 因此插件注册、设置合并、路由编译、中间件链都会真实生效。
package plugintest

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/webman"
)

var baseConfig = map[string]string{
	"app.yaml":        "name: plugin-test\ndebug: true\nruntime_path: runtime\nplugins:\n  - '*'\n",
	"server.yaml":     "listen: http://127.0.0.1:0\ncount: 1\nreuse_port: false\ngraceful_timeout: 2\n",
	"log.yaml":        "level: error\ndir: runtime/logs\nfile: test\nconsole: false\nskip_prefixes:\n  - /api\n",
	"middleware.yaml": "global: []\n",
	"exception.yaml":  "json_prefixes:\n  - /api\ntitle: 服务异常\n",
	"session.yaml":    "driver: memory\ncookie: test_session\nlifetime: 3600\nhttp_only: true\nsame_site: lax\nsecret: test-secret\n",
}

// Option 用于定制测试应用。
type Option struct {
	Routes      func(r *webman.Router) // 额外的应用路由
	State       string                 // runtime/plugins.json 内容（可选）
	PluginsYAML string                 // 覆盖 config/plugins.yaml
	Files       map[string]string      // 相对应用根目录的额外文件（如 lang/en.json）
}

// Build 构建一个启用全部已注册插件的测试应用。
func Build(t *testing.T, pluginsYAML string, opts ...Option) *webman.App {
	t.Helper()
	dir := t.TempDir()
	files := make(map[string]string, len(baseConfig)+1)
	for k, v := range baseConfig {
		files[k] = v
	}
	if pluginsYAML != "" {
		files["plugins.yaml"] = pluginsYAML
	}
	var routes func(r *webman.Router)
	for _, o := range opts {
		if o.PluginsYAML != "" {
			files["plugins.yaml"] = o.PluginsYAML
		}
		if o.Routes != nil {
			routes = o.Routes
		}
		if o.State != "" {
			p := filepath.Join(dir, "runtime", "plugins.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatalf("mkdir runtime: %v", err)
			}
			if err := os.WriteFile(p, []byte(o.State), 0o644); err != nil {
				t.Fatalf("write state: %v", err)
			}
		}
		for rel, content := range o.Files {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", rel, err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatalf("write file %s: %v", rel, err)
			}
		}
	}
	for name, content := range files {
		full := filepath.Join(dir, "config", name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir config: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write config %s: %v", name, err)
		}
	}
	app, _, err := webman.BuildApp(webman.Options{
		Name:     "plugin-test",
		Version:  "0.0.1",
		BasePath: dir,
		Routes:   routes,
	})
	if err != nil {
		t.Fatalf("BuildApp: %v", err)
	}
	t.Cleanup(func() { _ = app.Logger().Close() })
	return app
}

// Do 发起一次测试请求。
func Do(app *webman.App, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, body)
	for k, v := range headers {
		if strings.EqualFold(k, "Host") {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec
}
