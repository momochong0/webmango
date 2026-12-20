package webman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestViewRenderEscapeFuncsAndErrors(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "app", "view", "demo.html"),
		`<h1>{{.Title}}</h1>{{title .Name}}|{{lower .Name}}|{{join .Tags ","}}|{{date .When "2006-01-02"}}|{{safeHTML .Raw}}|{{json .Tags}}|<script>{{.Bad}}</script>`)

	v := NewView(ViewConfig{}, dir)
	out, err := v.Render("demo", map[string]any{
		"Title": "<b>&</b>",
		"Name":  "webmango",
		"Tags":  []string{"a", "b"},
		"When":  time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		"Raw":   "<span>raw</span>",
		"Bad":   "<img src=x onerror=alert(1)>",
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "<h1>&lt;b&gt;&amp;&lt;/b&gt;</h1>") {
		t.Errorf("Title 未转义: %s", out)
	}
	if !strings.Contains(out, "Webmango|webmango|a,b|2026-01-02|<span>raw</span>") {
		t.Errorf("模板函数输出异常: %s", out)
	}
	if !strings.Contains(out, `[&#34;a&#34;,&#34;b&#34;]`) {
		t.Errorf("json 函数输出异常: %s", out)
	}
	// <script> 上下文中的插值会被 html/template 按 JS 字符串字面量转义（引号包裹 + \u003c 等）
	if strings.Contains(out, "<img") || !strings.Contains(out, `"\u003cimg src=x onerror=alert(1)\u003e"`) {
		t.Errorf("Bad 未转义: %s", out)
	}

	// 显式扩展名与默认扩展名均可
	data := map[string]any{"Title": "t", "Name": "webmango", "Tags": []string{"a"}, "When": time.Now(), "Raw": "", "Bad": "x"}
	if out2, err := v.Render("demo.html", data); err != nil || !strings.Contains(out2, "<h1>t</h1>") {
		t.Errorf("带扩展名渲染失败: %q %v", out2, err)
	}
	// 不存在的视图 / 非法视图名
	if _, err := v.Render("nope", nil); err == nil || !strings.Contains(err.Error(), "读取视图") {
		t.Errorf("缺失视图错误=%v", err)
	}
	for _, name := range []string{"../secret", "a/../../secret", "/etc/passwd"} {
		if _, err := v.Render(name, nil); err == nil {
			t.Errorf("非法视图名 %q 应报错", name)
		}
	}
	// 非法模板语法
	writeTestFile(t, filepath.Join(dir, "app", "view", "broken.html"), "{{.Title")
	if _, err := v.Render("broken", nil); err == nil || !strings.Contains(err.Error(), "解析视图") {
		t.Errorf("损坏模板错误=%v", err)
	}
}

func TestViewCacheBehaviour(t *testing.T) {
	dir := t.TempDir()
	tpl := filepath.Join(dir, "app", "view", "page.html")
	writeTestFile(t, tpl, "v1 {{.X}}")

	cached := NewView(ViewConfig{Cache: true}, dir)
	if out, err := cached.Render("page", map[string]any{"X": 1}); err != nil || out != "v1 1" {
		t.Fatalf("首次渲染=%q err=%v", out, err)
	}
	writeTestFile(t, tpl, "v2 {{.X}}")
	if out, _ := cached.Render("page", map[string]any{"X": 2}); out != "v1 2" {
		t.Errorf("开启缓存后修改模板不应生效: %q", out)
	}

	// 未开启缓存：每次重新读取
	uncached := NewView(ViewConfig{Cache: false}, dir)
	if out, _ := uncached.Render("page", map[string]any{"X": 3}); out != "v2 3" {
		t.Errorf("未缓存视图应读取最新内容: %q", out)
	}
	writeTestFile(t, tpl, "v3 {{.X}}")
	if out, _ := uncached.Render("page", map[string]any{"X": 4}); out != "v3 4" {
		t.Errorf("未缓存视图修改后应生效: %q", out)
	}
	// auto_reload 覆盖 cache
	auto := NewView(ViewConfig{Cache: true, AutoReload: true}, dir)
	if out, _ := auto.Render("page", map[string]any{"X": 5}); out != "v3 5" {
		t.Errorf("auto_reload 应禁用缓存: %q", out)
	}
	writeTestFile(t, tpl, "v4 {{.X}}")
	if out, _ := auto.Render("page", map[string]any{"X": 6}); out != "v4 6" {
		t.Errorf("auto_reload 视图修改后应生效: %q", out)
	}

	// 自定义扩展名（不带点）
	writeTestFile(t, filepath.Join(dir, "app", "view", "tpl.tmpl"), "tmpl {{.X}}")
	custom := NewView(ViewConfig{Ext: "tmpl"}, dir)
	if out, err := custom.Render("tpl", map[string]any{"X": "ok"}); err != nil || out != "tmpl ok" {
		t.Errorf("自定义扩展名渲染=%q err=%v", out, err)
	}
}

func TestViewRenderErrorAndAbsDir(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "views")
	writeTestFile(t, filepath.Join(abs, "a.html"), "{{.X.Y}}")
	v := NewView(ViewConfig{Dir: abs}, "") // 绝对路径
	if _, err := v.Render("a", map[string]any{"X": "not-a-map"}); err == nil || !strings.Contains(err.Error(), "渲染视图") {
		t.Errorf("执行错误应被包装: %v", err)
	}
	if _, err := os.Stat(filepath.Join(abs, "a.html")); err != nil {
		t.Fatal(err)
	}
}
