// Package users 是用户与权限插件：邮箱注册/登录、Bearer Token（类似 Sanctum）、
// 角色-权限 RBAC（类似 Spatie Permission）、TOTP 两步验证（RFC 6238）与通用 OAuth2 第三方登录（类似 Socialite）。
//
// 合并的代表插件能力：webman 用户模块、Laravel Sanctum、Spatie laravel-permission、Laravel Socialite、
// Two Factor（2FA）、YznCMS 第三方登录/VIP/2FA。
package users

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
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
const Name = "users"

func init() { webman.RegisterPlugin(New()) }

// New 创建用户与权限插件。
func New() *webman.Plugin {
	return &webman.Plugin{
		Name:        Name,
		Title:       "用户与权限",
		Version:     "1.0.0",
		Description: "注册登录、Bearer Token、RBAC 角色权限、TOTP 两步验证与通用 OAuth2 第三方登录",
		Author:      "webmango",
		Tags:        []string{"users", "auth", "rbac", "oauth", "2fa"},
		Priority:    80,
		Defaults: webman.M{
			"allow_register":      true,
			"min_password_length": 8,
			"token_ttl_hours":     24,
			"default_role":        "user",
			"roles": webman.M{
				"admin":  []any{"*"},
				"editor": []any{"articles.read", "articles.write", "users.view"},
				"user":   []any{},
			},
			"seed_users":      []any{}, // [{name,email,password,roles:[admin]}]，启动时创建（已存在邮箱则跳过）
			"oauth_providers": webman.M{},
		},
		Init: initPlugin,
	}
}

type record struct {
	ID           int
	Name         string
	Email        string
	PasswordHash string
	Salt         string
	Roles        []string
	Providers    map[string]string // provider -> provider user id
	TOTPSecret   string
	PendingTOTP  string
	TOTPEnabled  bool
	CreatedAt    time.Time
}

// PublicUser 是可安全返回给客户端的用户视图。
type PublicUser struct {
	ID          int       `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	Roles       []string  `json:"roles"`
	TOTPEnabled bool      `json:"totp_enabled"`
	Providers   []string  `json:"providers,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type tokenInfo struct {
	userID    int
	expiresAt time.Time
}

// Manager 保存用户、Token、角色与 OAuth state（每个 worker 进程一份）。
type Manager struct {
	app           *webman.App
	mu            sync.RWMutex
	users         map[int]*record
	byEmail       map[string]int
	tokens        map[string]tokenInfo // sha256(token) -> tokenInfo
	states        map[string]oauthState
	roles         map[string][]string
	oauth         map[string]oauthProvider
	nextID        int
	allowRegister bool
	minPassword   int
	tokenTTL      time.Duration
	defaultRole   string
}

func cloneRecord(r *record) *record {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Roles = append([]string(nil), r.Roles...)
	cp.Providers = make(map[string]string, len(r.Providers))
	for k, v := range r.Providers {
		cp.Providers[k] = v
	}
	return &cp
}

func publicUser(r *record) PublicUser {
	providers := make([]string, 0, len(r.Providers))
	for k := range r.Providers {
		providers = append(providers, k)
	}
	sort.Strings(providers)
	roles := make([]string, len(r.Roles))
	copy(roles, r.Roles)
	return PublicUser{
		ID:          r.ID,
		Name:        r.Name,
		Email:       r.Email,
		Roles:       roles,
		TOTPEnabled: r.TOTPEnabled,
		Providers:   providers,
		CreatedAt:   r.CreatedAt,
	}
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

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("users: crypto/rand 失败: " + err.Error())
	}
	return hex.EncodeToString(buf)
}

func newSalt() string { return randomHex(16) }

const pbkdf2Iterations = 50000

