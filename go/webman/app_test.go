package webman

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func decodeBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("响应不是合法 JSON: %v; body=%q", err, string(raw))
	}
	return out
}

func TestAppResponseHelpers(t *testing.T) {
	app, dir := newTestApp(t, nil, func(r *Router) {
		r.GET("/api/json", func(c *Context) error {
			return c.JSON(http.StatusCreated, M{"hello": "世界", "raw": "<b>&</b>"})
		})
		r.GET("/text", func(c *Context) error { return c.String(http.StatusOK, "plain") })
		r.GET("/html", func(c *Context) error { return c.HTML(http.StatusOK, "<h1>hi</h1>") })
		r.GET("/xml", func(c *Context) error {
			return c.XML(http.StatusOK, struct {
				XMLName xml.Name `xml:"ping"`
				OK      bool     `xml:"ok"`
			}{OK: true})
		})
		r.GET("/redirect", func(c *Context) error { return c.Redirect(http.StatusFound, "/target") })
		r.GET("/empty", func(c *Context) error { return c.NoContent() })
		r.GET("/status", func(c *Context) error {
			return c.Status(http.StatusAccepted).WithHeader("X-Custom", "1").String(http.StatusAccepted, "accepted")
		})
		r.GET("/file", func(c *Context) error {
			return c.File(c.App().RootDir() + "/public/data.txt")
		})
		r.GET("/download", func(c *Context) error {
			return c.Download(c.App().RootDir()+"/public/data.txt", "报告.txt")
		})
		r.GET("/file-missing", func(c *Context) error {
			return c.File(c.App().RootDir() + "/public/none.txt")
		})
	}, nil)
	writeTestFile(t, dir+"/public/data.txt", "file-content")

	rec := doRequest(app, "GET", "/api/json", nil, nil)
	if rec.Code != http.StatusCreated || rec.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("JSON 响应头异常: %d %v", rec.Code, rec.Header())
	}
	if rec.Body.String() != `{"hello":"世界","raw":"<b>&</b>"}` {
		t.Fatalf("JSON 响应体异常: %q", rec.Body.String())
	}

	rec = doRequest(app, "GET", "/text", nil, nil)
	if rec.Body.String() != "plain" || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" || rec.Header().Get("Content-Length") != "5" {
		t.Fatalf("String 响应异常: %q %v", rec.Body.String(), rec.Header())
	}
	rec = doRequest(app, "GET", "/html", nil, nil)
	if rec.Body.String() != "<h1>hi</h1>" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("HTML 响应异常: %q", rec.Body.String())
	}
	rec = doRequest(app, "GET", "/xml", nil, nil)
	if rec.Body.String() != "<ping><ok>true</ok></ping>" || rec.Header().Get("Content-Type") != "application/xml; charset=utf-8" {
		t.Fatalf("XML 响应异常: %q", rec.Body.String())
	}
	rec = doRequest(app, "GET", "/redirect", nil, nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/target" || rec.Body.Len() != 0 {
		t.Fatalf("Redirect 响应异常: %d %v", rec.Code, rec.Header())
	}
	rec = doRequest(app, "GET", "/empty", nil, nil)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "" {
		t.Fatalf("NoContent 响应异常: %d %q ct=%q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
	}
	rec = doRequest(app, "GET", "/status", nil, nil)
	if rec.Code != http.StatusAccepted || rec.Header().Get("X-Custom") != "1" || rec.Body.String() != "accepted" {
		t.Fatalf("Status/WithHeader 响应异常: %d %v", rec.Code, rec.Header())
	}

	// HEAD 回退到 GET：状态码与长度正确，但不写响应体
	rec = doRequest(app, "HEAD", "/text", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") != "5" || rec.Body.Len() != 0 {
		t.Fatalf("HEAD 响应异常: %d %v body=%q", rec.Code, rec.Header(), rec.Body.String())
	}

	// 文件与下载（raw 直写路径）
	rec = doRequest(app, "GET", "/file", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "file-content" {
		t.Fatalf("File 响应异常: %d %q", rec.Code, rec.Body.String())
	}
	rec = doRequest(app, "GET", "/download", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") || rec.Body.String() != "file-content" {
		t.Fatalf("Download 响应异常: %d %v", rec.Code, rec.Header())
	}
	rec = doRequest(app, "GET", "/file-missing", nil, nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "文件不存在") {
		t.Fatalf("缺失文件应 404: %d %s", rec.Code, rec.Body.String())
	}

	// 默认 404：HTML 页面（非 /api）与 JSON（/api 前缀）
	rec = doRequest(app, "GET", "/no/such/page", nil, nil)
	if rec.Code != http.StatusNotFound || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(rec.Body.String(), "页面不存在") {
		t.Fatalf("HTML 404 异常: %d %q", rec.Code, rec.Body.String())
	}
	rec = doRequest(app, "GET", "/api/no/such", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("JSON 404 状态码异常: %d", rec.Code)
	}
	body := decodeBody(t, rec.Body.Bytes())
	if body["code"].(float64) != 404 || body["message"] != "页面不存在" {
		t.Fatalf("JSON 404 响应体异常: %v", body)
	}
}

func TestAppRequestHelpers(t *testing.T) {
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/p/{id}", func(c *Context) error {
			return c.JSON(http.StatusOK, M{
				"method":  c.Method(),
				"path":    c.Path(),
				"uri":     c.URI(),
				"host":    c.Host(),
				"absent":  c.Header("X-Absent", "def"),
				"given":   c.Header("X-Given"),
				"param":   c.Param("id"),
				"q":       c.Query("q", "dq"),
				"n":       c.QueryInt("n", 5),
				"cookie":  c.Cookie("fk"),
				"ip":      c.ClientIP(),
				"wants":   c.WantsJSON(),
				"session": c.Session() != nil,
			})
		})
		r.POST("/input", func(c *Context) error {
			return c.String(http.StatusOK, c.Input("name")+"|"+c.Input("missing", "def")+"|"+c.Post("name")+"|"+c.Query("q"))
		})
	}, nil)

	rec := doRequest(app, "GET", "/p/42?q=hello&n=7", nil, map[string]string{
		"X-Given":         "g",
		"Cookie":          "fk=fv",
		"X-Forwarded-For": "1.2.3.4, 5.6.7.8",
		"Accept":          "application/json",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("请求助手路由异常: %d %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec.Body.Bytes())
	want := map[string]any{
		"method": "GET", "path": "/p/42", "uri": "/p/42?q=hello&n=7", "host": "example.com",
		"absent": "def", "given": "g", "param": "42", "q": "hello", "n": float64(7),
		"cookie": "fv", "ip": "1.2.3.4", "wants": true, "session": true,
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("字段 %s = %v，期望 %v", k, body[k], v)
		}
	}

	// 默认值
	rec = doRequest(app, "GET", "/p/9", nil, nil)
	body = decodeBody(t, rec.Body.Bytes())
	if body["q"] != "dq" || body["n"].(float64) != 5 || body["wants"] != false || body["absent"] != "def" {
		t.Fatalf("默认值不符: %v", body)
	}

	// Input 优先表单，其次查询
	rec = doRequest(app, "POST", "/input?q=qq&name=from-query", strings.NewReader("name=from-form"), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	if got := rec.Body.String(); got != "from-form|def|from-form|qq" {
		t.Fatalf("Input 结果异常: %q", got)
	}
}

type bindMeta struct {
	Tag string `form:"tag" json:"tag"`
}

type bindPayload struct {
	Name   string   `form:"name" json:"name"`
	Age    int      `form:"age" json:"age"`
	Score  float64  `form:"score" json:"score"`
	Active bool     `form:"active" json:"active"`
	Tags   []string `form:"tags" json:"tags"`
	Ref    *string  `form:"ref" json:"ref"`
	Skip   string   `form:"-" json:"-"`
	Meta   bindMeta
}

func bindEcho(c *Context, p bindPayload, err error) error {
	if err != nil {
		return err
	}
	ref := ""
	if p.Ref != nil {
		ref = *p.Ref
	}
	return c.JSON(http.StatusOK, M{
		"name": p.Name, "age": p.Age, "score": p.Score, "active": p.Active,
		"tags": p.Tags, "ref": ref, "skip": p.Skip, "tag": p.Meta.Tag,
	})
}

func TestAppBinding(t *testing.T) {
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.POST("/bind", func(c *Context) error {
			var p bindPayload
			return bindEcho(c, p, c.Bind(&p))
		})
		r.POST("/bind-json", func(c *Context) error {
			var p bindPayload
			return bindEcho(c, p, c.BindJSON(&p))
		})
		r.GET("/bind-query", func(c *Context) error {
			var p bindPayload
			return bindEcho(c, p, c.BindQuery(&p))
		})
	}, nil)

	// JSON 绑定
	raw := `{"name":"张三","age":30,"score":9.5,"active":true,"tags":["a","b"],"ref":"r1","skip":"ignored","meta":{"tag":"t1"}}`
	rec := doRequest(app, "POST", "/bind", strings.NewReader(raw), map[string]string{"Content-Type": "application/json; charset=utf-8"})
	if rec.Code != http.StatusOK {
		t.Fatalf("JSON 绑定失败: %d %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec.Body.Bytes())
	if body["name"] != "张三" || body["age"].(float64) != 30 || body["score"].(float64) != 9.5 || body["active"] != true || body["ref"] != "r1" || body["skip"] != "" {
		t.Fatalf("JSON 绑定结果异常: %v", body)
	}
	if tags := body["tags"].([]any); len(tags) != 2 || tags[0] != "a" || tags[1] != "b" {
		t.Fatalf("JSON 切片绑定异常: %v", body["tags"])
	}
	// Bind 对空 JSON 请求体是 no-op
	rec = doRequest(app, "POST", "/bind", strings.NewReader(""), map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK || decodeBody(t, rec.Body.Bytes())["name"] != "" {
		t.Fatalf("空 JSON 请求体应绑定为零值: %d %s", rec.Code, rec.Body.String())
	}
	// BindJSON 对空请求体报 400
	rec = doRequest(app, "POST", "/bind-json", strings.NewReader("  "), map[string]string{"Content-Type": "application/json", "Accept": "application/json"})
	if rec.Code != http.StatusBadRequest || decodeBody(t, rec.Body.Bytes())["message"] != "请求体不能为空" {
		t.Fatalf("BindJSON 空请求体异常: %d %s", rec.Code, rec.Body.String())
	}
	// 非法 JSON → 400
	rec = doRequest(app, "POST", "/bind", strings.NewReader(`{"name":`), map[string]string{"Content-Type": "application/json", "Accept": "application/json"})
	if rec.Code != http.StatusBadRequest || decodeBody(t, rec.Body.Bytes())["message"] != "JSON 格式错误" {
		t.Fatalf("非法 JSON 应 400: %d %s", rec.Code, rec.Body.String())
	}

	// 表单绑定：标量、布尔、浮点、切片、指针、嵌套结构体、忽略字段
	form := url.Values{}
	form.Set("name", "李四")
	form.Set("age", "20")
	form.Set("score", "1.25")
	form.Set("active", "true")
	form.Add("tags", "x")
	form.Add("tags", "y")
	form.Set("ref", "rr")
	form.Set("tag", "t1")
	form.Set("skip", "ignored")
	rec = doRequest(app, "POST", "/bind", strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if rec.Code != http.StatusOK {
		t.Fatalf("表单绑定失败: %d %s", rec.Code, rec.Body.String())
	}
	body = decodeBody(t, rec.Body.Bytes())
	if body["name"] != "李四" || body["age"].(float64) != 20 || body["score"].(float64) != 1.25 || body["active"] != true || body["ref"] != "rr" || body["tag"] != "t1" || body["skip"] != "" {
		t.Fatalf("表单绑定结果异常: %v", body)
	}
	if tags := body["tags"].([]any); len(tags) != 2 || tags[0] != "x" || tags[1] != "y" {
		t.Fatalf("表单切片绑定异常: %v", body["tags"])
	}
	// 非法整数 → 400 且带字段名
	rec = doRequest(app, "POST", "/bind", strings.NewReader("age=abc"), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
	if rec.Code != http.StatusBadRequest || !strings.Contains(decodeBody(t, rec.Body.Bytes())["message"].(string), "age") && !strings.Contains(decodeBody(t, rec.Body.Bytes())["message"].(string), "Age") {
		t.Fatalf("非法整数应 400 并提示字段: %d %s", rec.Code, rec.Body.String())
	}

	// 查询参数绑定
	rec = doRequest(app, "GET", "/bind-query?name=q&age=3&active=1&tags=m&tags=n", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("查询绑定失败: %d %s", rec.Code, rec.Body.String())
	}
	body = decodeBody(t, rec.Body.Bytes())
	if body["name"] != "q" || body["age"].(float64) != 3 || body["active"] != true {
		t.Fatalf("查询绑定结果异常: %v", body)
	}
}

func TestAppSessionFlow(t *testing.T) {
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/login", func(c *Context) error {
			s := c.Session()
			s.Set("user", "admin")
			return c.JSON(http.StatusOK, M{"sid": s.ID()})
		})
		r.GET("/me", func(c *Context) error {
			s := c.Session()
			return c.JSON(http.StatusOK, M{"user": s.String("user"), "has": s.Has("user"), "sid": s.ID(), "all": s.All()})
		})
		r.GET("/touch", func(c *Context) error {
			s := c.Session()
			s.Set("touched", true)
			return c.JSON(http.StatusOK, M{"has_user": s.Has("user"), "sid": s.ID()})
		})
		r.POST("/logout", func(c *Context) error {
			c.Session().Destroy()
			return c.JSON(http.StatusOK, M{"ok": true})
		})
		r.GET("/plain", func(c *Context) error { return c.String(http.StatusOK, "ok") })
	}, nil)

	findCookie := func(rec interface{ Result() *http.Response }, name string) *http.Cookie {
		for _, ck := range rec.Result().Cookies() {
			if ck.Name == name {
				return ck
			}
		}
		return nil
	}

	// 未使用 Session 的请求不应下发 Cookie
	rec := doRequest(app, "GET", "/plain", nil, nil)
	if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("未使用 Session 的请求不应 Set-Cookie: %v", rec.Result().Cookies())
	}

	// 登录：写入 Session 并下发带 HMAC 签名的 Cookie
	rec = doRequest(app, "GET", "/login", nil, nil)
	ck := findCookie(rec, "test_session")
	if ck == nil {
		t.Fatal("登录后未下发 Session Cookie")
	}
	sid := decodeBody(t, rec.Body.Bytes())["sid"].(string)
	if len(sid) != 32 {
		t.Fatalf("Session ID 长度异常: %q", sid)
	}
	parts := strings.Split(ck.Value, ".")
	if len(parts) != 2 || parts[0] != sid || len(parts[1]) != 16 {
		t.Fatalf("Cookie 值应为 <sid>.<16位签名>: %q", ck.Value)
	}
	if !ck.HttpOnly || ck.Path != "/" || ck.MaxAge != 3600 || ck.SameSite != http.SameSiteLaxMode || ck.Secure {
		t.Fatalf("Cookie 属性异常: %+v", ck)
	}

	// 携带 Cookie 读取会话
	rec = doRequest(app, "GET", "/me", nil, map[string]string{"Cookie": "test_session=" + ck.Value})
	body := decodeBody(t, rec.Body.Bytes())
	if body["user"] != "admin" || body["has"] != true || body["sid"] != sid {
		t.Fatalf("携带 Cookie 未读到会话数据: %v", body)
	}

	// 篡改签名：Cookie 被丢弃，分配新会话且没有数据
	tampered := ck.Value[:len(ck.Value)-1] + "0"
	if tampered == ck.Value {
		tampered = ck.Value[:len(ck.Value)-1] + "1"
	}
	rec = doRequest(app, "GET", "/me", nil, map[string]string{"Cookie": "test_session=" + tampered})
	body = decodeBody(t, rec.Body.Bytes())
	if body["user"] != "" || body["has"] != false || body["sid"] == sid {
		t.Fatalf("篡改的 Cookie 不应被接受: %v", body)
	}
	// 伪造无签名 ID 同样无效
	rec = doRequest(app, "GET", "/touch", nil, map[string]string{"Cookie": "test_session=" + sid})
	body = decodeBody(t, rec.Body.Bytes())
	if body["has_user"] != false || body["sid"] == sid {
		t.Fatalf("无签名 Session ID 不应被接受: %v", body)
	}
	// 新会话写入数据后应下发新的签名 Cookie
	ck2 := findCookie(rec, "test_session")
	if ck2 == nil || ck2.Value == ck.Value {
		t.Fatalf("新会话写入数据后应下发新 Cookie: %+v", ck2)
	}

	// 退出登录：销毁服务端数据并清除浏览器 Cookie
	rec = doRequest(app, "POST", "/logout", nil, map[string]string{"Cookie": "test_session=" + ck.Value})
	cleared := findCookie(rec, "test_session")
	if cleared == nil || cleared.Value != "" || cleared.MaxAge >= 0 {
		t.Fatalf("退出登录应清除 Cookie: %+v", cleared)
	}
	// 旧 Cookie 已无法读取数据
	rec = doRequest(app, "GET", "/me", nil, map[string]string{"Cookie": "test_session=" + ck.Value})
	body = decodeBody(t, rec.Body.Bytes())
	if body["has"] != false || body["user"] != "" {
		t.Fatalf("退出登录后旧 Cookie 仍能读取数据: %v", body)
	}
}

