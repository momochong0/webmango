package webman

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// flipLast 翻转字符串最后一个字节（'0' <-> '1'），用于构造被篡改的签名。
func flipLast(s string) string {
	b := []byte(s)
	if b[len(b)-1] == '0' {
		b[len(b)-1] = '1'
	} else {
		b[len(b)-1] = '0'
	}
	return string(b)
}

// defaultTestConfig 是一组最小可用配置，测试可按需通过 extra 覆盖单个文件。
var defaultTestConfig = map[string]string{
	"app.yaml":        "name: test\ndebug: true\nruntime_path: runtime\n",
	"server.yaml":     "listen: http://127.0.0.1:0\ncount: 1\nreuse_port: false\ngraceful_timeout: 2\n",
	"log.yaml":        "level: error\ndir: runtime/logs\nfile: test\nconsole: false\nskip_prefixes:\n  - /api\n",
	"middleware.yaml": "global: []\n",
	"exception.yaml":  "json_prefixes:\n  - /api\ntitle: 服务异常\n",
	"session.yaml":    "driver: memory\ncookie: test_session\nlifetime: 3600\nhttp_only: true\nsame_site: lax\nsecret: test-secret\n",
}

// newTestApp 在临时目录中写入配置并调用 buildApp 构建一个完整的应用（与 worker 内构建路径一致）。
func newTestApp(t *testing.T, setup SetupFunc, routes RouteFunc, extra map[string]string) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	files := make(map[string]string, len(defaultTestConfig)+len(extra))
	for k, v := range defaultTestConfig {
		files[k] = v
	}
	for k, v := range extra {
		files[k] = v
	}
	for name, content := range files {
		writeTestFile(t, filepath.Join(dir, "config", name), content)
	}
	cfg, err := LoadConfig(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	app, _, err := buildApp(Options{Name: "test", Version: "0.0.1", BasePath: dir, Setup: setup, Routes: routes}, cfg, dir)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	// Windows 下已打开的日志文件会阻止 t.TempDir 清理，测试结束前关闭日志句柄。
	t.Cleanup(func() { _ = app.logger.Close() })
	return app, dir
}

func doRequest(app *App, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec
}
