package backup

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

const backupYAML = `
backup:
  admin_token: backup-secret
  dir: backups
  keep: 2
`

func admin() map[string]string { return map[string]string{"X-Admin-Token": "backup-secret"} }

func TestBackupSnapshotListDownloadAndPrune(t *testing.T) {
	app := plugintest.Build(t, backupYAML)
	// 业务方通过过滤器提供待备份数据
	app.Hooks().AddFilter("backup.collect", func(v any, args ...any) any {
		m := v.(webman.M)
		m["articles"] = []webman.M{{"id": 1, "title": "hello"}}
		return m
	})
	var created []string
	app.Hooks().AddAction("backup.created", func(args ...any) {
		if name, ok := args[0].(string); ok {
			created = append(created, name)
		}
	})

	// 1. 未配置/错误 token 一律 403
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		target := "/api/backup/snapshot"
		if method == http.MethodGet {
			target = "/api/backup"
		}
		if rec := plugintest.Do(app, method, target, nil, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s 无 token 应 403: %d", method, target, rec.Code)
		}
		if rec := plugintest.Do(app, method, target, nil, map[string]string{"X-Admin-Token": "wrong"}); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s 错误 token 应 403: %d", method, target, rec.Code)
		}
	}

	// 2. 生成快照（Bearer token 也可用）
	rec := plugintest.Do(app, http.MethodPost, "/api/backup/snapshot", nil, map[string]string{"Authorization": "Bearer backup-secret"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建快照失败: %d %s", rec.Code, rec.Body.String())
	}
	var snap struct {
		Data struct {
			File   string `json:"file"`
			Bytes  int    `json:"bytes"`
			SHA256 string `json:"sha256"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("解析快照响应失败: %v", err)
	}
	if !backupNamePattern.MatchString(snap.Data.File) || snap.Data.Bytes <= 0 || len(snap.Data.SHA256) != 64 {
		t.Fatalf("快照响应异常: %+v", snap.Data)
	}
	if len(created) != 1 || created[0] != snap.Data.File {
		t.Fatalf("backup.created 动作异常: %v", created)
	}

	// 文件真实落盘，内容包含业务数据与插件清单
	dir := filepath.Join(app.RuntimeDir(), "backups")
	raw, err := os.ReadFile(filepath.Join(dir, snap.Data.File))
	if err != nil {
		t.Fatalf("读取备份文件失败: %v", err)
	}
	text := string(raw)
	for _, want := range []string{`"articles"`, `"hello"`, `"plugins"`, `"backup"`, `"created_at"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("备份内容缺少 %s: %s", want, text)
		}
	}
	if strings.Contains(text, "backup-secret") {
		t.Fatalf("备份中不应泄漏 admin_token")
	}

	// 3. 列表
	rec = plugintest.Do(app, http.MethodGet, "/api/backup", nil, admin())
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), snap.Data.File) || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("备份列表异常: %d %s", rec.Code, rec.Body.String())
	}

	// 4. 下载
	rec = plugintest.Do(app, http.MethodGet, "/api/backup/download/"+snap.Data.File, nil, admin())
	if rec.Code != http.StatusOK {
		t.Fatalf("下载失败: %d %s", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, snap.Data.File) {
		t.Fatalf("下载响应头异常: %q", cd)
	}
	if !strings.Contains(rec.Body.String(), `"articles"`) {
		t.Fatalf("下载内容异常: %s", rec.Body.String())
	}
	// 非法文件名（路径穿越/格式错误）
	for _, bad := range []string{"evil.json", "..%2fsecret.json", "backup-1.json"} {
		rec = plugintest.Do(app, http.MethodGet, "/api/backup/download/"+bad, nil, admin())
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Fatalf("非法文件名 %q 应被拒绝: %d", bad, rec.Code)
		}
	}
	// 不存在的合法文件名 → 404
	rec = plugintest.Do(app, http.MethodGet, "/api/backup/download/backup-20000101-000000-000.json", nil, admin())
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在的备份应 404: %d", rec.Code)
	}

	// 5. 保留策略 keep=2：连续再生成 3 份（同秒内文件名序号递增）
	for i := 0; i < 3; i++ {
		rec = plugintest.Do(app, http.MethodPost, "/api/backup/snapshot", nil, admin())
		if rec.Code != http.StatusCreated {
			t.Fatalf("第 %d 次创建快照失败: %d %s", i+2, rec.Code, rec.Body.String())
		}
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/backup", nil, admin())
	var list struct {
		Data struct {
			Total int `json:"total"`
			Items []struct {
				File string `json:"file"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析列表失败: %v", err)
	}
	if list.Data.Total != 2 || len(list.Data.Items) != 2 {
		t.Fatalf("保留策略未生效: %+v", list.Data)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("磁盘上应只剩 2 份备份，实际 %d", len(entries))
	}
	// 列表按最新在前，且文件名互不相同
	if list.Data.Items[0].File == list.Data.Items[1].File {
		t.Fatalf("同秒快照文件名冲突: %+v", list.Data.Items)
	}
	// 被清理掉的是最早的快照
	if _, err := os.Stat(filepath.Join(dir, snap.Data.File)); !os.IsNotExist(err) {
		t.Fatalf("最早的快照应已被清理: %v", err)
	}
}

func TestBackupRestoreFlow(t *testing.T) {
	app := plugintest.Build(t, backupYAML)
	var restoreErr error
	restored := 0
	var restoredData webman.M
	app.Hooks().AddFilter("backup.collect", func(v any, args ...any) any {
		m := v.(webman.M)
		m["articles"] = webman.M{"total": 1, "items": []webman.M{{"id": 1, "title": "hello"}}}
		return m
	})
	app.Hooks().AddFilter("backup.restore", func(v any, args ...any) any {
		if restoreErr != nil {
			return restoreErr
		}
		restored++
		data, _ := args[0].(webman.M)
		restoredData = data
		return nil
	})
	var restoredActions int
	app.Hooks().AddAction("backup.restored", func(args ...any) { restoredActions++ })

	// 先创建一份快照
	rec := plugintest.Do(app, http.MethodPost, "/api/backup/snapshot", nil, admin())
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建快照失败: %d %s", rec.Code, rec.Body.String())
	}
	var snap struct {
		Data struct {
			File string `json:"file"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil || snap.Data.File == "" {
		t.Fatalf("解析快照响应失败: %v %s", err, rec.Body.String())
	}

	// 恢复：未授权 403
	rec = plugintest.Do(app, http.MethodPost, "/api/backup/restore/"+snap.Data.File, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("恢复未授权应 403: %d", rec.Code)
	}
	// 恢复成功：过滤器收到完整数据，动作触发
	rec = plugintest.Do(app, http.MethodPost, "/api/backup/restore/"+snap.Data.File, nil, admin())
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "恢复完成") || !strings.Contains(rec.Body.String(), `"articles"`) {
		t.Fatalf("恢复失败: %d %s", rec.Code, rec.Body.String())
	}
	if restored != 1 || restoredActions != 1 || restoredData["articles"] == nil {
		t.Fatalf("backup.restore 过滤器或动作异常: restored=%d actions=%d data=%v", restored, restoredActions, restoredData)
	}
	// 过滤器返回错误 → 400 且不触发 backup.restored
	restoreErr = fmt.Errorf("boom")
	rec = plugintest.Do(app, http.MethodPost, "/api/backup/restore/"+snap.Data.File, nil, admin())
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "boom") {
		t.Fatalf("恢复失败应返回 400: %d %s", rec.Code, rec.Body.String())
	}
	if restoredActions != 1 {
		t.Fatalf("失败时不应触发 backup.restored: %d", restoredActions)
	}
	restoreErr = nil

	// 损坏的备份文件 → 400
	dir := filepath.Join(app.RuntimeDir(), "backups")
	if err := os.WriteFile(filepath.Join(dir, "backup-20000101-000000-000.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write corrupt backup: %v", err)
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/backup/restore/backup-20000101-000000-000.json", nil, admin())
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "格式错误") {
		t.Fatalf("损坏备份应 400: %d %s", rec.Code, rec.Body.String())
	}
	// 不存在的备份 → 404；非法文件名 → 400
	rec = plugintest.Do(app, http.MethodPost, "/api/backup/restore/backup-20000102-000000-000.json", nil, admin())
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在的备份应 404: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodPost, "/api/backup/restore/evil.json", nil, admin())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法文件名应 400: %d", rec.Code)
	}
}

func TestBackupAdminDisabledWhenTokenEmptyAndMaxBytes(t *testing.T) {
	app := plugintest.Build(t, `
backup:
  admin_token: ""
  max_bytes: 10
`)
	rec := plugintest.Do(app, http.MethodPost, "/api/backup/snapshot", nil, map[string]string{"X-Admin-Token": "x"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin_token") {
		t.Fatalf("未配置 token 应禁用: %d %s", rec.Code, rec.Body.String())
	}

	small := plugintest.Build(t, `
backup:
  admin_token: tok
  max_bytes: 10
`)
	rec = plugintest.Do(small, http.MethodPost, "/api/backup/snapshot", nil, map[string]string{"X-Admin-Token": "tok"})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超过 max_bytes 应返回 413: %d %s", rec.Code, rec.Body.String())
	}
	if names, _ := listBackupFiles(filepath.Join(small.RuntimeDir(), "backups")); len(names) != 0 {
		t.Fatalf("超限时不应落盘: %v", names)
	}
}
