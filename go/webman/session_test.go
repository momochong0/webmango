package webman

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func testCtxWithCookie(cookie string) *Context {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	app := NewApp(nil, nil, nil)
	return newContext(httptest.NewRecorder(), req, app)
}

func TestSessionSignAndVerify(t *testing.T) {
	// 无密钥：明文 ID；含 "." 的 Cookie 一律拒绝（避免伪造已签名格式）
	m := NewSessionManager(SessionConfig{Driver: "memory"}, "")
	if got := m.sign("abc123"); got != "abc123" {
		t.Fatalf("无密钥时 sign 应原样返回: %q", got)
	}
	if id, ok := m.verify("abc123"); !ok || id != "abc123" {
		t.Fatalf("无密钥 verify 失败: %q %v", id, ok)
	}
	if _, ok := m.verify("abc123.deadbeef"); ok {
		t.Fatal("无密钥时带点的值应被拒绝")
	}
	if _, ok := m.verify(""); ok {
		t.Fatal("空值应被拒绝")
	}

	// 有密钥：HMAC-SHA256 截断 16 位十六进制签名
	m = NewSessionManager(SessionConfig{Driver: "memory", Secret: "s3cret"}, "")
	signed := m.sign("abcdef0123456789")
	id, sig, found := strings.Cut(signed, ".")
	if !found || id != "abcdef0123456789" || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(sig) {
		t.Fatalf("签名格式异常: %q", signed)
	}
	if got, ok := m.verify(signed); !ok || got != id {
		t.Fatalf("合法签名验证失败: %q %v", got, ok)
	}
	// 同一 ID 签名确定
	if m.sign("abcdef0123456789") != signed {
		t.Fatal("签名应为确定性输出")
	}
	// 篡改签名 / 篡改 ID / 去掉签名 / 其他密钥
	badValues := []string{
		id + "." + flipLast(sig),
		flipLast(id) + "." + sig,
		id,
		signed + "x",
		"",
	}
	other := NewSessionManager(SessionConfig{Driver: "memory", Secret: "other"}, "")
	badValues = append(badValues, other.sign(id))
	for _, v := range badValues {
		if _, ok := m.verify(v); ok {
			t.Errorf("非法签名 %q 不应通过验证", v)
		}
	}
}

func TestSessionLoadAndCommit(t *testing.T) {
	m := NewSessionManager(SessionConfig{Driver: "memory", Cookie: "sid", Lifetime: 60, HttpOnly: true, SameSite: "lax", Secure: true, Secret: "k"}, "")

	// 无 Cookie：创建全新 Session，不写存储
	c := testCtxWithCookie("")
	s := m.load(c)
	if len(s.ID()) != 32 || !s.isNew || len(s.data) != 0 {
		t.Fatalf("新 Session 状态异常: id=%q isNew=%v data=%v", s.ID(), s.isNew, s.data)
	}
	// 空的新 Session 无需落盘/下发 Cookie
	m.commit(c, s)
	if len(c.header.Values("Set-Cookie")) != 0 {
		t.Fatalf("空会话不应下发 Cookie: %v", c.header.Values("Set-Cookie"))
	}

	// 写入数据后提交：落盘 + 下发签名 Cookie
	s.Set("user", "alice")
	s.Set("count", 3)
	m.commit(c, s)
	cookies := (&http.Response{Header: c.header}).Cookies()
	if len(cookies) != 1 {
		t.Fatalf("应下发 1 个 Cookie: %v", c.header.Values("Set-Cookie"))
	}
	ck := cookies[0]
	if ck.Name != "sid" || ck.Value != m.sign(s.ID()) || ck.Path != "/" || ck.MaxAge != 60 || !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("Cookie 属性异常: %+v", ck)
	}

	// 携带 Cookie：读回数据，isNew=false
	c2 := testCtxWithCookie("sid=" + ck.Value)
	s2 := m.load(c2)
	if s2.isNew || s2.ID() != s.ID() || s2.String("user") != "alice" || s2.Get("count") != 3 || !s2.Has("user") || s2.Has("nope") {
		t.Fatalf("Session 读取异常: id=%q isNew=%v data=%v", s2.ID(), s2.isNew, s2.All())
	}
	// 未修改直接提交：不重发 Cookie
	m.commit(c2, s2)
	if len(c2.header.Values("Set-Cookie")) != 0 {
		t.Fatalf("未修改的会话不应重发 Cookie: %v", c2.header.Values("Set-Cookie"))
	}

	// All 返回副本，修改副本不影响内部数据
	all := s2.All()
	all["user"] = "mallory"
	if s2.String("user") != "alice" {
		t.Fatal("All() 应返回副本")
	}

	// Delete + 修改后提交：存储更新
	s2.Delete("count")
	m.commit(c2, s2)
	c3 := testCtxWithCookie("sid=" + ck.Value)
	s3 := m.load(c3)
	if s3.Has("count") || s3.String("user") != "alice" {
		t.Fatalf("Delete 后数据异常: %v", s3.All())
	}

	// Destroy：删除存储、清空数据并让 Cookie 立即过期
	s3.Destroy()
	if s3.Has("user") || len(s3.All()) != 0 {
		t.Fatalf("Destroy 后数据应清空: %v", s3.All())
	}
	m.commit(c3, s3)
	del := (&http.Response{Header: c3.header}).Cookies()
	if len(del) != 1 || del[0].MaxAge >= 0 || del[0].Value != "" {
		t.Fatalf("Destroy 应下发 Max-Age<0 的空 Cookie: %+v", del)
	}
	c4 := testCtxWithCookie("sid=" + ck.Value)
	s4 := m.load(c4)
	if !s4.isNew || s4.Has("user") {
		t.Fatalf("Destroy 后旧 Cookie 不应再读到数据: %v", s4.All())
	}

	// 篡改 Cookie：丢弃并新建会话
	c5 := testCtxWithCookie("sid=0123456789abcdef0123456789abcdef.0000000000000000")
	s5 := m.load(c5)
	if !s5.isNew || s5.ID() == "0123456789abcdef0123456789abcdef" {
		t.Fatalf("伪造 Cookie 不应被接受: %v", s5.ID())
	}

	// Session ID 随机性
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		id := m.load(testCtxWithCookie("")).ID()
		if seen[id] {
			t.Fatalf("Session ID 重复: %s", id)
		}
		seen[id] = true
	}
}

