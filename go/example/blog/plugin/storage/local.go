package storage

import (
	"context"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// LocalDriver 把对象保存到本地磁盘（默认 runtime/storage），通过 /storage/{key} 访问。
type LocalDriver struct {
	dir        string
	publicBase string
}

// Name 返回驱动名。
func (d *LocalDriver) Name() string { return "local" }

func (d *LocalDriver) pathFor(key string) string {
	return filepath.Join(d.dir, filepath.FromSlash(key))
}

// Put 写入对象（自动创建父目录）。
func (d *LocalDriver) Put(_ context.Context, key string, data []byte, _ string) error {
	path := d.pathFor(key)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// Get 读取对象；内容类型优先按扩展名推断，其次按内容嗅探。
func (d *LocalDriver) Get(_ context.Context, key string) ([]byte, string, error) {
	data, err := os.ReadFile(d.pathFor(key))
	if err != nil {
		return nil, "", err
	}
	ct := mime.TypeByExtension(filepath.Ext(key))
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	return data, ct, nil
}

// Delete 删除对象；不存在时返回 os.ErrNotExist（包装在 *PathError 中）。
func (d *LocalDriver) Delete(_ context.Context, key string) error {
	return os.Remove(d.pathFor(key))
}

// List 递归列出对象，可按 key 前缀过滤。
func (d *LocalDriver) List(_ context.Context, prefix string) ([]Object, error) {
	if _, err := os.Stat(d.dir); err != nil {
		if os.IsNotExist(err) {
			return []Object{}, nil
		}
		return nil, err
	}
	prefix = strings.TrimLeft(strings.TrimSpace(prefix), "/")
	out := make([]Object, 0)
	err := filepath.WalkDir(d.dir, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if de.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(d.dir, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if prefix != "" && !strings.HasPrefix(key, prefix) {
			return nil
		}
		info, err := de.Info()
		if err != nil {
			return nil
		}
		out = append(out, Object{Key: key, Size: info.Size(), LastModified: info.ModTime().UTC()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// PublicURL 返回公共访问地址（public_base_url + 转义后的 key）。
func (d *LocalDriver) PublicURL(key string) string {
	base := strings.TrimRight(d.publicBase, "/")
	if base == "" {
		return ""
	}
	return base + "/" + escapeKeyPath(key)
}
