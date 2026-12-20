package webman

import (
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// Route 表示一条已注册的路由。
type Route struct {
	Method      string
	Path        string
	RouteName   string
	Handler     Handler
	handlerName string
	middlewares []Middleware
	chain       Handler
	params      []string
	router      *Router
}

// HandlerName 返回处理函数名称（用于 route:list）。
func (r *Route) HandlerName() string { return r.handlerName }

// ------------- 路由树 -------------

type paramChild struct {
	name   string
	re     *regexp.Regexp
	static *node // 静态优先匹配的节点实际存放在父节点的 static 中
	child  *node
}

type node struct {
	static    map[string]*node
	params    []*paramChild
	wildcard  *node
	wildName  string
	routes    map[string]*Route // method -> route，method 为 "*" 表示 ANY
	anyRoute  *Route
	paramSeen []string
}

func newNode() *node {
	return &node{static: make(map[string]*node), routes: make(map[string]*Route)}
}

// Router 是带路径参数、通配符、分组与中间件的路由器。
type Router struct {
	root     *node
	routes   []*Route
	global   []Middleware
	fallback Handler
	named    map[string]*Route
	compiled bool
}

// NewRouter 创建路由器。
func NewRouter() *Router {
	return &Router{root: newNode()}
}

// Use 注册全局中间件（对所有请求生效，包括 404）。
func (r *Router) Use(mws ...Middleware) {
	for _, mw := range mws {
		if mw != nil {
			r.global = append(r.global, mw)
		}
	}
}

// GlobalMiddlewares 返回全局中间件列表。
func (r *Router) GlobalMiddlewares() []Middleware { return r.global }

// Fallback 设置 404 兜底处理器。
func (r *Router) Fallback(h Handler) { r.fallback = h }

// FallbackHandler 返回兜底处理器（可能为 nil）。
func (r *Router) FallbackHandler() Handler { return r.fallback }

// Routes 返回全部路由。
func (r *Router) Routes() []*Route { return r.routes }

// Group 定义路由分组：拥有公共前缀与中间件。
func (r *Router) Group(prefix string, fn func(g *Group), mws ...Middleware) *Group {
	g := &Group{router: r, prefix: normalizePrefix(prefix), mws: mws}
	fn(g)
	return g
}

// Handle 注册任意方法的路由，method 为 "*" 表示匹配所有方法。
func (r *Router) Handle(method, path string, h Handler, mws ...Middleware) *Route {
	if r.compiled {
		panic("webman: 路由已编译，不能再注册")
	}
	if h == nil {
		panic("webman: 路由处理器不能为空: " + method + " " + path)
	}
	method = strings.ToUpper(method)
	if method == "ANY" {
		method = "*"
	}
	path = normalizePath(path)
	segs := splitPath(path)

	cur := r.root
	var paramNames []string
	for i, seg := range segs {
		switch {
		case seg == "*" || isWildcardSeg(seg):
			if i != len(segs)-1 {
				panic("webman: 通配符必须是最后一段: " + path)
			}
			name := "*"
			if strings.HasPrefix(seg, "{") {
				name = seg[1:strings.IndexByte(seg, ':')]
			}
			paramNames = append(paramNames, name)
			if cur.wildcard == nil {
				cur.wildcard = newNode()
				cur.wildName = name
			}
			cur = cur.wildcard
		case strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}"):
			inner := seg[1 : len(seg)-1]
			name, pattern := inner, ""
			if k := strings.IndexByte(inner, ':'); k >= 0 {
				name, pattern = inner[:k], inner[k+1:]
			}
			if name == "" {
				panic("webman: 路由参数名不能为空: " + path)
			}
			paramNames = append(paramNames, name)
			var re *regexp.Regexp
			if pattern != "" {
				var err error
				re, err = regexp.Compile("^(?:" + pattern + ")$")
				if err != nil {
					panic(fmt.Sprintf("webman: 路由 %s 参数 %s 正则非法: %v", path, name, err))
				}
			}
			var next *node
			for _, pc := range cur.params {
				if sameRegex(pc.re, re) {
					next = pc.child
					break
				}
			}
			if next == nil {
				next = newNode()
				cur.params = append(cur.params, &paramChild{name: name, re: re, child: next})
			}
			cur = next
		default:
			if strings.ContainsAny(seg, "{}") {
				panic("webman: 非法路由段 " + seg + " in " + path)
			}
			next := cur.static[seg]
			if next == nil {
				next = newNode()
				cur.static[seg] = next
			}
			cur = next
		}
	}
	rt := &Route{
		Method:      method,
		Path:        path,
		Handler:     h,
		handlerName: funcName(h),
		middlewares: append([]Middleware(nil), mws...),
		params:      paramNames,
		router:      r,
	}
	if method == "*" {
		if cur.anyRoute != nil {
			panic("webman: 重复注册路由 ANY " + path)
		}
		cur.anyRoute = rt
	} else {
		if cur.routes[method] != nil {
			panic("webman: 重复注册路由 " + method + " " + path)
		}
		cur.routes[method] = rt
	}
	r.routes = append(r.routes, rt)
	return rt
}

