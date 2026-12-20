// Package backup 是备份与导出插件：通过 backup.collect 过滤器收集业务数据，
// 生成带时间戳的 JSON 快照并保存到 runtime/backups，支持列出、下载与按保留数量清理。
//
// 借鉴 UpdraftPlus / All-in-One WP Migration / Duplicator（WordPress 备份迁移）、
// Spatie laravel-backup 与 YznCMS 数据库备份插件的常见能力。
//   - 过滤器 backup.collect：value 为 webman.M，args[0] 为 *webman.Context；
//     业务方追加待备份数据（如文章列表），返回值须为 webman.M 或 map[string]any
//   - 过滤器 backup.restore：value 为 error(nil)，args 为 (data webman.M, *webman.Context)；
//     业务方把快照数据写回自己的存储，返回非 nil error 终止恢复
//   - 动作 backup.restored：参数 (file string, data webman.M, *webman.Context)
//   - 路由（均需 admin_token，默认禁用）：
//     POST /api/backup/snapshot        生成快照
//     GET  /api/backup                 列出快照
//     GET  /api/backup/download/{name} 下载快照
//     POST /api/backup/restore/{name}  恢复快照（触发 backup.restore 过滤器链）
package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// Name 是插件唯一标识。
const Name = "backup"

func init() { webman.RegisterPlugin(New()) }

// New 创建备份与导出插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "备份与导出",
		Version:     "1.0.0",
		Description: "通过 backup.collect 钩子收集业务数据生成 JSON 快照，支持列表、下载与自动清理旧备份",
		Author:      "webmango",
		Tags:        []string{"backup", "export", "migration"},
		Priority:    40,
		Defaults: webman.M{
			"admin_token": "",
			"dir":         "backups", // 相对 runtime 目录，或绝对路径
			"keep":        10,
			"max_bytes":   8 << 20, // 单份快照上限 8MB
		},
		Init: initPlugin,
	}
}

// 文件名：backup-YYYYMMDD-HHMMSS-000.json（同秒内序号递增，按文件名排序即按时间排序）。
var backupNamePattern = regexp.MustCompile(`^backup-[0-9]{8}-[0-9]{6}-[0-9]{3}\.json$`)

func backupDir(a *webman.App) string {
	dir := a.PluginString(Name, "dir", "backups")
	if dir == "" {
		dir = "backups"
	}
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(a.RuntimeDir(), dir)
}

func requireAdmin(a *webman.App, c *webman.Context) error {
	token := a.PluginString(Name, "admin_token", "")
	if token == "" {
		return webman.Forbidden("未配置 backup.admin_token，备份接口已禁用")
	}
	if !webman.AdminTokenValid(c, token) {
		return webman.Forbidden("无效的管理令牌")
	}
	return nil
}

func initPlugin(a *webman.App) error {
	a.Router().POST("/api/backup/snapshot", func(c *webman.Context) error {
		if err := requireAdmin(a, c); err != nil {
			return err
		}
		return snapshot(a, c)
	}).Name("backup.snapshot")
	a.Router().GET("/api/backup", func(c *webman.Context) error {
		if err := requireAdmin(a, c); err != nil {
			return err
		}
		return listHandler(a, c)
	}).Name("backup.list")
	a.Router().GET("/api/backup/download/{name}", func(c *webman.Context) error {
		if err := requireAdmin(a, c); err != nil {
			return err
		}
		name := c.Param("name")
		if !backupNamePattern.MatchString(name) {
			return webman.BadRequest("非法的备份文件名")
		}
		return c.Download(filepath.Join(backupDir(a), name), name)
	}).Name("backup.download")
	a.Router().POST("/api/backup/restore/{name}", func(c *webman.Context) error {
		if err := requireAdmin(a, c); err != nil {
			return err
		}
		return restoreHandler(a, c)
	}).Name("backup.restore")
	return nil
}