func TestAppMiddlewareOrderAndShortCircuit(t *testing.T) {
	var mu sync.Mutex
	var trace []string
	mw := func(name string) Middleware {
		return func(next Handler) Handler {
			return func(c *Context) error {
				mu.Lock()
				trace = append(trace, "enter:"+name)
				mu.Unlock()
				err := next(c)
				mu.Lock()
				trace = append(trace, "exit:"+name)
				mu.Unlock()
				c.WithHeader("X-"+name, "after")
				return err
			}
		}
	}
	var reached int32
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/api/order", func(c *Context) error {
			mu.Lock()
			trace = append(trace, "handler")
			mu.Unlock()
			return c.JSON(http.StatusOK, M{"ok": true})
		}, mw("a"), mw("b"), mw("c"))
		r.GET("/api/gate", func(c *Context) error {
			atomic.AddInt32(&reached, 1)
			return c.String(http.StatusOK, "secret")
		}, mw("a"), func(next Handler) Handler {
			return func(c *Context) error {
				mu.Lock()
				trace = append(trace, "gate")
				mu.Unlock()
				return Forbidden("禁止访问")
			}
		})
	}, nil)

	rec := doRequest(app, "GET", "/api/order", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("order 状态码异常: %d", rec.Code)
	}
	want := "enter:a,enter:b,enter:c,handler,exit:c,exit:b,exit:a"
	if got := strings.Join(trace, ","); got != want {
		t.Fatalf("洋葱模型执行顺序异常: %s", got)
	}
	// next 返回后设置的响应头也能写入响应
	for _, name := range []string{"a", "b", "c"} {
		if rec.Header().Get("X-"+name) != "after" {
			t.Errorf("缺少中间件后置响应头 X-%s: %v", name, rec.Header())
		}
	}

	// 短路：gate 不调用 next，handler 不执行；外层 a 仍会收到返回并执行后半段
	trace = nil
	rec = doRequest(app, "GET", "/api/gate", nil, map[string]string{"Accept": "application/json"})
	if rec.Code != http.StatusForbidden || atomic.LoadInt32(&reached) != 0 {
		t.Fatalf("短路失败: code=%d reached=%d", rec.Code, reached)
	}
	if got := strings.Join(trace, ","); got != "enter:a,gate,exit:a" {
		t.Fatalf("短路时的执行顺序异常: %s", got)
	}
	body := decodeBody(t, rec.Body.Bytes())
	if body["code"].(float64) != 403 || body["message"] != "禁止访问" {
		t.Fatalf("短路错误响应异常: %v", body)
	}
	if rec.Header().Get("X-a") != "after" {
		t.Fatalf("外层中间件后置逻辑未执行: %v", rec.Header())
	}
}