// pbkdf2SHA256 是 RFC 2898 PBKDF2-HMAC-SHA256 的标准实现（不引入外部依赖）。
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	dk := make([]byte, 0, numBlocks*hashLen)
	var blockBuf [4]byte
	for block := 1; block <= numBlocks; block++ {
		blockBuf[0] = byte(block >> 24)
		blockBuf[1] = byte(block >> 16)
		blockBuf[2] = byte(block >> 8)
		blockBuf[3] = byte(block)
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		mac.Write(blockBuf[:])
		u := mac.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func hashPassword(password, saltHex string) string {
	salt, _ := hex.DecodeString(saltHex)
	return hex.EncodeToString(pbkdf2SHA256([]byte(password), salt, pbkdf2Iterations, 32))
}

func verifyPassword(password, saltHex, wantHex string) bool {
	if saltHex == "" || wantHex == "" {
		return false
	}
	got := hashPassword(password, saltHex)
	return subtle.ConstantTimeCompare([]byte(got), []byte(wantHex)) == 1
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

var emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func normalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func toMaps(raw any) []map[string]any {
	switch v := raw.(type) {
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, it := range v {
			if m := webman.MapSetting(it); m != nil {
				out = append(out, m)
			}
		}
		return out
	case []map[string]any:
		return v
	}
	return nil
}

func newManager(a *webman.App) *Manager {
	minPw := a.PluginInt(Name, "min_password_length", 8)
	if minPw < 4 {
		minPw = 4
	}
	ttlHours := a.PluginInt(Name, "token_ttl_hours", 24)
	if ttlHours <= 0 {
		ttlHours = 24
	}
	m := &Manager{
		app:           a,
		users:         make(map[int]*record),
		byEmail:       make(map[string]int),
		tokens:        make(map[string]tokenInfo),
		states:        make(map[string]oauthState),
		roles:         make(map[string][]string),
		oauth:         parseOAuthProviders(a),
		allowRegister: a.PluginBool(Name, "allow_register", true),
		minPassword:   minPw,
		tokenTTL:      time.Duration(ttlHours) * time.Hour,
		defaultRole:   a.PluginString(Name, "default_role", "user"),
	}
	if raw, ok := a.PluginSetting(Name, "roles"); ok {
		for role, v := range webman.MapSetting(raw) {
			m.roles[role] = webman.SliceStrings(v)
		}
	}
	if m.defaultRole == "" {
		m.defaultRole = "user"
	}
	if _, ok := m.roles[m.defaultRole]; !ok {
		m.roles[m.defaultRole] = []string{}
	}
	// 预置用户（类似数据库 seed）
	if raw, ok := a.PluginSetting(Name, "seed_users"); ok {
		for _, item := range toMaps(raw) {
			email := normalizeEmail(confString(item, "email", ""))
			password := confString(item, "password", "")
			if email == "" || password == "" {
				continue
			}
			if _, exists := m.byEmail[email]; exists {
				continue
			}
			roles := webman.SliceStrings(item["roles"])
			if len(roles) == 0 {
				roles = []string{m.defaultRole}
			}
			name := confString(item, "name", strings.SplitN(email, "@", 2)[0])
			m.createUserLocked(name, email, password, roles)
		}
	}
	return m
}

func (m *Manager) createUserLocked(name, email, password string, roles []string) *record {
	salt := newSalt()
	m.nextID++
	rec := &record{
		ID:           m.nextID,
		Name:         name,
		Email:        email,
		Salt:         salt,
		PasswordHash: hashPassword(password, salt),
		Roles:        append([]string(nil), roles...),
		Providers:    map[string]string{},
		CreatedAt:    time.Now(),
	}
	m.users[rec.ID] = rec
	if email != "" {
		m.byEmail[email] = rec.ID
	}
	return rec
}

func (m *Manager) issueToken(userID int) (string, time.Time) {
	token := randomHex(32)
	exp := time.Now().Add(m.tokenTTL)
	m.mu.Lock()
	now := time.Now()
	for k, ti := range m.tokens {
		if now.After(ti.expiresAt) {
			delete(m.tokens, k)
		}
	}
	m.tokens[tokenHash(token)] = tokenInfo{userID: userID, expiresAt: exp}
	m.mu.Unlock()
	return token, exp
}

func (m *Manager) authenticate(c *webman.Context) (*record, string, error) {
	auth := strings.TrimSpace(c.Header("Authorization"))
	if auth == "" {
		return nil, "", webman.Unauthorized("缺少 Authorization: Bearer <token>")
	}
	parts := strings.SplitN(auth, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
		return nil, "", webman.Unauthorized("Authorization 头格式应为 Bearer <token>")
	}
	th := tokenHash(strings.TrimSpace(parts[1]))
	m.mu.RLock()
	ti, ok := m.tokens[th]
	var rec *record
	if ok {
		if u, exists := m.users[ti.userID]; exists {
			rec = cloneRecord(u)
		}
	}
	m.mu.RUnlock()
	if !ok || rec == nil || time.Now().After(ti.expiresAt) {
		return nil, "", webman.Unauthorized("Token 无效或已过期")
	}
	return rec, th, nil
}

func roleHasPermission(perms []string, perm string) bool {
	for _, p := range perms {
		if p == "*" || p == perm {
			return true
		}
		if strings.HasSuffix(p, ".*") && strings.HasPrefix(perm, strings.TrimSuffix(p, "*")) {
			return true
		}
	}
	return false
}

func (m *Manager) hasPermission(rec *record, perm string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, role := range rec.Roles {
		if roleHasPermission(m.roles[role], perm) {
			return true
		}
	}
	return false
}

// Authenticate 返回校验 Bearer Token 的中间件，成功后将用户快照写入上下文键 "users.user"，
// Token 哈希写入 "users.token_hash"。可用于插件路由或应用自定义路由。
func (m *Manager) Authenticate() webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			rec, th, err := m.authenticate(c)
			if err != nil {
				return err
			}
			c.Set("users.user", rec)
			c.Set("users.token_hash", th)
			return next(c)
		}
	}
}

