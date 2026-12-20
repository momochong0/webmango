package webman

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Handler 是路由最终处理函数（控制器方法或闭包）。
type Handler func(c *Context) error

// Middleware 是洋葱模型中间件：调用 next(c) 之前的代码在请求进入时执行，
// 之后（可修改响应）的代码在响应返回时执行。
type Middleware func(next Handler) Handler

// Ctx 是每次请求独享的上下文：读取请求、组装响应、访问 session/容器/日志。
// 请求结束后会被放回对象池，请勿在 goroutine 中继续持有。
type Ctx = Context

// Context 实现 webman support\Request + support\Response 的常用能力。
type Context struct {
	// 注意：字段顺序与 reset 保持一致；Context 由对象池复用，请勿在请求结束后持有。
	Request *http.Request
	Writer  http.ResponseWriter

	status int
	header http.Header
	body   *bytes.Buffer
	raw    bool // 是否已直接写入 Writer（文件/流式响应）

	params map[string]string
	query  url.Values
	store  map[string]any

	route   *Route
	app     *App
	session *Session
	logger  *Logger
}

func newContext(w http.ResponseWriter, r *http.Request, app *App) *Context {
	c := &Context{
		Request: r,
		Writer:  w,
		status:  http.StatusOK,
		header:  make(http.Header, 8),
		body:    new(bytes.Buffer),
		app:     app,
	}
	return c
}

func (c *Context) reset(w http.ResponseWriter, r *http.Request, app *App) {
	if c.header == nil {
		c.header = make(http.Header, 8)
	}
	if c.body == nil {
		c.body = new(bytes.Buffer)
	}
	c.Request = r
	c.Writer = w
	c.status = http.StatusOK
	for k := range c.header {
		delete(c.header, k)
	}
	c.body.Reset()
	c.raw = false
	c.params = nil
	c.query = nil
	c.store = nil
	c.route = nil
	c.session = nil
	c.logger = nil
	c.app = app
}

// ---------- 请求信息 ----------

func (c *Context) Method() string { return c.Request.Method }
func (c *Context) Path() string   { return c.Request.URL.Path }
func (c *Context) Host() string   { return c.Request.Host }
func (c *Context) URI() string {
	if c.Request.URL.RawQuery == "" {
		return c.Request.URL.Path
	}
	return c.Request.URL.Path + "?" + c.Request.URL.RawQuery
}

// Header 读取请求头，可选默认值。
func (c *Context) Header(key string, def ...string) string {
	if v := c.Request.Header.Get(key); v != "" {
		return v
	}
	if len(def) > 0 {
		return def[0]
	}
	return ""
}

func (c *Context) Cookie(name string) string {
	ck, err := c.Request.Cookie(name)
	if err != nil {
		return ""
	}
	return ck.Value
}

func (c *Context) Cookies() []*http.Cookie { return c.Request.Cookies() }

// Param 读取路由参数（如 /user/{id} 中的 id）。
func (c *Context) Param(key string) string {
	if c.params == nil {
		return ""
	}
	return c.params[key]
}

func (c *Context) Params() map[string]string { return c.params }

// Query 读取查询参数，可选默认值。
func (c *Context) Query(key string, def ...string) string {
	if c.query == nil {
		c.query = c.Request.URL.Query()
	}
	if v := c.query.Get(key); v != "" {
		return v
	}
	if len(def) > 0 {
		return def[0]
	}
	return ""
}

func (c *Context) QueryAll() url.Values {
	if c.query == nil {
		c.query = c.Request.URL.Query()
	}
	return c.query
}