func TestAppGlobalCORS(t *testing.T) {
	extra := map[string]string{
		"middleware.yaml": "global:\n  - cors\ncors:\n  allow_origins:\n    - https://ok.example\n  allow_credentials: true\n  expose_headers:\n    - X-Total\n  max_age: 600\n",
	}
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/api/ping", func(c *Context) error {
			c.WithHeader("X-Total", "3")
			return c.String(http.StatusOK, "pong")
		})
	}, extra)

	// 允许的来源：正常响应带 CORS 头
	rec := doRequest(app, "GET", "/api/ping", nil, map[string]string{"Origin": "https://ok.example"})
	if rec.Code != http.StatusOK || rec.Body.String() != "pong" {
		t.Fatalf("CORS 普通请求异常: %d %q", rec.Code, rec.Body.String())
	}
	h := rec.Header()
	if h.Get("Access-Control-Allow-Origin") != "https://ok.example" || h.Get("Access-Control-Allow-Credentials") != "true" ||
		h.Get("Access-Control-Expose-Headers") != "X-Total" || h.Get("Vary") != "Origin" {
		t.Fatalf("CORS 响应头异常: %v", h)
	}
	// 未允许的来源：不带 CORS 头，但请求本身正常
	rec = doRequest(app, "GET", "/api/ping", nil, map[string]string{"Origin": "https://bad.example"})
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("未允许来源不应带 CORS 头: %d %v", rec.Code, rec.Header())
	}
	// 预检请求：204 且不进入业务处理器
	req := httptest.NewRequest(http.MethodOptions, "/api/ping", nil)
	req.Header.Set("Origin", "https://ok.example")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec = serveReq(app, req)
	h = rec.Header()
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("预检响应异常: %d %q", rec.Code, rec.Body.String())
	}
	if h.Get("Access-Control-Allow-Origin") != "https://ok.example" ||
		!strings.Contains(h.Get("Access-Control-Allow-Methods"), "POST") ||
		h.Get("Access-Control-Max-Age") != "600" || h.Get("Access-Control-Allow-Credentials") != "true" ||
		!strings.Contains(h.Get("Vary"), "Access-Control-Request-Method") {
		t.Fatalf("预检响应头异常: %v", h)
	}
	// 404 兜底链同样经过全局 CORS 中间件
	rec = doRequest(app, "GET", "/missing", nil, map[string]string{"Origin": "https://ok.example"})
	if rec.Code != http.StatusNotFound || rec.Header().Get("Access-Control-Allow-Origin") != "https://ok.example" {
		t.Fatalf("404 未经过全局 CORS: %d %v", rec.Code, rec.Header())
	}
	// 405 同样经过全局中间件
	rec = doRequest(app, "DELETE", "/api/ping", nil, map[string]string{"Origin": "https://ok.example", "Accept": "application/json"})
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" || rec.Header().Get("Access-Control-Allow-Origin") != "https://ok.example" {
		t.Fatalf("405 响应异常: %d %v", rec.Code, rec.Header())
	}
}