// GET 注册 GET 路由。
func (r *Router) GET(path string, h Handler, mws ...Middleware) *Route {
	return r.Handle(http.MethodGet, path, h, mws...)
}

// POST 注册 POST 路由。
func (r *Router) POST(path string, h Handler, mws ...Middleware) *Route {
	return r.Handle(http.MethodPost, path, h, mws...)
}

// PUT 注册 PUT 路由。
func (r *Router) PUT(path string, h Handler, mws ...Middleware) *Route {
	return r.Handle(http.MethodPut, path, h, mws...)
}

// PATCH 注册 PATCH 路由。
func (r *Router) PATCH(path string, h Handler, mws ...Middleware) *Route {
	return r.Handle(http.MethodPatch, path, h, mws...)
}

// DELETE 注册 DELETE 路由。
func (r *Router) DELETE(path string, h Handler, mws ...Middleware) *Route {
	return r.Handle(http.MethodDelete, path, h, mws...)
}

// OPTIONS 注册 OPTIONS 路由。
func (r *Router) OPTIONS(path string, h Handler, mws ...Middleware) *Route {
	return r.Handle(http.MethodOptions, path, h, mws...)
}

// HEAD 注册 HEAD 路由。
func (r *Router) HEAD(path string, h Handler, mws ...Middleware) *Route {
	return r.Handle(http.MethodHead, path, h, mws...)
}

// ANY 注册匹配所有 HTTP 方法的路由。
func (r *Router) ANY(path string, h Handler, mws ...Middleware) *Route {
	return r.Handle("*", path, h, mws...)
}

// Name 为路由设置名称（用于 URL 生成，类似 Laravel/webman 的命名路由）。
func (rt *Route) Name(name string) *Route {
	rt.RouteName = name
	if rt.router != nil {
		if rt.router.named == nil {
			rt.router.named = map[string]*Route{}
		}
		if old, ok := rt.router.named[name]; ok && old != rt {
			panic("webman: 路由名称重复: " + name)
		}
		rt.router.named[name] = rt
	}
	return rt
}

// URL 根据路由名称与参数生成路径，例如 URL("user.show", {"id": "42"}) -> "/users/42"。
func (r *Router) URL(name string, params map[string]string) string {
	rt, ok := r.named[name]
	if !ok {
		return ""
	}
	out := rt.Path
	for _, p := range rt.params {
		v, ok := params[p]
		if !ok {
			continue
		}
		if p == "*" {
			out = strings.Replace(out, "*", v, 1)
			continue
		}
		// 替换 {name} 或 {name:regex}
		re, err := regexp.Compile(`\{` + regexp.QuoteMeta(p) + `(?::[^}]*)?\}`)
		if err == nil {
			out = re.ReplaceAllString(out, v)
		}
	}
	return out
}

// Group 是路由分组句柄。
type Group struct {
	router *Router
	prefix string
	mws    []Middleware
}

// Use 为分组追加中间件（影响之后注册的组内路由）。
func (g *Group) Use(mws ...Middleware) *Group {
	for _, mw := range mws {
		if mw != nil {
			g.mws = append(g.mws, mw)
		}
	}
	return g
}

