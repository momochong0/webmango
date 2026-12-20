// Package forms 是自定义表单插件：后台定义表单（字段/必填），前台提交时做必填、
// 邮箱格式、长度、蜜罐（honeypot）与按 IP 滑动窗口限流校验，提交记录按表单保存在进程内，
// 并通过 form.submitted 动作/事件通知其它插件（例如通知、统计）。
//
// 借鉴 Contact Form 7 / WPForms（自定义表单 + 反垃圾）、YznCMS 自定义表单、
// ThinkCMF 表单插件的常见能力。
package forms

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "forms"

func init() { webman.RegisterPlugin(New()) }

// New 创建自定义表单插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "自定义表单",
		Version:     "1.0.0",
		Description: "可配置表单定义，支持必填/邮箱/长度校验、蜜罐反垃圾、按 IP 限流与后台提交记录查询",
		Author:      "webmango",
		Tags:        []string{"forms", "contact", "spam"},
		Priority:    30,
		Defaults: webman.M{
			"admin_token":              "",
			"rate_limit_per_minute":    5,
			"max_field_length":         2000,
			"max_submissions_per_form": 100,
			"honeypot_field":           "_hp",
			"forms": webman.M{
				"contact": webman.M{
					"title":    "联系我们",
					"fields":   []any{"name", "email", "message"},
					"required": []any{"name", "email", "message"},
				},
			},
		},
		Init: initPlugin,
	}
}

// FormDef 是一个表单定义。
type FormDef struct {
	Name     string   `json:"name"`
	Title    string   `json:"title"`
	Fields   []string `json:"fields"`
	Required []string `json:"required"`
}

// Submission 是一条表单提交记录。
type Submission struct {
	ID        int               `json:"id"`
	Form      string            `json:"form"`
	Data      map[string]string `json:"data"`
	IP        string            `json:"ip"`
	CreatedAt time.Time         `json:"created_at"`
}

type manager struct {
	app        *webman.App
	forms      map[string]FormDef
	order      []string
	rateLimit  int
	maxLen     int
	maxPerForm int
	honeypot   string
	mu         sync.Mutex
	seq        int
	subs       map[string][]Submission
	rl         map[string][]time.Time
}

var emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func newManager(a *webman.App) *manager {
	raw, _ := a.PluginSetting(Name, "forms")
	defs := webman.MapSetting(raw)
	m := &manager{
		app:        a,
		forms:      make(map[string]FormDef, len(defs)),
		rateLimit:  a.PluginInt(Name, "rate_limit_per_minute", 5),
		maxLen:     a.PluginInt(Name, "max_field_length", 2000),
		maxPerForm: a.PluginInt(Name, "max_submissions_per_form", 100),
		honeypot:   a.PluginString(Name, "honeypot_field", "_hp"),
		subs:       make(map[string][]Submission),
		rl:         make(map[string][]time.Time),
	}
	if m.maxLen <= 0 {
		m.maxLen = 2000
	}
	if m.maxPerForm <= 0 {
		m.maxPerForm = 100
	}
	for name, v := range defs {
		fm := webman.MapSetting(v)
		if fm == nil {
			continue
		}
		fieldsAny := fm["fields"]
		reqAny := fm["required"]
		def := FormDef{
			Name:     name,
			Title:    fmt.Sprint(fm["title"]),
			Fields:   webman.SliceStrings(fieldsAny),
			Required: webman.SliceStrings(reqAny),
		}
		if def.Title == "" || def.Title == "<nil>" {
			def.Title = name
		}
		if len(def.Fields) == 0 {
			def.Fields = append([]string(nil), def.Required...)
		}
		m.forms[name] = def
		m.order = append(m.order, name)
	}
	sort.Strings(m.order)
	return m
}

func initPlugin(a *webman.App) error {
	m := newManager(a)
	a.Container().Instance("plugin."+Name, m)

	a.Router().GET("/api/forms", m.listHandler).Name("forms.list")
	a.Router().POST("/api/forms/{form}", m.submitHandler).Name("forms.submit")
	a.Router().GET("/api/forms/{form}/submissions", m.submissionsHandler).Name("forms.submissions")
	return nil
}

func (m *manager) listHandler(c *webman.Context) error {
	items := make([]FormDef, 0, len(m.order))
	for _, name := range m.order {
		items = append(items, m.forms[name])
	}
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok", "data": webman.M{"items": items}})
}