func serveReq(app *App, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec
}

func TestAppStaticMiddleware(t *testing.T) {
	extra := map[string]string{
		"middleware.yaml": "global:\n  - cors\n  - static\n",
		"static.yaml":     "enable: true\nprefix: /static\ndir: public\nmax_age: 3600\nnot_exists: ignore\n",
	}
	app, dir := newTestApp(t, nil, func(r *Router) {
		r.GET("/static/route-hit", func(c *Context) error { return c.String(http.StatusOK, "route") })
	}, extra)
	writeTestFile(t, dir+"/public/hello.txt", "static-content")
	writeTestFile(t, dir+"/secret.txt", "top-secret")
	writeTestFile(t, dir+"/public/route-hit", "file-first")

	rec := doRequest(app, "GET", "/static/hello.txt", nil, map[string]string{"Origin": "https://cors.example"})
	if rec.Code != http.StatusOK || rec.Body.String() != "static-content" {
		t.Fatalf("静态文件未命中: %d %q", rec.Code, rec.Body.String())
	}
	h := rec.Header()
	if h.Get("Cache-Control") != "public, max-age=3600" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("静态文件响应头异常: %v", h)
	}
	// 位于外层 CORS 中间件的内侧：raw(File) 响应也应带上 CORS 头
	if h.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("静态文件响应缺少 CORS 头（raw 响应头丢失）: %v", h)
	}
	// HEAD 静态文件：只有头，没有体
	rec = doRequest(app, "HEAD", "/static/hello.txt", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != "14" {
		t.Fatalf("HEAD 静态文件异常: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	// 中间件先于路由：同名路径优先返回静态文件
	rec = doRequest(app, "GET", "/static/route-hit", nil, nil)
	if rec.Body.String() != "file-first" {
		t.Fatalf("静态文件应优先于同名路由: %q", rec.Body.String())
	}
	// 目录穿越：不得读取 public 目录之外的文件
	for _, target := range []string{"/static/../secret.txt", "/static/%2e%2e/secret.txt", "/static/..%2fsecret.txt"} {
		rec = doRequest(app, "GET", target, nil, nil)
		if strings.Contains(rec.Body.String(), "top-secret") {
			t.Fatalf("目录穿越漏洞: %s 读到了 secret.txt", target)
		}
	}
	// 不存在的静态文件：not_exists=ignore 交给后续路由处理
	rec = doRequest(app, "GET", "/static/none.txt", nil, nil)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "static-content") {
		t.Fatalf("缺失静态文件应回落 404: %d %s", rec.Code, rec.Body.String())
	}

	// not_exists=deny：直接返回 404，不再进入路由
	extra2 := map[string]string{
		"middleware.yaml": "global:\n  - static\n",
		"static.yaml":     "enable: true\nprefix: /static\ndir: public\nnot_exists: deny\n",
	}
	app2, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/static/route-hit", func(c *Context) error { return c.String(http.StatusOK, "route") })
	}, extra2)
	if rec := doRequest(app2, "GET", "/static/route-hit", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("deny 模式应直接 404: %d %q", rec.Code, rec.Body.String())
	}

	// 未启用静态中间件：直接走路由
	extra3 := map[string]string{
		"middleware.yaml": "global:\n  - static\n",
		"static.yaml":     "enable: false\nprefix: /static\ndir: public\n",
	}
	app3, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/static/hello.txt", func(c *Context) error { return c.String(http.StatusOK, "route") })
	}, extra3)
	if rec := doRequest(app3, "GET", "/static/hello.txt", nil, nil); rec.Body.String() != "route" {
		t.Fatalf("禁用静态中间件后应由路由处理: %q", rec.Body.String())
	}
}