// joinPath 把分组前缀与子路径拼接为规范路径（避免出现 "//"）。
func joinPath(prefix, path string) string {
	if prefix == "" {
		return normalizePath(path)
	}
	if path == "" || path == "/" {
		return prefix
	}
	return prefix + "/" + strings.TrimLeft(path, "/")
}

// Group 注册子分组。
func (g *Group) Group(prefix string, fn func(sub *Group), mws ...Middleware) *Group {
	sub := &Group{
		router: g.router,
		prefix: normalizePrefix(joinPath(g.prefix, prefix)),
		mws:    append(append([]Middleware(nil), g.mws...), mws...),
	}
	fn(sub)
	return sub
}

func (g *Group) Handle(method, path string, h Handler, mws ...Middleware) *Route {
	all := make([]Middleware, 0, len(g.mws)+len(mws))
	all = append(all, g.mws...)
	all = append(all, mws...)
	return g.router.Handle(method, joinPath(g.prefix, path), h, all...)
}

func (g *Group) GET(path string, h Handler, mws ...Middleware) *Route {
	return g.Handle(http.MethodGet, path, h, mws...)
}
func (g *Group) POST(path string, h Handler, mws ...Middleware) *Route {
	return g.Handle(http.MethodPost, path, h, mws...)
}
func (g *Group) PUT(path string, h Handler, mws ...Middleware) *Route {
	return g.Handle(http.MethodPut, path, h, mws...)
}
func (g *Group) PATCH(path string, h Handler, mws ...Middleware) *Route {
	return g.Handle(http.MethodPatch, path, h, mws...)
}
func (g *Group) DELETE(path string, h Handler, mws ...Middleware) *Route {
	return g.Handle(http.MethodDelete, path, h, mws...)
}
func (g *Group) OPTIONS(path string, h Handler, mws ...Middleware) *Route {
	return g.Handle(http.MethodOptions, path, h, mws...)
}
func (g *Group) ANY(path string, h Handler, mws ...Middleware) *Route {
	return g.Handle("*", path, h, mws...)
}

// Compile 编译所有路由链（在注册完全部路由后调用一次）。
// 全局中间件位于最外层，其内是路由/分组中间件，最后是处理器。
func (r *Router) Compile() {
	mws := make([]Middleware, 0, len(r.global))
	for _, rt := range r.routes {
		mws = append(mws[:0], r.global...)
		mws = append(mws, rt.middlewares...)
		rt.chain = Chain(rt.Handler, mws...)
	}
	r.compiled = true
}

// isWildcardSeg 判断路由段是否为跨段通配符：`*`、`{name:*}`、`{name:.*}`、`{name:.+}`。
func isWildcardSeg(seg string) bool {
	if seg == "*" {
		return true
	}
	if !strings.HasPrefix(seg, "{") || !strings.HasSuffix(seg, "}") {
		return false
	}
	inner := seg[1 : len(seg)-1]
	k := strings.IndexByte(inner, ':')
	if k < 0 {
		return false
	}
	pat := inner[k+1:]
	return pat == "*" || pat == ".*" || pat == ".+" || strings.Contains(pat, "/")
}

func sameRegex(a, b *regexp.Regexp) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.String() == b.String()
}

func normalizePrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimRight(p, "/")
}

func normalizePath(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
		if p == "" {
			p = "/"
		}
	}
	return p
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func funcName(h Handler) string {
	v := reflect.ValueOf(h)
	if v.Kind() != reflect.Func {
		return "unknown"
	}
	fn := runtime.FuncForPC(v.Pointer())
	if fn == nil {
		return "unknown"
	}
	name := fn.Name()
	name = strings.TrimSuffix(name, "-fm")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return name
}

// ------------- 匹配 -------------

type matchResult struct {
	route   *Route
	params  map[string]string
	allowed []string // 路径匹配但方法不允许时，允许的方法列表
	matched bool
}