func (c *Context) QueryInt(key string, def int) int {
	s := c.Query(key)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// Post 读取表单字段（application/x-www-form-urlencoded 或 multipart）。
func (c *Context) Post(key string, def ...string) string {
	_ = c.Request.ParseMultipartForm(32 << 20)
	if c.Request.PostForm != nil {
		if v := c.Request.PostForm.Get(key); v != "" {
			return v
		}
	}
	if c.Request.MultipartForm != nil {
		if vs := c.Request.MultipartForm.Value[key]; len(vs) > 0 && vs[0] != "" {
			return vs[0]
		}
	}
	if len(def) > 0 {
		return def[0]
	}
	return ""
}

func (c *Context) PostAll() map[string][]string {
	_ = c.Request.ParseMultipartForm(32 << 20)
	out := map[string][]string{}
	for k, v := range c.Request.PostForm {
		out[k] = v
	}
	if c.Request.MultipartForm != nil {
		for k, v := range c.Request.MultipartForm.Value {
			out[k] = v
		}
	}
	return out
}

// Input 优先取表单/JSON 中的字段，其次取查询参数（对应 webman $request->input()）。
func (c *Context) Input(key string, def ...string) string {
	if v := c.Post(key); v != "" {
		return v
	}
	if v := c.Query(key); v != "" {
		return v
	}
	if len(def) > 0 {
		return def[0]
	}
	return ""
}

// Body 读取原始请求体（会被缓存，重复调用返回相同内容）。
func (c *Context) Body() ([]byte, error) {
	if c.Request.GetBody != nil {
		rc, err := c.Request.GetBody()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}
	if c.Request.Body == nil {
		return nil, nil
	}
	b, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return nil, err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(b))
	return b, nil
}

// Bind 将请求体绑定到结构体：JSON 请求按 json 标签解析，表单/查询按 form 标签解析。
func (c *Context) Bind(dst any) error {
	ct := c.Header("Content-Type")
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	ct = strings.ToLower(strings.TrimSpace(ct))
	if ct == "application/json" || strings.HasSuffix(ct, "+json") {
		body, err := c.Body()
		if err != nil {
			return BadRequest("读取请求体失败")
		}
		if len(bytes.TrimSpace(body)) == 0 {
			return nil
		}
		if err := json.Unmarshal(body, dst); err != nil {
			return BadRequest("JSON 格式错误")
		}
		return nil
	}
	if err := c.Request.ParseForm(); err != nil {
		return BadRequest("表单解析失败")
	}
	values := c.Request.Form
	if c.Request.PostForm != nil {
		for k, v := range c.Request.PostForm {
			values[k] = v
		}
	}
	if err := bindValues(dst, values); err != nil {
		return BadRequest(err.Error())
	}
	return nil
}

// BindJSON 强制按 JSON 解析请求体。
func (c *Context) BindJSON(dst any) error {
	body, err := c.Body()
	if err != nil {
		return BadRequest("读取请求体失败")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return BadRequest("请求体不能为空")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return BadRequest("JSON 格式错误")
	}
	return nil
}

// BindQuery 仅从查询参数绑定。
func (c *Context) BindQuery(dst any) error {
	if err := bindValues(dst, c.QueryAll()); err != nil {
		return BadRequest(err.Error())
	}
	return nil
}

// UploadFile 获取上传的文件（取第一个），对应 webman $request->file()。
func (c *Context) UploadFile(name string) (*multipart.FileHeader, error) {
	if err := c.Request.ParseMultipartForm(32 << 20); err != nil {
		return nil, BadRequest("解析上传内容失败")
	}
	if c.Request.MultipartForm == nil {
		return nil, BadRequest("没有上传文件")
	}
	files := c.Request.MultipartForm.File[name]
	if len(files) == 0 {
		return nil, BadRequest("缺少文件字段: " + name)
	}
	return files[0], nil
}

// SaveUploadedFile 保存上传文件到指定路径。
func (c *Context) SaveUploadedFile(fh *multipart.FileHeader, dst string) error {
	src, err := fh.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, src)
	return err
}

// ClientIP 返回客户端 IP（优先 X-Forwarded-For / X-Real-IP，对应 webman 的 getRemoteIp）。
func (c *Context) ClientIP() string {
	if xff := c.Request.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	if ip := c.Request.Header.Get("X-Real-IP"); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		return c.Request.RemoteAddr
	}
	return host
}

// WantsJSON 判断客户端是否期望 JSON 响应。
func (c *Context) WantsJSON() bool {
	accept := c.Request.Header.Get("Accept")
	if strings.Contains(accept, "application/json") {
		return true
	}
	if strings.Contains(c.Request.Header.Get("Content-Type"), "application/json") {
		return true
	}
	if strings.EqualFold(c.Request.Header.Get("X-Requested-With"), "XMLHttpRequest") {
		return true
	}
	return false
}

// ---------- 响应构建 ----------

// Status 设置状态码（默认 200）。
func (c *Context) Status(code int) *Context {
	c.status = code
	return c
}