func TestSessionMemoryStoreExpiryAndCleanup(t *testing.T) {
	st := newMemoryStore()
	st.write("sess1", map[string]any{"k": "v"}, time.Minute)
	st.write("sess2", map[string]any{"k": "v2"}, 10*time.Millisecond)
	data, ok := st.read("sess1")
	if !ok || data["k"] != "v" {
		t.Fatalf("读取失败: %v %v", data, ok)
	}
	// 返回副本
	data["k"] = "hacked"
	if again, _ := st.read("sess1"); again["k"] != "v" {
		t.Fatal("read 应返回副本")
	}
	time.Sleep(25 * time.Millisecond)
	if _, ok := st.read("sess2"); ok {
		t.Fatal("过期条目应读取失败")
	}
	// 过期读取后被删除
	st.mu.Lock()
	_, exists := st.entries["sess2"]
	st.mu.Unlock()
	if exists {
		t.Fatal("过期条目应在读取时被清理")
	}
	st.destroy("sess1")
	if _, ok := st.read("sess1"); ok {
		t.Fatal("destroy 后不应读到数据")
	}
}

func TestSessionFileStore(t *testing.T) {
	dir := t.TempDir()
	m := NewSessionManager(SessionConfig{Driver: "file", Path: dir, Cookie: "fsid", Lifetime: 120, Secret: "file-key"}, "")
	fs, ok := m.store.(*fileSessionStore)
	if !ok {
		t.Fatalf("driver=file 应使用文件存储: %T", m.store)
	}

	c := testCtxWithCookie("")
	s := m.load(c)
	s.Set("user", "bob")
	m.commit(c, s)

	// 文件已写入且带过期时间
	raw, err := os.ReadFile(filepath.Join(dir, s.ID()+".json"))
	if err != nil {
		t.Fatalf("Session 文件未写入: %v", err)
	}
	if !strings.Contains(string(raw), "bob") || !strings.Contains(string(raw), "expires") {
		t.Fatalf("Session 文件内容异常: %s", raw)
	}

	// 新管理器（模拟 worker 重启）仍可读取文件
	m2 := NewSessionManager(SessionConfig{Driver: "file", Path: dir, Cookie: "fsid", Lifetime: 120, Secret: "file-key"}, "")
	s2 := m2.load(testCtxWithCookie("fsid=" + m.sign(s.ID())))
	if s2.isNew || s2.String("user") != "bob" {
		t.Fatalf("重启后读取文件会话失败: isNew=%v data=%v", s2.isNew, s2.All())
	}

	// 过期文件：读取失败并被删除
	expiredID := "expiredsession000000000000000001"
	writeTestFile(t, filepath.Join(dir, expiredID+".json"), `{"data":{"user":"old"},"expires":1}`)
	if _, ok := fs.read(expiredID); ok {
		t.Fatal("过期文件会话不应读取成功")
	}
	if _, err := os.Stat(filepath.Join(dir, expiredID+".json")); !os.IsNotExist(err) {
		t.Fatalf("过期文件应被删除: %v", err)
	}

	// 损坏文件：读取失败但不 panic
	brokenID := "brokensession0000000000000000001"
	writeTestFile(t, filepath.Join(dir, brokenID+".json"), `{not json`)
	if _, ok := fs.read(brokenID); ok {
		t.Fatal("损坏文件不应读取成功")
	}

	// 非法 Session ID 防目录穿越
	if validSessionID("../etc/passwd") || validSessionID("short") || validSessionID("a/b") || validSessionID("") {
		t.Fatal("非法 Session ID 应被拒绝")
	}
	if !validSessionID("abcdefgh01234567") {
		t.Fatal("合法 Session ID 被误判")
	}
	fs.write("../evil", map[string]any{"x": 1}, time.Minute)
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil.json")); err == nil {
		t.Fatal("非法 ID 不应写出文件")
	}

	// Destroy 删除文件
	fs.destroy(s.ID())
	if _, err := os.Stat(filepath.Join(dir, s.ID()+".json")); !os.IsNotExist(err) {
		t.Fatalf("destroy 后文件应被删除: %v", err)
	}
}

func TestSessionConfigDefaultsAndSameSite(t *testing.T) {
	m := NewSessionManager(SessionConfig{}, "")
	cfg := m.Config()
	if cfg.Cookie != "webmango_session" || cfg.Lifetime != 86400 || cfg.CookiePath != "/" || cfg.SameSite != "lax" {
		t.Fatalf("Session 配置默认值异常: %+v", cfg)
	}
	if _, ok := m.store.(*fileSessionStore); !ok {
		t.Fatalf("driver 为空时应默认使用文件存储: %T", m.store)
	}
	if sameSiteMode("strict") != http.SameSiteStrictMode || sameSiteMode("none") != http.SameSiteNoneMode || sameSiteMode("") != http.SameSiteLaxMode {
		t.Fatal("sameSiteMode 映射异常")
	}
}