// Match 查找路由。并发安全（需在 Compile 之后调用）。
func (r *Router) Match(method, path string) matchResult {
	segs := splitPath(path)
	vals := make([]string, 0, len(segs))
	// 1. 优先找方法匹配的路由
	if rt, ok := r.search(r.root, segs, 0, &vals, method); ok {
		return matchResult{route: rt.route, params: rt.params}
	}
	// HEAD 回退到 GET
	if method == http.MethodHead {
		if rt, ok := r.search(r.root, segs, 0, &vals, http.MethodGet); ok {
			return matchResult{route: rt.route, params: rt.params}
		}
	}
	// 2. 路径存在但方法不允许：收集允许的方法
	allowed := map[string]bool{}
	if r.searchAny(r.root, segs, 0, method, allowed) {
		list := make([]string, 0, len(allowed)+2)
		for m := range allowed {
			list = append(list, m)
		}
		if len(list) > 0 {
			sort.Strings(list)
		}
		return matchResult{allowed: list, matched: true}
	}
	return matchResult{}
}

type foundRoute struct {
	route  *Route
	params map[string]string
}

// search 返回匹配 method 的路由。路径段静态优先，其次参数，最后通配符。
func (r *Router) search(n *node, segs []string, i int, vals *[]string, method string) (*foundRoute, bool) {
	if i == len(segs) {
		if rt := pickRoute(n, method); rt != nil {
			return &foundRoute{route: rt, params: makeParams(rt, *vals)}, true
		}
		return nil, false
	}
	seg := segs[i]
	// 1. 静态
	if child, ok := n.static[seg]; ok {
		if fr, ok := r.search(child, segs, i+1, vals, method); ok {
			return fr, true
		}
	}
	// 2. 参数
	for _, pc := range n.params {
		if pc.re != nil && !pc.re.MatchString(seg) {
			continue
		}
		*vals = append(*vals, seg)
		if fr, ok := r.search(pc.child, segs, i+1, vals, method); ok {
			return fr, true
		}
		*vals = (*vals)[:len(*vals)-1]
	}
	// 3. 通配符（吞掉剩余全部段）
	if n.wildcard != nil {
		rest := strings.Join(segs[i:], "/")
		*vals = append(*vals, rest)
		if rt := pickRoute(n.wildcard, method); rt != nil {
			return &foundRoute{route: rt, params: makeParams(rt, *vals)}, true
		}
		*vals = (*vals)[:len(*vals)-1]
	}
	return nil, false
}

func pickRoute(n *node, method string) *Route {
	if rt := n.routes[method]; rt != nil {
		return rt
	}
	return n.anyRoute
}

// searchAny 判断路径是否可达（忽略方法），并收集允许的方法。
func (r *Router) searchAny(n *node, segs []string, i int, method string, allowed map[string]bool) bool {
	if i == len(segs) {
		return collectAllowed(n, allowed)
	}
	seg := segs[i]
	if child, ok := n.static[seg]; ok {
		if r.searchAny(child, segs, i+1, method, allowed) {
			return true
		}
		clear(allowed)
	}
	for _, pc := range n.params {
		if pc.re != nil && !pc.re.MatchString(seg) {
			continue
		}
		if r.searchAny(pc.child, segs, i+1, method, allowed) {
			return true
		}
		clear(allowed)
	}
	if n.wildcard != nil {
		if collectAllowed(n.wildcard, allowed) {
			return true
		}
	}
	return false
}

func collectAllowed(n *node, allowed map[string]bool) bool {
	if len(n.routes) == 0 && n.anyRoute == nil {
		return false
	}
	if n.anyRoute != nil {
		for _, m := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
			allowed[m] = true
		}
		return true
	}
	for m := range n.routes {
		allowed[m] = true
	}
	if n.routes[http.MethodGet] != nil {
		allowed[http.MethodHead] = true
	}
	return true
}

func makeParams(rt *Route, vals []string) map[string]string {
	if len(rt.params) == 0 {
		return nil
	}
	m := make(map[string]string, len(rt.params))
	for i, name := range rt.params {
		if i < len(vals) {
			m[name] = vals[i]
		}
	}
	return m
}