// RequirePermission 返回校验当前登录用户是否拥有指定权限的中间件（须位于 Authenticate 之后）。
// 权限支持 "*"（全部）与 "articles.*"（前缀通配）。
func (m *Manager) RequirePermission(perm string) webman.Middleware {
	return func(next webman.Handler) webman.Handler {
		return func(c *webman.Context) error {
			rec, ok := c.Get("users.user").(*record)
			if !ok || rec == nil {
				return webman.Unauthorized("未登录")
			}
			if !m.hasPermission(rec, perm) {
				return webman.Forbidden("缺少权限: " + perm)
			}
			return next(c)
		}
	}
}

// ---------- HTTP 处理器 ----------

func (m *Manager) registerHandler(c *webman.Context) error {
	if !m.allowRegister {
		return webman.Forbidden("注册已关闭")
	}
	var req struct {
		Name     string `json:"name" form:"name"`
		Email    string `json:"email" form:"email"`
		Password string `json:"password" form:"password"`
	}
	if err := c.Bind(&req); err != nil {
		return err
	}
	email := normalizeEmail(req.Email)
	if !emailPattern.MatchString(email) || len(email) > 254 {
		return webman.BadRequest("邮箱格式不正确")
	}
	if len(req.Password) < m.minPassword {
		return webman.BadRequest(fmt.Sprintf("密码长度至少 %d 位", m.minPassword))
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = strings.SplitN(email, "@", 2)[0]
	}
	if len([]rune(name)) > 60 {
		return webman.BadRequest("昵称过长")
	}
	m.mu.Lock()
	if _, exists := m.byEmail[email]; exists {
		m.mu.Unlock()
		return webman.Conflict("邮箱已注册")
	}
	rec := m.createUserLocked(name, email, req.Password, []string{m.defaultRole})
	snapshot := cloneRecord(rec)
	m.mu.Unlock()

	token, exp := m.issueToken(snapshot.ID)
	pub := publicUser(snapshot)
	payload := webman.M{"user_id": pub.ID, "email": pub.Email}
	c.App().Hooks().DoAction("user.registered", payload, c)
	c.App().Events().Emit("user.registered", payload)
	return c.JSON(http.StatusCreated, webman.M{
		"code":    0,
		"message": "注册成功",
		"data": webman.M{
			"user":       pub,
			"token":      token,
			"token_type": "Bearer",
			"expires_in": int(time.Until(exp).Seconds()),
		},
	})
}

