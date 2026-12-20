package webman

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// SessionConfig 对应 config/session.yaml。
type SessionConfig struct {
	Driver     string `json:"driver"` // file | memory
	Path       string `json:"path"`
	Cookie     string `json:"cookie"`
	Lifetime   int    `json:"lifetime"` // 秒
	HttpOnly   bool   `json:"http_only"`
	SameSite   string `json:"same_site"` // lax | strict | none
	Secure     bool   `json:"secure"`
	Secret     string `json:"secret"` // 非空时对 Session ID 做 HMAC 签名，防止伪造
	CookiePath string `json:"cookie_path"`
}

// SessionManager 管理 Session 的存储与签名。每个 worker 进程持有一个实例。
type SessionManager struct {
	cfg   SessionConfig
	store sessionStore
}

type sessionStore interface {
	read(id string) (map[string]any, bool)
	write(id string, data map[string]any, ttl time.Duration)
	destroy(id string)
}

// NewSessionManager 根据配置创建 Session 管理器；basePath 用于解析相对路径。
func NewSessionManager(cfg SessionConfig, basePath string) *SessionManager {
	if cfg.Cookie == "" {
		cfg.Cookie = "webmango_session"
	}
	if cfg.Lifetime <= 0 {
		cfg.Lifetime = 86400
	}
	if cfg.CookiePath == "" {
		cfg.CookiePath = "/"
	}
	if cfg.SameSite == "" {
		cfg.SameSite = "lax"
	}
	driver := strings.ToLower(cfg.Driver)
	var store sessionStore
	switch driver {
	case "memory":
		store = newMemoryStore()
	default:
		dir := cfg.Path
		if dir == "" {
			dir = "runtime/session"
		}
		if !filepath.IsAbs(dir) && basePath != "" {
			dir = filepath.Join(basePath, dir)
		}
		_ = os.MkdirAll(dir, 0o755)
		store = &fileSessionStore{dir: dir}
	}
	return &SessionManager{cfg: cfg, store: store}
}

// Config 返回配置副本。
func (m *SessionManager) Config() SessionConfig { return m.cfg }

func (m *SessionManager) sign(id string) string {
	if m.cfg.Secret == "" {
		return id
	}
	mac := hmac.New(sha256.New, []byte(m.cfg.Secret))
	mac.Write([]byte(id))
	return id + "." + hex.EncodeToString(mac.Sum(nil))[:16]
}

func (m *SessionManager) verify(v string) (string, bool) {
	if v == "" {
		return "", false
	}
	if m.cfg.Secret == "" {
		if strings.Contains(v, ".") {
			return "", false
		}
		return v, true
	}
	id, _, ok := strings.Cut(v, ".")
	if !ok {
		return "", false
	}
	want := m.sign(id)
	if !hmac.Equal([]byte(want), []byte(v)) {
		return "", false
	}
	return id, true
}

func (m *SessionManager) load(c *Context) *Session {
	id, ok := m.verify(c.Cookie(m.cfg.Cookie))
	s := &Session{mgr: m, id: id, isNew: true}
	if ok {
		if data, found := m.store.read(id); found {
			s.data = data
			s.isNew = false
		}
	}
	if s.data == nil {
		s.data = make(map[string]any, 4)
	}
	if s.id == "" || s.isNew {
		s.id = randomID(16)
	}
	return s
}

// commit 在请求处理完成后保存 Session 并写入 Cookie。
func (m *SessionManager) commit(c *Context, s *Session) {
	if s == nil {
		return
	}
	ttl := time.Duration(m.cfg.Lifetime) * time.Second
	maxAge := m.cfg.Lifetime
	ckPath := m.cfg.CookiePath
	if s.destroyed {
		m.store.destroy(s.id)
		c.SetCookie(&http.Cookie{Name: m.cfg.Cookie, Value: "", Path: ckPath, MaxAge: -1, HttpOnly: m.cfg.HttpOnly, Secure: m.cfg.Secure, SameSite: sameSiteMode(m.cfg.SameSite)})
		return
	}
	if s.dirty || (s.isNew && len(s.data) > 0) {
		m.store.write(s.id, s.data, ttl)
		c.SetCookie(&http.Cookie{Name: m.cfg.Cookie, Value: m.sign(s.id), Path: ckPath, MaxAge: maxAge, HttpOnly: m.cfg.HttpOnly, Secure: m.cfg.Secure, SameSite: sameSiteMode(m.cfg.SameSite)})
	}
}

