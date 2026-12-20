package webman

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Config 是 webman 风格的配置中心：config 目录下每个 YAML/JSON 文件对应一个顶级命名空间，
// 例如 config/server.yaml 可通过 Get("server.listen") 读取。
type Config struct {
	dir  string
	mu   sync.RWMutex
	data map[string]any
}

var (
	defaultConfigMu sync.RWMutex
	defaultConfig   *Config
)

// LoadConfig 读取配置目录下所有 .yaml/.yml/.json 文件。
func LoadConfig(dir string) (*Config, error) {
	c := &Config{dir: dir, data: map[string]any{}}
	if err := c.Reload(); err != nil {
		return nil, err
	}
	return c, nil
}

// Reload 重新读取磁盘上的配置文件。
func (c *Config) Reload() error {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return fmt.Errorf("读取配置目录 %s 失败: %w", c.dir, err)
	}
	data := make(map[string]any, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yaml" && ext != ".yml" && ext != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(c.dir, e.Name()))
		if err != nil {
			return err
		}
		raw = []byte(expandEnv(string(raw)))
		var v any
		if ext == ".json" {
			if err := json.Unmarshal(raw, &v); err != nil {
				return fmt.Errorf("解析配置 %s 失败: %w", e.Name(), err)
			}
		} else {
			if err := yaml.Unmarshal(raw, &v); err != nil {
				return fmt.Errorf("解析配置 %s 失败: %w", e.Name(), err)
			}
		}
		key := strings.TrimSuffix(e.Name(), ext)
		data[key] = normalizeMap(v)
	}
	c.mu.Lock()
	c.data = data
	c.mu.Unlock()
	return nil
}

func (c *Config) Dir() string {
	if c == nil {
		return ""
	}
	return c.dir
}

// Get 按点分路径读取配置，例如 "server.count"。
func (c *Config) Get(path string) (any, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	cur := any(c.data)
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok := m[part]
		if !ok {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

func (c *Config) String(path, def string) string {
	v, ok := c.Get(path)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(t)
	}
}

func (c *Config) Int(path string, def int) int {
	v, ok := c.Get(path)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	}
	return def
}

func (c *Config) Float(path string, def float64) float64 {
	v, ok := c.Get(path)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return f
		}
	}
	return def
}

func (c *Config) Bool(path string, def bool) bool {
	v, ok := c.Get(path)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(t)); err == nil {
			return b
		}
	case int:
		return t != 0
	}
	return def
}

// Duration 读取时长：数字按秒解释，字符串支持 "500ms"、"10s" 等。
func (c *Config) Duration(path string, def time.Duration) time.Duration {
	v, ok := c.Get(path)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case int:
		return time.Duration(t) * time.Second
	case int64:
		return time.Duration(t) * time.Second
	case float64:
		return time.Duration(t * float64(time.Second))
	case string:
		if d, err := time.ParseDuration(strings.TrimSpace(t)); err == nil {
			return d
		}
	}
	return def
}

// Strings 读取字符串列表。
func (c *Config) Strings(path string) []string {
	v, ok := c.Get(path)
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if item == nil {
				continue
			}
			out = append(out, fmt.Sprint(item))
		}
		return out
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	}
	return nil
}

// Map 读取子映射。
func (c *Config) Map(path string) map[string]any {
	v, ok := c.Get(path)
	if !ok {
		return nil
	}
	m, _ := v.(map[string]any)
	return m
}

// Section 返回某个命名空间下的全部键值。
func (c *Config) Section(name string) map[string]any {
	return c.Map(name)
}

var envPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::([^}]*))?\}`)

func expandEnv(s string) string {
	return envPattern.ReplaceAllStringFunc(s, func(m string) string {
		sub := envPattern.FindStringSubmatch(m)
		if v, ok := os.LookupEnv(sub[1]); ok && v != "" {
			return v
		}
		if sub[2] != "" {
			return sub[2]
		}
		return ""
	})
}

func normalizeMap(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = normalizeMap(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = normalizeMap(val)
		}
		return out
	case []any:
		for i := range t {
			t[i] = normalizeMap(t[i])
		}
		return t
	default:
		return v
	}
}

// Has 判断配置路径是否存在。
func (c *Config) Has(path string) bool {
	_, ok := c.Get(path)
	return ok
}

// Unmarshal 把指定配置路径下的节点按 JSON 标签解码到 dst。
func (c *Config) Unmarshal(path string, dst any) error {
	v, ok := c.Get(path)
	if !ok || v == nil {
		return fmt.Errorf("配置项 %s 不存在", path)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("配置项 %s 序列化失败: %w", path, err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("配置项 %s 解析失败: %w", path, err)
	}
	return nil
}

// SetConfig 设置全局默认配置。
func SetConfig(c *Config) {
	defaultConfigMu.Lock()
	defaultConfig = c
	defaultConfigMu.Unlock()
}

// Cfg 返回全局默认配置（可能为 nil，方法对 nil 安全）。
func Cfg() *Config {
	defaultConfigMu.RLock()
	defer defaultConfigMu.RUnlock()
	return defaultConfig
}
