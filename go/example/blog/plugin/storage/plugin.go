// Package storage 是对象存储 / 媒体库插件：支持 local（本地磁盘）与 s3（S3 兼容协议：
// 阿里云 OSS / 腾讯云 COS / 七牛 Kodo / MinIO 等）两种驱动，提供上传、列表、读取、删除接口。
//
// 合并的代表插件能力：ThinkCMF 阿里云 OSS 插件、YznCMS 七牛/阿里云 OSS/腾讯云 COS、Halo plugin-alioss /
// plugin-s3、Spatie laravel-medialibrary（媒体库）、Intervention Image（内容类型识别）。
package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "storage"

func init() { webman.RegisterPlugin(New()) }

// New 创建对象存储插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "对象存储与媒体库",
		Version:     "1.0.0",
		Description: "local / S3 兼容（OSS/COS/MinIO）驱动，上传、列表、读取、删除与访问 URL",
		Author:      "webmango",
		Tags:        []string{"storage", "media", "oss", "s3"},
		Priority:    60,
		Defaults: webman.M{
			"driver":             "local", // local | s3
			"admin_token":        "",
			"max_bytes":          5 << 20,
			"allowed_extensions": []any{},
			"local": webman.M{
				"dir":             "storage", // 相对 runtime 目录
				"public_base_url": "/storage",
			},
			"s3": webman.M{
				"endpoint":        "",
				"region":          "us-east-1",
				"bucket":          "webmango",
				"access_key":      "",
				"secret_key":      "",
				"path_style":      true,
				"public_base_url": "", // 为空时通过本插件 /storage/{key} 代理读取
			},
		},
		Init: initPlugin,
	}
}