func TestAppBodyLimit(t *testing.T) {
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.POST("/api/body", func(c *Context) error {
			b, err := c.Body()
			if err != nil {
				return err
			}
			return c.String(http.StatusOK, string(b))
		}, BodyLimit(8))
	}, nil)
	rec := doRequest(app, "POST", "/api/body", strings.NewReader("12345678"), nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "12345678" {
		t.Fatalf("未超限请求异常: %d %q", rec.Code, rec.Body.String())
	}
	rec = doRequest(app, "POST", "/api/body", strings.NewReader("1234567890"), nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限请求应返回 413: %d %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec.Body.Bytes())
	if body["code"].(float64) != 413 || body["message"] != "请求体过大" {
		t.Fatalf("413 响应体异常: %v", body)
	}
}

func TestAppPanicRecoveryAndErrorRendering(t *testing.T) {
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/panic", func(c *Context) error { panic("boom-panic") })
		r.GET("/api/panic", func(c *Context) error { panic("boom-json") })
		r.GET("/ok", func(c *Context) error { return c.String(http.StatusOK, "ok") })
		r.GET("/api/bad", func(c *Context) error { return BadRequest("参数错误") })
		r.GET("/api/missing", func(c *Context) error { return NotFound("资源不存在") })
		r.GET("/teapot", func(c *Context) error { return NewError(http.StatusTeapot, "我是茶壶", M{"hint": "short"}) })
		r.GET("/plain-bad", func(c *Context) error { return BadRequest("非 API 错误") })
	}, nil)

	// 非 /api 路径的 panic：HTML 错误页；debug 模式下包含 panic 信息
	rec := doRequest(app, "GET", "/panic", nil, nil)
	if rec.Code != http.StatusInternalServerError || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("panic HTML 响应异常: %d %v", rec.Code, rec.Header())
	}
	if !strings.Contains(rec.Body.String(), "服务器内部错误") || !strings.Contains(rec.Body.String(), "boom-panic") {
		t.Fatalf("HTML 错误页内容异常: %s", rec.Body.String())
	}
	// /api 路径的 panic：JSON 500
	rec = doRequest(app, "GET", "/api/panic", nil, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic JSON 状态码异常: %d", rec.Code)
	}
	body := decodeBody(t, rec.Body.Bytes())
	if body["code"].(float64) != 500 || body["message"] != "服务器内部错误" || !strings.Contains(body["error"].(string), "boom-json") {
		t.Fatalf("panic JSON 响应体异常: %v", body)
	}
	// 常驻进程：panic 之后仍可继续处理请求，且上下文无残留
	if rec := doRequest(app, "GET", "/ok", nil, nil); rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("panic 后服务不可用: %d %q", rec.Code, rec.Body.String())
	}
	if rec := doRequest(app, "GET", "/ok", nil, nil); rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("上下文复用时响应头残留: %v", rec.Header())
	}

	// HTTPError：/api 前缀固定 JSON
	rec = doRequest(app, "GET", "/api/bad", nil, nil)
	body = decodeBody(t, rec.Body.Bytes())
	if rec.Code != http.StatusBadRequest || body["code"].(float64) != 400 || body["message"] != "参数错误" {
		t.Fatalf("BadRequest 渲染异常: %d %s", rec.Code, rec.Body.String())
	}
	if _, has := body["error"]; has {
		t.Fatalf("HTTPError 无底层原因时不应输出 error 字段: %v", body)
	}
	rec = doRequest(app, "GET", "/api/missing", nil, nil)
	body = decodeBody(t, rec.Body.Bytes())
	if rec.Code != http.StatusNotFound || body["message"] != "资源不存在" {
		t.Fatalf("NotFound 渲染异常: %d %s", rec.Code, rec.Body.String())
	}
	// 带 Data 的错误
	rec = doRequest(app, "GET", "/teapot", nil, map[string]string{"Accept": "application/json"})
	body = decodeBody(t, rec.Body.Bytes())
	if rec.Code != http.StatusTeapot || body["data"].(map[string]any)["hint"] != "short" {
		t.Fatalf("HTTPError Data 渲染异常: %d %v", rec.Code, body)
	}
	// 非 /api 路径：HTML 错误页
	rec = doRequest(app, "GET", "/plain-bad", nil, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "非 API 错误") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("非 API 错误页异常: %d %q", rec.Code, rec.Body.String())
	}
	// X-Requested-With: XMLHttpRequest 也视为期望 JSON
	rec = doRequest(app, "GET", "/plain-bad", nil, map[string]string{"X-Requested-With": "XMLHttpRequest"})
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("XHR 请求应返回 JSON: %v", rec.Header())
	}

	// debug=false：响应中不泄露错误细节
	appProd, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/api/panic", func(c *Context) error { panic("secret-detail") })
	}, map[string]string{"app.yaml": "name: test\ndebug: false\nruntime_path: runtime\n"})
	rec = doRequest(appProd, "GET", "/api/panic", nil, nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "secret-detail") {
		t.Fatalf("生产模式不应泄露 panic 细节: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAppViewAndUpload(t *testing.T) {
	app, dir := newTestApp(t, nil, func(r *Router) {
		r.GET("/view", func(c *Context) error {
			return c.View("home/index", M{"Title": "<b>T</b>", "Raw": "<script>x</script>", "List": []string{"a", "b"}})
		})
		r.GET("/view-missing", func(c *Context) error { return c.View("home/none", nil) })
		r.POST("/upload", func(c *Context) error {
			fh, err := c.UploadFile("file")
			if err != nil {
				return err
			}
			dst := c.App().RuntimeDir() + "/uploads/" + fh.Filename
			if err := c.SaveUploadedFile(fh, dst); err != nil {
				return InternalError("保存失败").withErr(err)
			}
			return c.JSON(http.StatusOK, M{"name": fh.Filename, "size": fh.Size})
		})
	}, nil)
	writeTestFile(t, dir+"/app/view/home/index.html", `<h1>{{.Title}}</h1><div>{{.Raw}}</div><ul>{{range .List}}<li>{{.}}</li>{{end}}</ul><p>{{upper "ok"}}</p>`)

	rec := doRequest(app, "GET", "/view", nil, nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("视图渲染状态异常: %d %v", rec.Code, rec.Header())
	}
	html := rec.Body.String()
	if strings.Contains(html, "<script>") || strings.Contains(html, "<b>T</b>") {
		t.Fatalf("视图未对输出做 HTML 转义: %s", html)
	}
	if !strings.Contains(html, "&lt;script&gt;x&lt;/script&gt;") || !strings.Contains(html, "<li>a</li><li>b</li>") || !strings.Contains(html, "<p>OK</p>") {
		t.Fatalf("视图输出异常: %s", html)
	}
	// 视图不存在 → 500
	rec = doRequest(app, "GET", "/view-missing", nil, map[string]string{"Accept": "application/json"})
	if rec.Code != http.StatusInternalServerError || decodeBody(t, rec.Body.Bytes())["message"] != "视图渲染失败" {
		t.Fatalf("缺失视图应返回 500: %d %s", rec.Code, rec.Body.String())
	}

	// 文件上传
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "note.txt")
	_, _ = io.WriteString(fw, "hello upload")
	_ = mw.Close()
	rec = doRequest(app, "POST", "/upload", &buf, map[string]string{"Content-Type": mw.FormDataContentType()})
	if rec.Code != http.StatusOK {
		t.Fatalf("上传失败: %d %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec.Body.Bytes())
	if body["name"] != "note.txt" || body["size"].(float64) != 12 {
		t.Fatalf("上传响应异常: %v", body)
	}
	saved, err := os.ReadFile(dir + "/runtime/uploads/note.txt")
	if err != nil || string(saved) != "hello upload" {
		t.Fatalf("上传文件内容异常: %q err=%v", string(saved), err)
	}
	// 缺少文件字段 → 400
	rec = doRequest(app, "POST", "/upload", strings.NewReader("x"), map[string]string{"Content-Type": "multipart/form-data; boundary=xxx", "Accept": "application/json"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("无文件字段应 400: %d %s", rec.Code, rec.Body.String())
	}
}

type greetingService struct {
	Prefix string
}

func TestAppContainerEventsAndSetup(t *testing.T) {
	var created int32
	var mu sync.Mutex
	var events []string
	var aliasCalled int32

	app, _ := newTestApp(t,
		func(rt *Runtime) error {
			RegisterMiddleware("test.tag", func(next Handler) Handler {
				return func(c *Context) error {
					atomic.AddInt32(&aliasCalled, 1)
					c.WithHeader("X-Alias", "on")
					return next(c)
				}
			})
			rt.Container().Bind("svc.greeting", func(c *Container) (any, error) {
				atomic.AddInt32(&created, 1)
				return &greetingService{Prefix: "hello"}, nil
			})
			Set[*greetingService](&greetingService{Prefix: "typed"})
			rt.Events().On("user.created", func(payload any) {
				mu.Lock()
				events = append(events, payload.(string))
				mu.Unlock()
			})
			rt.Events().On("user.created", func(payload any) {
				mu.Lock()
				events = append(events, "second:"+payload.(string))
				mu.Unlock()
			})
			return nil
		},
		func(r *Router) {
			r.GET("/api/greet/{name}", func(c *Context) error {
				v, err := c.Container().Get("svc.greeting")
				if err != nil {
					return err
				}
				svc := v.(*greetingService)
				typed := MustResolve[*greetingService]()
				c.App().Events().Emit("user.created", c.Param("name"))
				return c.JSON(http.StatusOK, M{"msg": svc.Prefix + " " + c.Param("name"), "typed": typed.Prefix})
			}, MustMiddleware("test.tag"))
			r.GET("/api/missing-dep", func(c *Context) error {
				_, err := c.Container().Get("nothing")
				return err
			})
			r.GET("/api/service", func(c *Context) error {
				v, _ := c.Container().Get("svc.greeting")
				return c.String(http.StatusOK, v.(*greetingService).Prefix)
			})
		}, nil)

	rec := doRequest(app, "GET", "/api/greet/webmango", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("DI/事件路由异常: %d %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec.Body.Bytes())
	if body["msg"] != "hello webmango" || body["typed"] != "typed" {
		t.Fatalf("容器解析结果异常: %v", body)
	}
	if rec.Header().Get("X-Alias") != "on" {
		t.Fatalf("Setup 注册的中间件别名未生效: %v", rec.Header())
	}
	// 再次请求：单例只创建一次
	doRequest(app, "GET", "/api/greet/again", nil, nil)
	if atomic.LoadInt32(&created) != 1 {
		t.Fatalf("单例工厂被调用了 %d 次，期望 1 次", created)
	}
	if atomic.LoadInt32(&aliasCalled) != 2 {
		t.Fatalf("别名中间件调用次数异常: %d", aliasCalled)
	}
	// 事件按注册顺序同步触发
	mu.Lock()
	got := strings.Join(events, ",")
	mu.Unlock()
	if got != "webmango,second:webmango,again,second:again" {
		t.Fatalf("事件触发顺序异常: %s", got)
	}
	if app.Events().Count("user.created") != 2 {
		t.Fatalf("监听器计数异常: %d", app.Events().Count("user.created"))
	}
	// 解析不存在的依赖返回错误（经 renderError 渲染为 500 JSON）
	rec = doRequest(app, "GET", "/api/missing-dep", nil, nil)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "nothing") {
		t.Fatalf("缺失依赖错误异常: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAppPluginLoadingAndFilter(t *testing.T) {
	pluginMu.Lock()
	saved := append([]*Plugin(nil), plugins...)
	plugins = nil
	pluginMu.Unlock()
	defer func() {
		pluginMu.Lock()
		plugins = saved
		pluginMu.Unlock()
	}()

	var order []string
	RegisterPlugin(&Plugin{Name: "test-plugin-a", Init: func(a *App) error {
		order = append(order, "a")
		a.AddPluginRoutes(func(r *Router) {
			r.GET("/api/plugin/a", func(c *Context) error { return c.String(http.StatusOK, "plugin-a") })
		})
		return nil
	}})
	RegisterPlugin(&Plugin{Name: "test-plugin-b", Init: func(a *App) error {
		order = append(order, "b")
		a.AddPluginRoutes(func(r *Router) {
			r.GET("/api/plugin/b", func(c *Context) error { return c.String(http.StatusOK, "plugin-b") })
		})
		return nil
	}})

	// 仅启用 test-plugin-a：按注册顺序过滤加载，插件路由先于应用路由注册
	app, _ := newTestApp(t, nil, func(r *Router) {
		order = append(order, "routes")
		// 应用路由可以覆盖插件路由（后注册覆盖同 path+method 会 panic，这里用不同路径验证顺序）
		r.GET("/api/app", func(c *Context) error { return c.String(http.StatusOK, "app") })
	}, map[string]string{
		"app.yaml": "name: test\ndebug: true\nruntime_path: runtime\nplugins:\n  - test-plugin-a\n",
	})
	if got := strings.Join(order, ","); got != "a,routes" {
		t.Fatalf("插件加载顺序异常: %s", got)
	}
	if rec := doRequest(app, "GET", "/api/plugin/a", nil, nil); rec.Code != http.StatusOK || rec.Body.String() != "plugin-a" {
		t.Fatalf("启用的插件路由不可用: %d %q", rec.Code, rec.Body.String())
	}
	if rec := doRequest(app, "GET", "/api/plugin/b", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("未启用插件的路由不应存在: %d", rec.Code)
	}

	// 通配 * 启用全部插件
	order = nil
	app2, _ := newTestApp(t, nil, func(r *Router) { order = append(order, "routes") }, map[string]string{
		"app.yaml": "name: test\ndebug: true\nruntime_path: runtime\nplugins:\n  - '*'\n",
	})
	if got := strings.Join(order, ","); got != "a,b,routes" {
		t.Fatalf("通配启用插件顺序异常: %s", got)
	}
	if rec := doRequest(app2, "GET", "/api/plugin/b", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("通配启用的插件路由不可用: %d", rec.Code)
	}
}

func TestAppContextPoolResetAndBackgroundTasks(t *testing.T) {
	var done int32
	var wgDone int32
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/api/set", func(c *Context) error {
			c.Set("leak", "leaked")
			c.WithHeader("X-Leak", "1")
			c.Go(func() {
				time.Sleep(15 * time.Millisecond)
				atomic.AddInt32(&done, 1)
			})
			return c.String(http.StatusOK, "set")
		})
		r.GET("/api/check", func(c *Context) error {
			return c.JSON(http.StatusOK, M{"leak": c.Get("leak")})
		})
		r.GET("/api/bg-panic", func(c *Context) error {
			c.Go(func() {
				defer atomic.AddInt32(&wgDone, 1)
				panic("bg-boom")
			})
			return c.String(http.StatusOK, "started")
		})
	}, nil)

	rec := doRequest(app, "GET", "/api/set", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Leak") != "1" {
		t.Fatalf("set 请求异常: %d %v", rec.Code, rec.Header())
	}
	// 等待后台任务（优雅退出时的 WaitTimeout）
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := app.WaitTimeout(ctx); err != nil {
		t.Fatalf("等待后台任务超时: %v", err)
	}
	if atomic.LoadInt32(&done) != 1 {
		t.Fatalf("后台任务未执行: %d", done)
	}

	// 上下文复用：上一次请求的 Set 值与响应头不得泄漏
	rec = doRequest(app, "GET", "/api/check", nil, nil)
	if rec.Body.String() != `{"leak":null}` || rec.Header().Get("X-Leak") != "" {
		t.Fatalf("上下文对象池发生泄漏: body=%s headers=%v", rec.Body.String(), rec.Header())
	}

	// 后台任务 panic 被隔离，且 Wait 能等到它结束
	rec = doRequest(app, "GET", "/api/bg-panic", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("bg-panic 请求异常: %d", rec.Code)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	if err := app.WaitTimeout(ctx2); err != nil {
		t.Fatalf("等待后台 panic 任务超时: %v", err)
	}
	if atomic.LoadInt32(&wgDone) != 1 {
		t.Fatalf("后台 panic 任务未执行完: %d", wgDone)
	}
	// 进程仍可正常服务
	if rec = doRequest(app, "GET", "/api/check", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("后台任务 panic 后服务异常: %d", rec.Code)
	}
}