// WithHeader 设置响应头，可链式调用。
func (c *Context) WithHeader(key, value string) *Context {
	c.header.Set(key, value)
	return c
}

// WithHeaders 批量设置响应头。
func (c *Context) WithHeaders(h map[string]string) *Context {
	for k, v := range h {
		c.header.Set(k, v)
	}
	return c
}

// SetCookie 写入响应 Cookie。
func (c *Context) SetCookie(ck *http.Cookie) *Context {
	if ck.Path == "" {
		ck.Path = "/"
	}
	c.header.Add("Set-Cookie", ck.String())
	return c
}

// JSON 输出 JSON 响应，对应 webman 的 json() 助手函数。
func (c *Context) JSON(status int, data any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(data); err != nil {
		return InternalError("JSON 编码失败").withErr(err)
	}
	c.status = status
	c.header.Set("Content-Type", "application/json; charset=utf-8")
	c.body.Reset()
	c.body.Write(bytes.TrimRight(buf.Bytes(), "\n"))
	return nil
}

// String 输出纯文本响应，对应 webman 的 response()。
func (c *Context) String(status int, s string) error {
	c.status = status
	c.header.Set("Content-Type", "text/plain; charset=utf-8")
	c.body.Reset()
	c.body.WriteString(s)
	return nil
}

// HTML 输出 HTML 响应，对应 webman 的 html()。
func (c *Context) HTML(status int, s string) error {
	c.status = status
	c.header.Set("Content-Type", "text/html; charset=utf-8")
	c.body.Reset()
	c.body.WriteString(s)
	return nil
}

// XML 输出 XML 响应。
func (c *Context) XML(status int, v any) error {
	b, err := xml.Marshal(v)
	if err != nil {
		return InternalError("XML 编码失败").withErr(err)
	}
	c.status = status
	c.header.Set("Content-Type", "application/xml; charset=utf-8")
	c.body.Reset()
	c.body.Write(b)
	return nil
}

// Blob 输出指定 Content-Type 的字节内容。
func (c *Context) Blob(status int, contentType string, data []byte) error {
	c.status = status
	c.header.Set("Content-Type", contentType)
	c.body.Reset()
	c.body.Write(data)
	return nil
}

// NoContent 输出 204 空响应。
func (c *Context) NoContent() error {
	c.status = http.StatusNoContent
	c.header.Del("Content-Type")
	c.body.Reset()
	return nil
}

// Redirect 返回重定向响应，对应 webman 的 redirect()。
func (c *Context) Redirect(status int, location string) error {
	c.status = status
	c.header.Set("Location", location)
	c.body.Reset()
	return nil
}

// File 直接输出本地文件（走 sendfile/零拷贝路径，不占内存缓冲），对应 webman 的 response()->file()。
func (c *Context) File(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return NotFound("文件不存在")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return NotFound("文件不存在")
	}
	cnt := mime.TypeByExtension(filepath.Ext(path))
	if cnt == "" {
		cnt = "application/octet-stream"
	}
	if c.header.Get("Content-Type") == "" {
		c.header.Set("Content-Type", cnt)
	}
	c.copyHeaders()
	c.raw = true
	http.ServeContent(c.Writer, c.Request, fi.Name(), fi.ModTime(), f)
	return nil
}

// Download 以附件形式下载文件。
func (c *Context) Download(path string, name string) error {
	if name == "" {
		name = filepath.Base(path)
	}
	c.header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(name, `"`, "")))
	return c.File(path)
}

// View 渲染视图并输出 HTML，对应 webman 的 view()。
func (c *Context) View(name string, data any) error {
	if c.app == nil || c.app.view == nil {
		return InternalError("视图组件未初始化")
	}
	html, err := c.app.view.Render(name, data)
	if err != nil {
		return InternalError("视图渲染失败").withErr(err)
	}
	return c.HTML(http.StatusOK, html)
}

// Write 实现 io.Writer，用于流式输出（SSE、大文件等）。
func (c *Context) Write(p []byte) (int, error) {
	if !c.raw {
		c.raw = true
		c.flush()
	}
	return c.Writer.Write(p)
}

// Stream 以流式方式输出内容，回调内可多次 Write。
func (c *Context) Stream(contentType string, fn func(w io.Writer) error) error {
	if contentType != "" {
		c.header.Set("Content-Type", contentType)
	}
	c.raw = true
	c.flush()
	return fn(c.Writer)
}