func (m *Manager) loginHandler(c *webman.Context) error {
	var req struct {
		Email    string `json:"email" form:"email"`
		Password string `json:"password" form:"password"`
		Totp     string `json:"totp" form:"totp"`
	}
	if err := c.Bind(&req); err != nil {
		return err
	}
	email := normalizeEmail(req.Email)
	m.mu.RLock()
	id, ok := m.byEmail[email]
	var rec *record
	if ok {
		rec = cloneRecord(m.users[id])
	}
	m.mu.RUnlock()
	if !ok || rec == nil || !verifyPassword(req.Password, rec.Salt, rec.PasswordHash) {
		return webman.Unauthorized("邮箱或密码错误")
	}
	if rec.TOTPEnabled && !verifyTOTP(rec.TOTPSecret, req.Totp, time.Now()) {
		return webman.Unauthorized("两步验证码缺失或错误")
	}
	token, exp := m.issueToken(rec.ID)
	pub := publicUser(rec)
	payload := webman.M{"user_id": pub.ID, "email": pub.Email}
	c.App().Hooks().DoAction("user.login", payload, c)
	c.App().Events().Emit("user.login", payload)
	return c.JSON(http.StatusOK, webman.M{
		"code":    0,
		"message": "登录成功",
		"data": webman.M{
			"user":       pub,
			"token":      token,
			"token_type": "Bearer",
			"expires_in": int(time.Until(exp).Seconds()),
		},
	})
}

func (m *Manager) logoutHandler(c *webman.Context) error {
	th, _ := c.Get("users.token_hash").(string)
	if th != "" {
		m.mu.Lock()
		delete(m.tokens, th)
		m.mu.Unlock()
	}
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "已退出登录", "data": webman.M{"logged_out": true}})
}

func (m *Manager) meHandler(c *webman.Context) error {
	rec, _ := c.Get("users.user").(*record)
	if rec == nil {
		return webman.Unauthorized("未登录")
	}
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok", "data": webman.M{"user": publicUser(rec)}})
}

func (m *Manager) listHandler(c *webman.Context) error {
	m.mu.RLock()
	ids := make([]int, 0, len(m.users))
	for id := range m.users {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	items := make([]PublicUser, 0, len(ids))
	for _, id := range ids {
		items = append(items, publicUser(m.users[id]))
	}
	m.mu.RUnlock()
	return c.JSON(http.StatusOK, webman.M{
		"code":    0,
		"message": "ok",
		"data":    webman.M{"total": len(items), "items": items},
	})
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func (m *Manager) updateRolesHandler(c *webman.Context) error {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		return webman.BadRequest("用户 ID 必须是数字")
	}
	var req struct {
		Roles []string `json:"roles" form:"roles"`
	}
	if err := c.BindJSON(&req); err != nil {
		return err
	}
	if req.Roles == nil {
		return webman.BadRequest("roles 不能为空")
	}
	roles := dedupeStrings(req.Roles)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, role := range roles {
		if _, ok := m.roles[role]; !ok {
			return webman.BadRequest("未知角色: " + role)
		}
	}
	rec := m.users[id]
	if rec == nil {
		return webman.NotFound("用户不存在")
	}
	rec.Roles = roles
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "角色已更新", "data": webman.M{"user": publicUser(rec)}})
}

func (m *Manager) rbacHandler(c *webman.Context) error {
	m.mu.RLock()
	roles := make(map[string][]string, len(m.roles))
	for role, perms := range m.roles {
		cp := make([]string, len(perms))
		copy(cp, perms)
		roles[role] = cp
	}
	m.mu.RUnlock()
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok", "data": webman.M{"roles": roles}})
}

func (m *Manager) twoFactorSetupHandler(c *webman.Context) error {
	rec, _ := c.Get("users.user").(*record)
	if rec == nil {
		return webman.Unauthorized("未登录")
	}
	secret := generateTOTPSecret()
	m.mu.Lock()
	live := m.users[rec.ID]
	if live == nil {
		m.mu.Unlock()
		return webman.Unauthorized("用户不存在")
	}
	live.PendingTOTP = secret
	email := live.Email
	m.mu.Unlock()
	account := email
	if account == "" {
		account = rec.Name
	}
	return c.JSON(http.StatusOK, webman.M{
		"code":    0,
		"message": "请使用验证器扫码或手动添加密钥，然后调用 2fa/enable 提交验证码",
		"data": webman.M{
			"secret":       secret,
			"otpauth_url":  otpauthURL("webmango", account, secret),
			"digits":       6,
			"period":       30,
			"totp_enabled": rec.TOTPEnabled,
		},
	})
}