// Object 是媒体库中的一个对象。
type Object struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"last_modified,omitempty"`
}

// Driver 是存储驱动接口；新增对象存储厂商只需实现该接口。
type Driver interface {
	Name() string
	Put(ctx context.Context, key string, data []byte, contentType string) error
	Get(ctx context.Context, key string) ([]byte, string, error)
	Delete(ctx context.Context, key string) error
	List(ctx context.Context, prefix string) ([]Object, error)
	PublicURL(key string) string // 可选：外部可直接访问的 URL，返回空串表示走插件代理
}

// Manager 持有当前驱动与配置。
type Manager struct {
	app        *webman.App
	driver     Driver
	adminToken string
	maxBytes   int64
	allowedExt map[string]bool
}

func confString(m map[string]any, key, def string) string {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" {
		return def
	}
	return s
}

func confBool(m map[string]any, key string, def bool) bool {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		if strings.EqualFold(t, "false") || t == "0" {
			return false
		}
		if strings.EqualFold(t, "true") || t == "1" {
			return true
		}
	}
	return def
}

func newManager(a *webman.App) (*Manager, error) {
	m := &Manager{
		app:        a,
		adminToken: a.PluginString(Name, "admin_token", ""),
		maxBytes:   int64(a.PluginInt(Name, "max_bytes", 5<<20)),
		allowedExt: make(map[string]bool),
	}
	if m.maxBytes <= 0 {
		m.maxBytes = 5 << 20
	}
	if raw, ok := a.PluginSetting(Name, "allowed_extensions"); ok {
		for _, ext := range webman.SliceStrings(raw) {
			ext = strings.ToLower(strings.TrimSpace(ext))
			if ext == "" {
				continue
			}
			if !strings.HasPrefix(ext, ".") {
				ext = "." + ext
			}
			m.allowedExt[ext] = true
		}
	}
	driverName := strings.ToLower(a.PluginString(Name, "driver", "local"))
	switch driverName {
	case "", "local":
		raw, _ := a.PluginSetting(Name, "local")
		cfg := webman.MapSetting(raw)
		dir := confString(cfg, "dir", "storage")
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(a.RuntimeDir(), dir)
		}
		base := confString(cfg, "public_base_url", "/storage")
		m.driver = &LocalDriver{dir: dir, publicBase: strings.TrimRight(base, "/")}
	case "s3", "s3-compatible":
		raw, _ := a.PluginSetting(Name, "s3")
		d, err := newS3Driver(webman.MapSetting(raw))
		if err != nil {
			return nil, err
		}
		m.driver = d
	default:
		return nil, &configError{msg: "不支持的存储驱动: " + driverName + "（可选 local / s3）"}
	}
	return m, nil
}

type configError struct{ msg string }

func (e *configError) Error() string { return e.msg }

// Driver 返回当前驱动。
func (m *Manager) Driver() Driver { return m.driver }

func (m *Manager) extAllowed(ext string) bool {
	if len(m.allowedExt) == 0 {
		return true
	}
	return m.allowedExt[strings.ToLower(ext)]
}

// cleanKey 规整并校验对象 key：禁止绝对路径、.. 段与控制字符。
func cleanKey(key string) string {
	key = strings.TrimSpace(strings.ReplaceAll(key, "\\", "/"))
	if key == "" {
		return ""
	}
	if strings.ContainsAny(key, "\x00\r\n\t") {
		return ""
	}
	key = strings.TrimLeft(key, "/")
	clean := filepath.ToSlash(filepath.Clean(key))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasSuffix(clean, "/") {
		return ""
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return ""
		}
	}
	if len(clean) > 300 {
		return ""
	}
	return clean
}

func escapeKeyPath(key string) string {
	parts := strings.Split(key, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (m *Manager) urlFor(key string) string {
	if u := m.driver.PublicURL(key); u != "" {
		return u
	}
	return "/storage/" + escapeKeyPath(key)
}

func sanitizeExt(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == "" || len(ext) > 10 || strings.ContainsAny(ext, "/\\") {
		return ""
	}
	var b strings.Builder
	for _, r := range ext {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' {
			b.WriteRune(r)
		}
	}
	ext = b.String()
	if ext == "." || ext == "" {
		return ""
	}
	return ext
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(buf)
}

func (m *Manager) buildKey(filename, customKey string, now time.Time) string {
	if strings.TrimSpace(customKey) != "" {
		return cleanKey(customKey) // 明确指定 key 时非法即返回空串
	}
	return "uploads/" + now.Format("200601") + "/" + now.Format("20060102-150405") + "-" + randomHex(4) + sanitizeExt(filename)
}

func initPlugin(a *webman.App) error {
	m, err := newManager(a)
	if err != nil {
		return err
	}
	webman.Set(m)
	a.Container().Instance("plugin."+Name, m)

	guard := func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			if m.adminToken == "" {
				return webman.Forbidden("未配置 storage.admin_token，存储管理接口已禁用")
			}
			if !webman.AdminTokenValid(c, m.adminToken) {
				return webman.Forbidden("无效的管理令牌")
			}
			return next(c)
		}
	}

	// 上传：multipart/form-data，字段 file（可选 key、content_type）
	a.Router().POST("/api/storage/upload", func(c *webman.Context) error {
		fh, err := c.UploadFile("file")
		if err != nil {
			return webman.BadRequest("缺少上传文件字段 file")
		}
		if fh.Size > m.maxBytes {
			return webman.NewError(http.StatusRequestEntityTooLarge, "文件超过大小上限")
		}
		ext := sanitizeExt(fh.Filename)
		if !m.extAllowed(ext) {
			return webman.BadRequest("不支持的文件类型: " + ext)
		}
		f, err := fh.Open()
		if err != nil {
			return webman.BadRequest("读取上传文件失败")
		}
		data := make([]byte, 0, fh.Size)
		buf := make([]byte, 32*1024)
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				data = append(data, buf[:n]...)
				if int64(len(data)) > m.maxBytes {
					_ = f.Close()
					return webman.NewError(http.StatusRequestEntityTooLarge, "文件超过大小上限")
				}
			}
			if rerr != nil {
				break
			}
		}
		_ = f.Close()
		key := m.buildKey(fh.Filename, c.Post("key"), time.Now())
		if key == "" {
			return webman.BadRequest("非法的文件 key")
		}
		ct := strings.TrimSpace(c.Post("content_type"))
		if ct == "" {
			ct = fh.Header.Get("Content-Type")
		}
		if ct == "" || ct == "application/octet-stream" {
			ct = http.DetectContentType(data)
		}
		if err := m.driver.Put(c.Request.Context(), key, data, ct); err != nil {
			c.Log().Errorf("storage put 失败: %v", err)
			return webman.InternalError("存储写入失败")
		}
		sum := sha256.Sum256(data)
		return c.JSON(http.StatusCreated, webman.M{
			"code":    0,
			"message": "ok",
			"data": webman.M{
				"key":          key,
				"url":          m.urlFor(key),
				"size":         len(data),
				"sha256":       hex.EncodeToString(sum[:]),
				"content_type": ct,
				"driver":       m.driver.Name(),
			},
		})
	}, guard).Name("storage.upload")

	// 列出对象（?prefix=）
	a.Router().GET("/api/storage/files", func(c *webman.Context) error {
		prefix := c.Query("prefix")
		objs, err := m.driver.List(c.Request.Context(), prefix)
		if err != nil {
			c.Log().Errorf("storage list 失败: %v", err)
			return webman.InternalError("读取对象列表失败")
		}
		if objs == nil {
			objs = []Object{}
		}
		return c.JSON(http.StatusOK, webman.M{
			"code":    0,
			"message": "ok",
			"data":    webman.M{"driver": m.driver.Name(), "total": len(objs), "items": objs},
		})
	}, guard).Name("storage.files")

	// 删除对象
	a.Router().DELETE("/api/storage/files/{key:*}", func(c *webman.Context) error {
		key := cleanKey(c.Param("key"))
		if key == "" {
			return webman.BadRequest("非法的文件 key")
		}
		if err := m.driver.Delete(c.Request.Context(), key); err != nil {
			if os.IsNotExist(err) {
				return webman.NotFound("文件不存在")
			}
			c.Log().Errorf("storage delete 失败: %v", err)
			return webman.InternalError("删除文件失败")
		}
		return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "deleted", "data": webman.M{"key": key, "deleted": true}})
	}, guard).Name("storage.delete")

	// 读取对象（公共访问；s3 配置了 public_base_url 时业务可直接用返回的 url 走 CDN）
	a.Router().GET("/storage/{key:*}", func(c *webman.Context) error {
		key := cleanKey(c.Param("key"))
		if key == "" {
			return webman.NotFound("文件不存在")
		}
		data, ct, err := m.driver.Get(c.Request.Context(), key)
		if err != nil {
			if os.IsNotExist(err) {
				return webman.NotFound("文件不存在")
			}
			c.Log().Errorf("storage get 失败: %v", err)
			return webman.InternalError("读取文件失败")
		}
		c.WithHeader("Cache-Control", "public, max-age=31536000, immutable")
		c.WithHeader("X-Storage-Driver", m.driver.Name())
		return c.Blob(http.StatusOK, ct, data)
	}).Name("storage.show")
	return nil
}
