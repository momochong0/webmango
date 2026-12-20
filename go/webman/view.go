package webman

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ViewConfig 对应 config/view.yaml。
type ViewConfig struct {
	Dir        string            `json:"dir"`
	Ext        string            `json:"ext"`
	Cache      bool              `json:"cache"`
	AutoReload bool              `json:"auto_reload"`
	Funcs      map[string]string `json:"-"`
}

// View 是基于 html/template 的视图渲染器（自动 HTML 转义，防止 XSS）。
type View struct {
	root  string
	ext   string
	cache bool

	mu    sync.RWMutex
	tpls  map[string]*template.Template
	funcs template.FuncMap
}

// NewView 创建视图渲染器。basePath 用于解析相对目录。
func NewView(cfg ViewConfig, basePath string) *View {
	dir := cfg.Dir
	if dir == "" {
		dir = "app/view"
	}
	if !filepath.IsAbs(dir) && basePath != "" {
		dir = filepath.Join(basePath, dir)
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	ext := cfg.Ext
	if ext == "" {
		ext = ".html"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	funcs := template.FuncMap{
		"json": func(v any) string {
			b, _ := json.Marshal(v)
			return string(b)
		},
		"upper": strings.ToUpper,
		"lower": strings.ToLower,
		"title": func(s string) string {
			if s == "" {
				return s
			}
			return strings.ToUpper(s[:1]) + s[1:]
		},
		"join": strings.Join,
		"date": func(t time.Time, layout string) string {
			if layout == "" {
				layout = "2006-01-02 15:04:05"
			}
			return t.Format(layout)
		},
		"safeHTML": func(s string) template.HTML { return template.HTML(s) },
	}
	return &View{
		root:  dir,
		ext:   ext,
		cache: cfg.Cache && !cfg.AutoReload,
		tpls:  make(map[string]*template.Template, 16),
		funcs: funcs,
	}
}

// Render 渲染视图。name 为相对视图目录的模板名，例如 "home/index" 或 "home/index.html"。
func (v *View) Render(name string, data any) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", fmt.Errorf("非法的视图名: %s", name)
	}
	if filepath.Ext(clean) == "" {
		clean += v.ext
	}
	full := filepath.Join(v.root, clean)
	if !strings.HasPrefix(full, v.root+string(filepath.Separator)) {
		return "", fmt.Errorf("非法的视图名: %s", name)
	}
	var tpl *template.Template
	if v.cache {
		v.mu.RLock()
		tpl = v.tpls[clean]
		v.mu.RUnlock()
	}
	if tpl == nil {
		raw, err := os.ReadFile(full)
		if err != nil {
			return "", fmt.Errorf("读取视图 %s 失败: %w", clean, err)
		}
		tpl, err = template.New(clean).Funcs(v.funcs).Parse(string(raw))
		if err != nil {
			return "", fmt.Errorf("解析视图 %s 失败: %w", clean, err)
		}
		if v.cache {
			v.mu.Lock()
			v.tpls[clean] = tpl
			v.mu.Unlock()
		}
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("渲染视图 %s 失败: %w", clean, err)
	}
	return buf.String(), nil
}