func (m *Manager) twoFactorEnableHandler(c *webman.Context) error {
	rec, _ := c.Get("users.user").(*record)
	if rec == nil {
		return webman.Unauthorized("未登录")
	}
	var req struct {
		Totp string `json:"totp" form:"totp"`
	}
	if err := c.Bind(&req); err != nil {
		return err
	}
	m.mu.Lock()
	live := m.users[rec.ID]
	if live == nil {
		m.mu.Unlock()
		return webman.Unauthorized("用户不存在")
	}
	pending := live.PendingTOTP
	m.mu.Unlock()
	if pending == "" {
		return webman.BadRequest("请先调用 /api/users/2fa/setup 获取密钥")
	}
	if !verifyTOTP(pending, req.Totp, time.Now()) {
		return webman.BadRequest("验证码错误或已过期")
	}
	m.mu.Lock()
	live = m.users[rec.ID]
	live.TOTPSecret = pending
	live.TOTPEnabled = true
	live.PendingTOTP = ""
	snap := cloneRecord(live)
	m.mu.Unlock()
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "两步验证已开启", "data": webman.M{"user": publicUser(snap), "totp_enabled": true}})
}

func (m *Manager) twoFactorDisableHandler(c *webman.Context) error {
	rec, _ := c.Get("users.user").(*record)
	if rec == nil {
		return webman.Unauthorized("未登录")
	}
	var req struct {
		Totp string `json:"totp" form:"totp"`
	}
	if err := c.Bind(&req); err != nil {
		return err
	}
	m.mu.RLock()
	live := m.users[rec.ID]
	var enabled bool
	var secret string
	if live != nil {
		enabled = live.TOTPEnabled
		secret = live.TOTPSecret
	}
	m.mu.RUnlock()
	if live == nil {
		return webman.Unauthorized("用户不存在")
	}
	if !enabled {
		return webman.BadRequest("未开启两步验证")
	}
	if !verifyTOTP(secret, req.Totp, time.Now()) {
		return webman.BadRequest("验证码错误或已过期")
	}
	m.mu.Lock()
	live = m.users[rec.ID]
	live.TOTPEnabled = false
	live.TOTPSecret = ""
	live.PendingTOTP = ""
	snap := cloneRecord(live)
	m.mu.Unlock()
	return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "两步验证已关闭", "data": webman.M{"user": publicUser(snap), "totp_enabled": false}})
}

func initPlugin(a *webman.App) error {
	m := newManager(a)
	webman.Set(m)
	a.Container().Instance("plugin."+Name, m)

	auth := m.Authenticate()
	manage := m.RequirePermission("users.manage")

	a.Router().POST("/api/users/register", m.registerHandler).Name("users.register")
	a.Router().POST("/api/users/login", m.loginHandler).Name("users.login")
	a.Router().POST("/api/users/logout", m.logoutHandler, auth).Name("users.logout")
	a.Router().GET("/api/users/me", m.meHandler, auth).Name("users.me")
	a.Router().GET("/api/users", m.listHandler, auth, manage).Name("users.list")
	a.Router().POST("/api/users/{id:\\d+}/roles", m.updateRolesHandler, auth, manage).Name("users.roles")
	a.Router().GET("/api/users/rbac", m.rbacHandler, auth, manage).Name("users.rbac")
	a.Router().POST("/api/users/2fa/setup", m.twoFactorSetupHandler, auth).Name("users.2fa.setup")
	a.Router().POST("/api/users/2fa/enable", m.twoFactorEnableHandler, auth).Name("users.2fa.enable")
	a.Router().POST("/api/users/2fa/disable", m.twoFactorDisableHandler, auth).Name("users.2fa.disable")
	a.Router().GET("/api/users/oauth/{provider}", func(c *webman.Context) error {
		p, ok := m.oauth[c.Param("provider")]
		if !ok {
			return webman.NotFound("不支持的 OAuth 提供方: " + c.Param("provider"))
		}
		return m.oauthAuthorize(c, p)
	}).Name("users.oauth.authorize")
	a.Router().GET("/api/users/oauth/{provider}/callback", func(c *webman.Context) error {
		p, ok := m.oauth[c.Param("provider")]
		if !ok {
			return webman.NotFound("不支持的 OAuth 提供方: " + c.Param("provider"))
		}
		return m.oauthCallback(c, p)
	}).Name("users.oauth.callback")
	return nil
}