// restoreHandler 读取指定快照并交给 backup.restore 过滤器链恢复业务数据。
// 过滤器签名：func(value any, args ...any) any，value 为 error(nil)，
// args[0] 为快照数据 webman.M，args[1] 为 *webman.Context；返回非 nil error 表示恢复失败。
func restoreHandler(a *webman.App, c *webman.Context) error {
	name := c.Param("name")
	if !backupNamePattern.MatchString(name) {
		return webman.BadRequest("非法的备份文件名")
	}
	raw, err := os.ReadFile(filepath.Join(backupDir(a), name))
	if err != nil {
		if os.IsNotExist(err) {
			return webman.NotFound("备份文件不存在")
		}
		return webman.InternalError("读取备份文件失败")
	}
	var data webman.M
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return webman.BadRequest("备份文件格式错误")
	}
	if res := a.Hooks().ApplyFilters("backup.restore", error(nil), data, c); res != nil {
		if rerr, ok := res.(error); ok && rerr != nil {
			return webman.BadRequest("恢复失败: " + rerr.Error())
		}
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	a.Hooks().DoAction("backup.restored", name, data, c)
	return c.JSON(http.StatusOK, webman.M{
		"code":    0,
		"message": "恢复完成",
		"data":    webman.M{"file": name, "keys": keys},
	})
}

func collect(a *webman.App, c *webman.Context) webman.M {
	data := webman.M{
		"created_at": time.Now().Format(time.RFC3339),
		"app":        webman.M{"name": a.Config().String("app.name", "")},
		"plugins":    pluginSummaries(a),
	}
	out := a.Hooks().ApplyFilters("backup.collect", data, c)
	switch m := out.(type) {
	case webman.M:
		if m != nil {
			return m
		}
	case map[string]any:
		if m != nil {
			return webman.M(m)
		}
	}
	return data
}

func pluginSummaries(a *webman.App) []webman.M {
	infos := a.Plugins()
	out := make([]webman.M, 0, len(infos))
	for _, info := range infos {
		out = append(out, webman.M{
			"name":      info.Name,
			"version":   info.Version,
			"enabled":   info.Enabled,
			"installed": info.Installed,
		})
	}
	return out
}

func listBackupFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !backupNamePattern.MatchString(e.Name()) {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

func snapshot(a *webman.App, c *webman.Context) error {
	raw, err := json.MarshalIndent(collect(a, c), "", "  ")
	if err != nil {
		return webman.InternalError("备份编码失败")
	}
	raw = append(raw, '\n')
	if max := a.PluginInt(Name, "max_bytes", 8<<20); max > 0 && len(raw) > max {
		return webman.NewError(http.StatusRequestEntityTooLarge, "备份数据超过大小上限")
	}
	dir := backupDir(a)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return webman.InternalError("创建备份目录失败")
	}
	now := time.Now()
	base := "backup-" + now.Format("20060102-150405") + "-"
	name := base + "000.json"
	for i := 1; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, name)); os.IsNotExist(err) {
			break
		}
		name = fmt.Sprintf("%s%03d.json", base, i)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return webman.InternalError("写入备份文件失败")
	}
	// 只保留最新的 keep 份
	keep := a.PluginInt(Name, "keep", 10)
	if keep > 0 {
		if names, err := listBackupFiles(dir); err == nil && len(names) > keep {
			for _, old := range names[:len(names)-keep] {
				_ = os.Remove(filepath.Join(dir, old))
			}
		}
	}
	sum := sha256.Sum256(raw)
	// 通知其它插件（例如把备份同步到对象存储/通知管理员）
	a.Hooks().DoAction("backup.created", name, len(raw), c)
	return c.JSON(http.StatusCreated, webman.M{
		"code":    0,
		"message": "备份完成",
		"data": webman.M{
			"file":       name,
			"bytes":      len(raw),
			"sha256":     hex.EncodeToString(sum[:]),
			"created_at": now.Format(time.RFC3339),
		},
	})
}

func listHandler(a *webman.App, c *webman.Context) error {
	dir := backupDir(a)
	names, err := listBackupFiles(dir)
	if err != nil {
		return webman.InternalError("读取备份目录失败")
	}
	items := make([]webman.M, 0, len(names))
	for i := len(names) - 1; i >= 0; i-- {
		name := names[i]
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		items = append(items, webman.M{
			"file":       name,
			"bytes":      fi.Size(),
			"created_at": fi.ModTime().Format(time.RFC3339),
		})
	}
	return c.JSON(http.StatusOK, webman.M{
		"code":    0,
		"message": "ok",
		"data":    webman.M{"total": len(items), "items": items},
	})
}
