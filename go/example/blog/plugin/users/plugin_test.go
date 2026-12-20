package users

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

const usersYAML = `
users:
  allow_register: true
  min_password_length: 6
  token_ttl_hours: 24
  seed_users:
    - name: Admin
      email: admin@example.com
      password: admin-secret
      roles: [admin]
  roles:
    admin: ["*"]
    editor: [articles.read, articles.write, users.view]
    user: []
`

type apiResp struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data"`
}

func decodeAPI(t *testing.T, rec *httptest.ResponseRecorder) apiResp {
	t.Helper()
	var out apiResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应非 JSON: %v (%s)", err, rec.Body.String())
	}
	return out
}

func postJSON(t *testing.T, app *webman.App, target, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{"Content-Type": "application/json"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return plugintest.Do(app, http.MethodPost, target, strings.NewReader(body), headers)
}

func getWithToken(app *webman.App, target, token string) *httptest.ResponseRecorder {
	var headers map[string]string
	if token != "" {
		headers = map[string]string{"Authorization": "Bearer " + token}
	}
	return plugintest.Do(app, http.MethodGet, target, nil, headers)
}

func login(t *testing.T, app *webman.App, email, password, totp string) (int, string, apiResp) {
	t.Helper()
	body := fmt.Sprintf(`{"email":%q,"password":%q,"totp":%q}`, email, password, totp)
	rec := postJSON(t, app, "/api/users/login", "", body)
	resp := decodeAPI(t, rec)
	token, _ := resp.Data["token"].(string)
	return rec.Code, token, resp
}

func TestUsersRegisterLoginRBACAndLogout(t *testing.T) {
	app := plugintest.Build(t, usersYAML, plugintest.Option{
		Routes: func(r *webman.Router) {
			mgr, err := webman.Resolve[*Manager]()
			if err != nil {
				t.Fatalf("Resolve[*Manager]: %v", err)
			}
			r.GET("/api/editor-only", func(c *webman.Context) error {
				return c.String(http.StatusOK, "editor-ok")
			}, mgr.Authenticate(), mgr.RequirePermission("articles.write"))
		},
	})

	// 1. 预置管理员登录
	code, adminToken, resp := login(t, app, "admin@example.com", "admin-secret", "")
	if code != http.StatusOK || adminToken == "" {
		t.Fatalf("管理员登录失败: %d %s", code, resp.Message)
	}
	adminUser := resp.Data["user"].(map[string]any)
	if adminUser["id"].(float64) != 1 || adminUser["email"] != "admin@example.com" {
		t.Fatalf("管理员信息异常: %v", adminUser)
	}
	if resp.Data["token_type"] != "Bearer" || resp.Data["expires_in"].(float64) <= 0 {
		t.Fatalf("登录响应字段异常: %v", resp.Data)
	}

	// 2. 注册 + 校验
	rec := postJSON(t, app, "/api/users/register", "", `{"name":"Alice","email":"Alice@Example.com","password":"alice-pass"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("注册失败: %d %s", rec.Code, rec.Body.String())
	}
	reg := decodeAPI(t, rec)
	aliceToken := reg.Data["token"].(string)
	aliceUser := reg.Data["user"].(map[string]any)
	if aliceUser["id"].(float64) != 2 || aliceUser["email"] != "alice@example.com" || aliceUser["name"] != "Alice" {
		t.Fatalf("注册用户信息异常: %v", aliceUser)
	}
	if roles := aliceUser["roles"].([]any); len(roles) != 1 || roles[0] != "user" {
		t.Fatalf("默认角色错误: %v", aliceUser["roles"])
	}
	for _, tc := range []struct {
		name, body string
		want       int
		msg        string
	}{
		{"duplicate", `{"name":"A","email":"alice@example.com","password":"alice-pass"}`, http.StatusConflict, "已注册"},
		{"bad email", `{"name":"B","email":"not-email","password":"alice-pass"}`, http.StatusBadRequest, "邮箱"},
		{"short password", `{"name":"C","email":"c@example.com","password":"12345"}`, http.StatusBadRequest, "密码长度"},
	} {
		rec = postJSON(t, app, "/api/users/register", "", tc.body)
		if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.msg) {
			t.Fatalf("%s: 期望 %d 包含 %q，实际 %d %s", tc.name, tc.want, tc.msg, rec.Code, rec.Body.String())
		}
	}

	// 3. 登录错误与正确
	if code, _, _ := login(t, app, "alice@example.com", "wrong-pass", ""); code != http.StatusUnauthorized {
		t.Fatalf("错误密码应 401: %d", code)
	}
	if code, _, _ := login(t, app, "ghost@example.com", "whatever", ""); code != http.StatusUnauthorized {
		t.Fatalf("不存在用户应 401: %d", code)
	}
	code, aliceToken2, _ := login(t, app, "alice@example.com", "alice-pass", "")
	if code != http.StatusOK || aliceToken2 == "" {
		t.Fatalf("alice 登录失败: %d", code)
	}

	// 4. me 鉴权
	if rec := getWithToken(app, "/api/users/me", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("无 token 应 401: %d", rec.Code)
	}
	if rec := getWithToken(app, "/api/users/me", "garbage-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("非法 token 应 401: %d", rec.Code)
	}
	rec = getWithToken(app, "/api/users/me", aliceToken)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"email":"alice@example.com"`) || strings.Contains(rec.Body.String(), "alice-pass") {
		t.Fatalf("me 响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 5. RBAC：普通用户被拒，管理员通过（wildcard "*"）
	if rec := getWithToken(app, "/api/users", aliceToken); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "users.manage") {
		t.Fatalf("普通用户查用户列表应 403: %d %s", rec.Code, rec.Body.String())
	}
	if rec := getWithToken(app, "/api/editor-only", aliceToken); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "articles.write") {
		t.Fatalf("普通用户访问编辑接口应 403: %d %s", rec.Code, rec.Body.String())
	}
	if rec := getWithToken(app, "/api/editor-only", adminToken); rec.Code != http.StatusOK || rec.Body.String() != "editor-ok" {
		t.Fatalf("管理员应通过编辑接口: %d %s", rec.Code, rec.Body.String())
	}
	rec = getWithToken(app, "/api/users", adminToken)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":2`) {
		t.Fatalf("管理员查用户列表异常: %d %s", rec.Code, rec.Body.String())
	}
	rec = getWithToken(app, "/api/users/rbac", adminToken)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"editor":["articles.read","articles.write","users.view"]`) {
		t.Fatalf("rbac 响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 6. 角色分配：校验、动态生效
	if rec := postJSON(t, app, "/api/users/2/roles", adminToken, `{"roles":["editor"]}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"roles":["editor"]`) {
		t.Fatalf("分配角色失败: %d %s", rec.Code, rec.Body.String())
	}
	if rec := postJSON(t, app, "/api/users/2/roles", adminToken, `{"roles":["ghost"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("未知角色应 400: %d", rec.Code)
	}
	if rec := postJSON(t, app, "/api/users/99/roles", adminToken, `{"roles":["editor"]}`); rec.Code != http.StatusNotFound {
		t.Fatalf("未知用户应 404: %d", rec.Code)
	}
	if rec := postJSON(t, app, "/api/users/2/roles", adminToken, `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("缺少 roles 应 400: %d", rec.Code)
	}
	if rec := postJSON(t, app, "/api/users/2/roles", aliceToken, `{"roles":["admin"]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("无权分配角色应 403: %d", rec.Code)
	}
	// 角色更新后旧 token 立即获得 editor 权限
	if rec := getWithToken(app, "/api/editor-only", aliceToken); rec.Code != http.StatusOK {
		t.Fatalf("editor 角色未生效: %d %s", rec.Code, rec.Body.String())
	}
	if rec := getWithToken(app, "/api/users", aliceToken); rec.Code != http.StatusForbidden {
		t.Fatalf("editor 仍不应有 users.manage: %d", rec.Code)
	}
	// 赋予 admin（通配 *）后可管理用户
	if rec := postJSON(t, app, "/api/users/2/roles", adminToken, `{"roles":["admin"]}`); rec.Code != http.StatusOK {
		t.Fatalf("分配 admin 失败: %d", rec.Code)
	}
	if rec := getWithToken(app, "/api/users", aliceToken); rec.Code != http.StatusOK {
		t.Fatalf("admin 通配权限未生效: %d %s", rec.Code, rec.Body.String())
	}

	// 7. 退出登录后 token 失效
	if rec := postJSON(t, app, "/api/users/logout", aliceToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("logout 失败: %d %s", rec.Code, rec.Body.String())
	}
	if rec := getWithToken(app, "/api/users/me", aliceToken); rec.Code != http.StatusUnauthorized {
		t.Fatalf("logout 后 token 应失效: %d", rec.Code)
	}
	// 另一个 token 不受影响
	if rec := getWithToken(app, "/api/users/me", aliceToken2); rec.Code != http.StatusOK {
		t.Fatalf("其它 token 不应失效: %d", rec.Code)
	}
}

func TestUsersRegisterDisabled(t *testing.T) {
	app := plugintest.Build(t, `
users:
  allow_register: false
  min_password_length: 6
  seed_users:
    - name: Root
      email: root@example.com
      password: root-secret
      roles: [admin]
  roles:
    admin: ["*"]
    user: []
`)
	if rec := postJSON(t, app, "/api/users/register", "", `{"name":"X","email":"x@example.com","password":"xxxxxx"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "注册已关闭") {
		t.Fatalf("关闭注册应 403: %d %s", rec.Code, rec.Body.String())
	}
	if code, token, _ := login(t, app, "root@example.com", "root-secret", ""); code != http.StatusOK || token == "" {
		t.Fatalf("预置用户仍应可登录: %d", code)
	}
}

func TestTOTPCodeRFC6238Vector(t *testing.T) {
	// RFC 6238 附录 B 的 SHA1 测试密钥 "12345678901234567890" 的 base32 编码
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	code, err := totpCode(secret, time.Unix(59, 0).UTC())
	if err != nil || code != "287082" {
		t.Fatalf("TOTP 向量错误: code=%q err=%v", code, err)
	}
	if !verifyTOTP(secret, code, time.Unix(59+30, 0)) {
		t.Fatalf("应允许 +1 步长窗口")
	}
	if verifyTOTP(secret, code, time.Unix(59+120, 0)) {
		t.Fatalf("超出窗口应失败")
	}
	if verifyTOTP(secret, "abcdef", time.Unix(59, 0)) || verifyTOTP(secret, "000000", time.Unix(59, 0)) {
		t.Fatalf("非法验证码应失败")
	}
}

func TestUsersTwoFactorFlow(t *testing.T) {
	app := plugintest.Build(t, usersYAML)
	code, token, _ := login(t, app, "admin@example.com", "admin-secret", "")
	if code != http.StatusOK {
		t.Fatalf("登录失败: %d", code)
	}
	// 未 setup 直接 enable
	if rec := postJSON(t, app, "/api/users/2fa/enable", token, `{"totp":"123456"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "2fa/setup") {
		t.Fatalf("未 setup 应 400: %d %s", rec.Code, rec.Body.String())
	}
	// setup
	rec := postJSON(t, app, "/api/users/2fa/setup", token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("2fa setup 失败: %d %s", rec.Code, rec.Body.String())
	}
	data := decodeAPI(t, rec).Data
	secret, _ := data["secret"].(string)
	otpauth, _ := data["otpauth_url"].(string)
	if len(secret) != 32 || !strings.HasPrefix(otpauth, "otpauth://totp/webmango:") || !strings.Contains(otpauth, "secret="+secret) || !strings.Contains(otpauth, "issuer=webmango") {
		t.Fatalf("setup 响应异常: secret=%q otpauth=%q", secret, otpauth)
	}
	// 错误验证码
	if rec := postJSON(t, app, "/api/users/2fa/enable", token, `{"totp":"000000"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("错误 TOTP 应 400: %d %s", rec.Code, rec.Body.String())
	}
	// 正确验证码开启
	validCode, _ := totpCode(secret, time.Now())
	rec = postJSON(t, app, "/api/users/2fa/enable", token, fmt.Sprintf(`{"totp":%q}`, validCode))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"totp_enabled":true`) {
		t.Fatalf("开启 2FA 失败: %d %s", rec.Code, rec.Body.String())
	}
	// 登录必须带正确 TOTP
	if code, _, resp := login(t, app, "admin@example.com", "admin-secret", ""); code != http.StatusUnauthorized || !strings.Contains(resp.Message, "两步验证") {
		t.Fatalf("缺少 TOTP 应 401: %d %s", code, resp.Message)
	}
	if code, _, _ := login(t, app, "admin@example.com", "admin-secret", "000000"); code != http.StatusUnauthorized {
		t.Fatalf("错误 TOTP 登录应 401: %d", code)
	}
	code, token2, resp := login(t, app, "admin@example.com", "admin-secret", validCode)
	if code != http.StatusOK || token2 == "" || resp.Data["user"].(map[string]any)["totp_enabled"] != true {
		t.Fatalf("带 TOTP 登录失败: %d %s", code, resp.Message)
	}
	// 关闭 2FA
	if rec := postJSON(t, app, "/api/users/2fa/disable", token2, `{"totp":"000000"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("错误 TOTP 关闭应 400: %d", rec.Code)
	}
	validCode2, _ := totpCode(secret, time.Now())
	rec = postJSON(t, app, "/api/users/2fa/disable", token2, fmt.Sprintf(`{"totp":%q}`, validCode2))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"totp_enabled":false`) {
		t.Fatalf("关闭 2FA 失败: %d %s", rec.Code, rec.Body.String())
	}
	if code, _, _ := login(t, app, "admin@example.com", "admin-secret", ""); code != http.StatusOK {
		t.Fatalf("关闭 2FA 后应可无 TOTP 登录: %d", code)
	}
	// 再次关闭 → 400
	if rec := postJSON(t, app, "/api/users/2fa/disable", token2, fmt.Sprintf(`{"totp":%q}`, validCode2)); rec.Code != http.StatusBadRequest {
		t.Fatalf("未开启时关闭应 400: %d", rec.Code)
	}
}

func TestUsersOAuthGenericProvider(t *testing.T) {
	var mu sync.Mutex
	var tokenForm url.Values
	var userinfoAuth string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = r.ParseForm()
			mu.Lock()
			tokenForm = r.PostForm
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"at-123","token_type":"bearer"}`))
		case "/userinfo":
			mu.Lock()
			userinfoAuth = r.Header.Get("Authorization")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":777,"login":"octo","email":"octo@example.com"}`))
		case "/token-fail":
			http.Error(w, `{"error":"bad_client"}`, http.StatusUnauthorized)
		case "/userinfo-fail":
			http.Error(w, "boom", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()

	yaml := fmt.Sprintf(`
users:
  min_password_length: 6
  seed_users:
    - name: Admin
      email: admin@example.com
      password: admin-secret
      roles: [admin]
  roles:
    admin: ["*"]
    user: []
  oauth_providers:
    fake:
      authorize_url: %[1]s/authorize
      token_url: %[1]s/token
      userinfo_url: %[1]s/userinfo
      client_id: demo-client
      client_secret: demo-secret
      redirect_uri: http://127.0.0.1:8787/api/users/oauth/fake/callback
      scopes: [read:user, email]
      user_id_field: id
      name_field: login
      email_field: email
    badtoken:
      authorize_url: %[1]s/authorize
      token_url: %[1]s/token-fail
      userinfo_url: %[1]s/userinfo
      client_id: demo-client
      client_secret: demo-secret
      redirect_uri: http://127.0.0.1:8787/api/users/oauth/badtoken/callback
    badinfo:
      authorize_url: %[1]s/authorize
      token_url: %[1]s/token
      userinfo_url: %[1]s/userinfo-fail
      client_id: demo-client
      client_secret: demo-secret
      redirect_uri: http://127.0.0.1:8787/api/users/oauth/badinfo/callback
`, idp.URL)
	app := plugintest.Build(t, yaml)

	startFlow := func(provider string) string {
		rec := plugintest.Do(app, http.MethodGet, "/api/users/oauth/"+provider, nil, nil)
		if rec.Code != http.StatusFound {
			t.Fatalf("authorize 应 302: %d %s", rec.Code, rec.Body.String())
		}
		loc, err := url.Parse(rec.Header().Get("Location"))
		if err != nil || !strings.HasPrefix(loc.String(), idp.URL+"/authorize") {
			t.Fatalf("Location 异常: %q", rec.Header().Get("Location"))
		}
		q := loc.Query()
		if q.Get("response_type") != "code" || q.Get("client_id") != "demo-client" || !strings.HasSuffix(q.Get("redirect_uri"), "/api/users/oauth/"+provider+"/callback") {
			t.Fatalf("authorize 参数异常: %v", q)
		}
		if provider == "fake" && q.Get("scope") != "read:user email" {
			t.Fatalf("scope 参数异常: %v", q)
		}
		state := q.Get("state")
		if len(state) != 32 {
			t.Fatalf("state 异常: %q", state)
		}
		return state
	}

	// 1. 完整授权流程
	state := startFlow("fake")
	callbackURL := "/api/users/oauth/fake/callback?code=auth-code&state=" + state
	rec := plugintest.Do(app, http.MethodGet, callbackURL, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("callback 失败: %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeAPI(t, rec)
	token, _ := resp.Data["token"].(string)
	user := resp.Data["user"].(map[string]any)
	if token == "" || user["email"] != "octo@example.com" || user["name"] != "octo" || resp.Data["provider"] != "fake" {
		t.Fatalf("callback 响应异常: %+v", resp.Data)
	}
	providers := user["providers"].([]any)
	if len(providers) != 1 || providers[0] != "fake" {
		t.Fatalf("providers 异常: %v", providers)
	}
	mu.Lock()
	if tokenForm.Get("grant_type") != "authorization_code" || tokenForm.Get("code") != "auth-code" || tokenForm.Get("client_id") != "demo-client" || tokenForm.Get("client_secret") != "demo-secret" || tokenForm.Get("redirect_uri") == "" {
		t.Fatalf("token 表单异常: %v", tokenForm)
	}
	if userinfoAuth != "Bearer at-123" {
		t.Fatalf("userinfo Authorization 异常: %q", userinfoAuth)
	}
	mu.Unlock()

	// OAuth 用户的 token 可正常访问 me
	rec = getWithToken(app, "/api/users/me", token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"email":"octo@example.com"`) {
		t.Fatalf("OAuth 用户 token 不可用: %d %s", rec.Code, rec.Body.String())
	}

	// 2. state 一次性：重放失败；伪造 state 失败
	if rec := plugintest.Do(app, http.MethodGet, callbackURL, nil, nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "state") {
		t.Fatalf("重放 state 应 400: %d %s", rec.Code, rec.Body.String())
	}
	state = startFlow("fake")
	if rec := plugintest.Do(app, http.MethodGet, "/api/users/oauth/fake/callback?code=c&state=forged", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("伪造 state 应 400: %d", rec.Code)
	}
	if rec := plugintest.Do(app, http.MethodGet, "/api/users/oauth/fake/callback?state="+state, nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("缺少 code 应 400: %d", rec.Code)
	}

	// 3. 再次授权同一用户：按 provider+uid 关联，不重复创建
	state = startFlow("fake")
	rec = plugintest.Do(app, http.MethodGet, "/api/users/oauth/fake/callback?code=auth-code-2&state="+state, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("第二次 callback 失败: %d %s", rec.Code, rec.Body.String())
	}
	user2 := decodeAPI(t, rec).Data["user"].(map[string]any)
	if user2["id"].(float64) != user["id"].(float64) {
		t.Fatalf("同一 OAuth 用户应复用账号: %v vs %v", user2["id"], user["id"])
	}
	_, adminToken, _ := login(t, app, "admin@example.com", "admin-secret", "")
	rec = getWithToken(app, "/api/users", adminToken)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":2`) {
		t.Fatalf("OAuth 用户不应重复创建: %s", rec.Body.String())
	}

	// 4. 未知 provider / 上游错误
	if rec := plugintest.Do(app, http.MethodGet, "/api/users/oauth/github", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("未知 provider 应 404: %d", rec.Code)
	}
	if rec := plugintest.Do(app, http.MethodGet, "/api/users/oauth/github/callback?code=x&state=y", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("未知 provider callback 应 404: %d", rec.Code)
	}
	state = startFlow("badtoken")
	if rec := plugintest.Do(app, http.MethodGet, "/api/users/oauth/badtoken/callback?code=c&state="+state, nil, nil); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "upstream_status") {
		t.Fatalf("token 上游失败应 502: %d %s", rec.Code, rec.Body.String())
	}
	state = startFlow("badinfo")
	if rec := plugintest.Do(app, http.MethodGet, "/api/users/oauth/badinfo/callback?code=c&state="+state, nil, nil); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"upstream_status":500`) {
		t.Fatalf("userinfo 上游失败应 502: %d %s", rec.Code, rec.Body.String())
	}
}