func (m *manager) allow(ip string) bool {
	if m.rateLimit <= 0 {
		return true
	}
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	m.mu.Lock()
	defer m.mu.Unlock()
	times := m.rl[ip]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= m.rateLimit {
		m.rl[ip] = kept
		return false
	}
	m.rl[ip] = append(kept, now)
	if len(m.rl) > 1024 {
		for k, v := range m.rl {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(m.rl, k)
			}
		}
	}
	return true
}

func (m *manager) add(form string, sub Submission) Submission {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	sub.ID = m.seq
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = time.Now()
	}
	list := append(m.subs[form], sub)
	if len(list) > m.maxPerForm {
		list = list[len(list)-m.maxPerForm:]
	}
	m.subs[form] = list
	return sub
}

func (m *manager) list(form string) []Submission {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Submission(nil), m.subs[form]...)
}

func (m *manager) submitHandler(c *webman.Context) error {
	name := c.Param("form")
	def, ok := m.forms[name]
	if !ok {
		return webman.NotFound("表单不存在: " + name)
	}
	if !m.allow(c.ClientIP()) {
		return webman.TooManyRequests("提交过于频繁，请稍后再试")
	}
	input, err := parseInput(c)
	if err != nil {
		return err
	}
	// 蜜罐字段：正常用户不会填写，命中则假装成功但不入库
	if m.honeypot != "" && strings.TrimSpace(input[m.honeypot]) != "" {
		c.App().Logger().Debugf("forms: 拦截蜜罐提交 form=%s ip=%s", name, c.ClientIP())
		return c.JSON(http.StatusCreated, webman.M{"code": 0, "message": "提交成功", "data": webman.M{"id": 0, "form": name}})
	}
	data := make(map[string]string, len(def.Fields))
	for _, field := range def.Fields {
		val := strings.TrimSpace(input[field])
		if len(val) > m.maxLen {
			return webman.BadRequest(fmt.Sprintf("字段 %s 超过最大长度 %d", field, m.maxLen))
		}
		if val == "" && contains(def.Required, field) {
			return webman.BadRequest("字段 " + field + " 不能为空")
		}
		if val != "" && strings.Contains(strings.ToLower(field), "email") && !emailPattern.MatchString(val) {
			return webman.BadRequest("字段 " + field + " 不是合法的邮箱地址")
		}
		data[field] = val
	}
	sub := m.add(name, Submission{Form: name, Data: data, IP: c.ClientIP()})
	payload := webman.M{"form": name, "id": sub.ID, "data": data, "ip": sub.IP}
	c.App().Hooks().DoAction("form.submitted", payload, c)
	c.App().Events().Emit("form.submitted", payload)
	return c.JSON(http.StatusCreated, webman.M{
		"code":    0,
		"message": "提交成功",
		"data":    webman.M{"id": sub.ID, "form": name, "created_at": sub.CreatedAt},
	})
}

func (m *manager) submissionsHandler(c *webman.Context) error {
	token := m.app.PluginString(Name, "admin_token", "")
	if token == "" {
		return webman.Forbidden("未配置 forms.admin_token，后台查询接口已禁用")
	}
	if !webman.AdminTokenValid(c, token) {
		return webman.Forbidden("无效的管理令牌")
	}
	name := c.Param("form")
	if _, ok := m.forms[name]; !ok {
		return webman.NotFound("表单不存在: " + name)
	}
	items := m.list(name)
	return c.JSON(http.StatusOK, webman.M{
		"code":    0,
		"message": "ok",
		"data":    webman.M{"form": name, "total": len(items), "items": items},
	})
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// parseInput 同时支持 application/json 与表单（urlencoded / multipart）。
func parseInput(c *webman.Context) (map[string]string, error) {
	ct := strings.ToLower(c.Header("Content-Type"))
	if strings.Contains(ct, "application/json") {
		raw, err := c.Body()
		if err != nil {
			return nil, webman.BadRequest("读取请求体失败")
		}
		if len(strings.TrimSpace(string(raw))) == 0 {
			return map[string]string{}, nil
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, webman.BadRequest("JSON 格式错误")
		}
		out := make(map[string]string, len(m))
		for k, v := range m {
			switch t := v.(type) {
			case nil:
			case string:
				out[k] = t
			case float64:
				out[k] = strconv.FormatFloat(t, 'f', -1, 64)
			case bool:
				out[k] = strconv.FormatBool(t)
			default:
				b, _ := json.Marshal(t)
				out[k] = string(b)
			}
		}
		return out, nil
	}
	vals := c.PostAll()
	out := make(map[string]string, len(vals))
	for k, vs := range vals {
		if len(vs) > 0 {
			out[k] = vs[0]
		}
	}
	return out, nil
}