// Hijacked 标记响应已由处理器直接接管底层连接（如 WebSocket 升级、SSE 流式输出），
// 请求结束时框架不再写出缓冲的响应头与响应体。
func (c *Context) Hijacked() { c.raw = true }

func (c *Context) copyHeaders() {
	dst := c.Writer.Header()
	for k, vv := range c.header {
		dst[k] = append([]string(nil), vv...)
	}
}

// flush 把已缓冲的状态码与响应头写入底层 Writer。
func (c *Context) flush() {
	c.copyHeaders()
	dst := c.Writer.Header()
	if dst.Get("Content-Type") == "" && c.body.Len() > 0 {
		dst.Set("Content-Type", "text/plain; charset=utf-8")
	}
	if !c.raw && dst.Get("Content-Length") == "" && c.status != http.StatusNoContent && c.status != http.StatusNotModified {
		dst.Set("Content-Length", strconv.Itoa(c.body.Len()))
	}
	c.Writer.WriteHeader(c.status)
}

// finish 在请求处理结束时把缓冲响应写到连接。
func (c *Context) finish() {
	if c.raw {
		return
	}
	c.flush()
	if c.Request.Method != http.MethodHead && c.body.Len() > 0 {
		_, _ = c.Writer.Write(c.body.Bytes())
	}
}

// ResponseBody 返回已缓冲的响应体字节（主要供测试与中间件使用）。
func (c *Context) ResponseBody() []byte { return c.body.Bytes() }
func (c *Context) ResponseStatus() int  { return c.status }
func (c *Context) ResponseHeaders() http.Header {
	return c.header
}
func (c *Context) Route() *Route { return c.route }

// ---------- 上下文存储 ----------

// Set 在当前请求的上下文中保存键值对（不跨请求）。
func (c *Context) Set(key string, v any) {
	if c.store == nil {
		c.store = make(map[string]any, 4)
	}
	c.store[key] = v
}

// Get 读取当前请求上下文中的键值对。
func (c *Context) Get(key string) any {
	if c.store == nil {
		return nil
	}
	return c.store[key]
}

// Locals 返回当前请求全部上下文键值。
func (c *Context) Locals() map[string]any { return c.store }

// ---------- 组件访问 ----------

// Session 返回当前请求的 Session（自动通过 Cookie 识别/创建）。
func (c *Context) Session() *Session {
	if c.session != nil {
		return c.session
	}
	if c.app == nil || c.app.sessions == nil {
		return nil
	}
	c.session = c.app.sessions.load(c)
	return c.session
}

// App 返回应用实例。
func (c *Context) App() *App { return c.app }

// Container 返回当前 worker 进程的容器。
func (c *Context) Container() *Container {
	if c.app == nil {
		return Default()
	}
	return c.app.container
}

// Log 返回当前应用的日志器。
func (c *Context) Log() *Logger {
	if c.app != nil && c.app.logger != nil {
		return c.app.logger
	}
	return Log()
}

// Hijack 将当前请求升级为 WebSocket 连接（对应 webman 中 websocket 握手）。
// 升级成功后会标记响应已由连接接管，请求结束时不再写入缓冲的 HTTP 响应。
func (c *Context) Hijack() (*WSConn, error) {
	conn, err := Upgrade(c.Writer, c.Request)
	if err != nil {
		return nil, err
	}
	c.raw = true
	return conn, nil
}

// Go 在后台 goroutine 中执行 fn，并隔离 panic，对应 webman 的协程/异步任务场景。
// 后台任务由应用统一等待（优雅退出时 Wait/WaitTimeout），fn 中不要持有可复用的 Context。
func (c *Context) Go(fn func()) {
	if c.app != nil {
		app := c.app
		lg := c.Log()
		app.wg.Add(1)
		go func() {
			defer app.wg.Done()
			defer func() {
				if r := recover(); r != nil {
					lg.Error("后台任务 panic", "panic", fmt.Sprint(r), "stack", stackString(2))
				}
			}()
			fn()
		}()
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				Log().Error("后台任务 panic", "panic", fmt.Sprint(r))
			}
		}()
		fn()
	}()
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// 极端情况下退化为时间戳
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}