// Session 是单个用户的会话数据。
type Session struct {
	mgr       *SessionManager
	id        string
	data      map[string]any
	isNew     bool
	dirty     bool
	destroyed bool
}

// ID 返回 Session ID。
func (s *Session) ID() string { return s.id }

// Get 读取值。
func (s *Session) Get(key string) any { return s.data[key] }

// String 读取字符串值。
func (s *Session) String(key string) string {
	v, _ := s.data[key].(string)
	return v
}

// Set 写入值。
func (s *Session) Set(key string, v any) *Session {
	s.data[key] = v
	s.dirty = true
	s.destroyed = false
	return s
}

// Has 判断键是否存在。
func (s *Session) Has(key string) bool {
	_, ok := s.data[key]
	return ok
}

// Delete 删除键。
func (s *Session) Delete(key string) *Session {
	delete(s.data, key)
	s.dirty = true
	return s
}

// All 返回全部会话数据副本。
func (s *Session) All() map[string]any {
	out := make(map[string]any, len(s.data))
	for k, v := range s.data {
		out[k] = v
	}
	return out
}

// Destroy 销毁整个会话（退出登录）。
func (s *Session) Destroy() {
	s.data = map[string]any{}
	s.dirty = false
	s.destroyed = true
}

// ---------- 存储驱动 ----------

type memEntry struct {
	data    map[string]any
	expires time.Time
}

type memorySessionStore struct {
	mu      sync.Mutex
	entries map[string]*memEntry
}

func newMemoryStore() *memorySessionStore {
	return &memorySessionStore{entries: make(map[string]*memEntry)}
}

func (s *memorySessionStore) read(id string) (map[string]any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok {
		return nil, false
	}
	if time.Now().After(e.expires) {
		delete(s.entries, id)
		return nil, false
	}
	return cloneMap(e.data), true
}

func (s *memorySessionStore) write(id string, data map[string]any, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 简单的惰性清理：条目过多时清理过期项
	if len(s.entries) > 10000 {
		now := time.Now()
		for k, e := range s.entries {
			if now.After(e.expires) {
				delete(s.entries, k)
			}
		}
	}
	s.entries[id] = &memEntry{data: cloneMap(data), expires: time.Now().Add(ttl)}
}

func (s *memorySessionStore) destroy(id string) {
	s.mu.Lock()
	delete(s.entries, id)
	s.mu.Unlock()
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

type fileSessionRecord struct {
	Data    map[string]any `json:"data"`
	Expires int64          `json:"expires"`
}

type fileSessionStore struct {
	dir string
}

func (s *fileSessionStore) file(id string) string {
	return filepath.Join(s.dir, id+".json")
}

func (s *fileSessionStore) read(id string) (map[string]any, bool) {
	if !validSessionID(id) {
		return nil, false
	}
	raw, err := os.ReadFile(s.file(id))
	if err != nil {
		return nil, false
	}
	var rec fileSessionRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, false
	}
	if time.Now().Unix() > rec.Expires || rec.Data == nil {
		_ = os.Remove(s.file(id))
		return nil, false
	}
	return rec.Data, true
}

func (s *fileSessionStore) write(id string, data map[string]any, ttl time.Duration) {
	if !validSessionID(id) {
		return
	}
	rec := fileSessionRecord{Data: data, Expires: time.Now().Add(ttl).Unix()}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	tmp := s.file(id) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, s.file(id))
}

func (s *fileSessionStore) destroy(id string) {
	if !validSessionID(id) {
		return
	}
	_ = os.Remove(s.file(id))
}

func validSessionID(id string) bool {
	if len(id) < 8 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func sameSiteMode(s string) http.SameSite {
	switch strings.ToLower(s) {
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteLaxMode
	}
}
