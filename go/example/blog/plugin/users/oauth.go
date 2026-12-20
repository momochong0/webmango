package users

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

// oauthProvider 描述一个通用 OAuth2 提供方（授权码模式 + JSON 用户信息接口）。
type oauthProvider struct {
	Name         string
	AuthorizeURL string
	TokenURL     string
	UserinfoURL  string
	ClientID     string
	ClientSecret string
	RedirectURI  string
	Scopes       []string
	UserIDField  string
	NameField    string
	EmailField   string
}

type oauthState struct {
	provider  string
	expiresAt time.Time
}

func parseOAuthProviders(a *webman.App) map[string]oauthProvider {
	raw, _ := a.PluginSetting(Name, "oauth_providers")
	out := map[string]oauthProvider{}
	for name, v := range webman.MapSetting(raw) {
		cfg := webman.MapSetting(v)
		if cfg == nil {
			continue
		}
		p := oauthProvider{
			Name:         name,
			AuthorizeURL: strings.TrimSpace(confString(cfg, "authorize_url", "")),
			TokenURL:     strings.TrimSpace(confString(cfg, "token_url", "")),
			UserinfoURL:  strings.TrimSpace(confString(cfg, "userinfo_url", "")),
			ClientID:     strings.TrimSpace(confString(cfg, "client_id", "")),
			ClientSecret: strings.TrimSpace(confString(cfg, "client_secret", "")),
			RedirectURI:  strings.TrimSpace(confString(cfg, "redirect_uri", "")),
			UserIDField:  confString(cfg, "user_id_field", "id"),
			NameField:    confString(cfg, "name_field", "name"),
			EmailField:   confString(cfg, "email_field", "email"),
		}
		if scopes, ok := cfg["scopes"]; ok {
			p.Scopes = webman.SliceStrings(scopes)
		}
		if p.AuthorizeURL == "" || p.TokenURL == "" || p.UserinfoURL == "" || p.ClientID == "" || p.RedirectURI == "" {
			continue
		}
		out[name] = p
	}
	return out
}

func (m *Manager) oauthAuthorize(c *webman.Context, p oauthProvider) error {
	u, err := url.Parse(p.AuthorizeURL)
	if err != nil || u.Scheme == "" {
		return webman.InternalError("OAuth authorize_url 配置非法")
	}
	state := randomHex(16)
	now := time.Now()
	m.mu.Lock()
	for k, st := range m.states {
		if now.After(st.expiresAt) {
			delete(m.states, k)
		}
	}
	m.states[state] = oauthState{provider: p.Name, expiresAt: now.Add(10 * time.Minute)}
	m.mu.Unlock()

	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", p.ClientID)
	q.Set("redirect_uri", p.RedirectURI)
	q.Set("state", state)
	if len(p.Scopes) > 0 {
		q.Set("scope", strings.Join(p.Scopes, " "))
	}
	u.RawQuery = q.Encode()
	return c.Redirect(http.StatusFound, u.String())
}

// fieldValue 按点分路径读取 JSON 值（如 "data.id"），支持 json.Number。
func fieldValue(info map[string]any, path string) string {
	if path == "" {
		return ""
	}
	var cur any = info
	for _, seg := range strings.Split(path, ".") {
		mp, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = mp[seg]
		if !ok {
			return ""
		}
	}
	switch t := cur.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case float64:
		return fmt.Sprintf("%v", t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func (m *Manager) oauthCallback(c *webman.Context, p oauthProvider) error {
	if e := strings.TrimSpace(c.Query("error")); e != "" {
		return webman.BadRequest("OAuth 授权被拒绝: " + e)
	}
	state := strings.TrimSpace(c.Query("state"))
	code := strings.TrimSpace(c.Query("code"))
	if state == "" || code == "" {
		return webman.BadRequest("缺少 code 或 state")
	}
	m.mu.Lock()
	st, ok := m.states[state]
	if ok {
		delete(m.states, state)
	}
	m.mu.Unlock()
	if !ok || st.provider != p.Name || time.Now().After(st.expiresAt) {
		return webman.BadRequest("OAuth state 无效或已过期")
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	// 1. 授权码换 token
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", p.RedirectURI)
	form.Set("client_id", p.ClientID)
	if p.ClientSecret != "" {
		form.Set("client_secret", p.ClientSecret)
	}
	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return webman.NewError(http.StatusBadGateway, "构造 OAuth token 请求失败")
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")
	tokenResp, err := http.DefaultClient.Do(tokenReq)
	if err != nil {
		c.Log().Errorf("oauth token 请求失败 provider=%s err=%v", p.Name, err)
		return webman.NewError(http.StatusBadGateway, "OAuth token 请求失败")
	}
	tokenBody, _ := io.ReadAll(io.LimitReader(tokenResp.Body, 1<<20))
	_ = tokenResp.Body.Close()
	if tokenResp.StatusCode < 200 || tokenResp.StatusCode >= 300 {
		c.Log().Errorf("oauth token 上游错误 provider=%s status=%d body=%s", p.Name, tokenResp.StatusCode, truncate(string(tokenBody), 200))
		return webman.NewError(http.StatusBadGateway, "OAuth token 交换失败", webman.M{"upstream_status": tokenResp.StatusCode})
	}
	var tokenPayload struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := json.Unmarshal(tokenBody, &tokenPayload); err != nil || tokenPayload.AccessToken == "" {
		return webman.NewError(http.StatusBadGateway, "OAuth token 响应缺少 access_token")
	}

	// 2. 拉取用户信息
	uiReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.UserinfoURL, nil)
	if err != nil {
		return webman.NewError(http.StatusBadGateway, "构造 OAuth 用户信息请求失败")
	}
	uiReq.Header.Set("Authorization", "Bearer "+tokenPayload.AccessToken)
	uiReq.Header.Set("Accept", "application/json")
	uiResp, err := http.DefaultClient.Do(uiReq)
	if err != nil {
		c.Log().Errorf("oauth userinfo 请求失败 provider=%s err=%v", p.Name, err)
		return webman.NewError(http.StatusBadGateway, "OAuth 用户信息请求失败")
	}
	uiBody, _ := io.ReadAll(io.LimitReader(uiResp.Body, 1<<20))
	_ = uiResp.Body.Close()
	if uiResp.StatusCode < 200 || uiResp.StatusCode >= 300 {
		c.Log().Errorf("oauth userinfo 上游错误 provider=%s status=%d", p.Name, uiResp.StatusCode)
		return webman.NewError(http.StatusBadGateway, "OAuth 用户信息获取失败", webman.M{"upstream_status": uiResp.StatusCode})
	}
	info := map[string]any{}
	dec := json.NewDecoder(bytes.NewReader(uiBody))
	dec.UseNumber()
	if err := dec.Decode(&info); err != nil {
		return webman.NewError(http.StatusBadGateway, "OAuth 用户信息不是合法 JSON")
	}
	uid := fieldValue(info, p.UserIDField)
	if uid == "" {
		return webman.NewError(http.StatusBadGateway, "OAuth 用户信息缺少用户 ID 字段: "+p.UserIDField)
	}
	email := strings.ToLower(fieldValue(info, p.EmailField))
	name := fieldValue(info, p.NameField)
	if name == "" {
		name = p.Name + " 用户"
	}
	if len(email) > 254 {
		email = ""
	}

	// 3. 按 provider+uid 查找，其次按邮箱关联，否则创建新用户
	m.mu.Lock()
	var rec *record
	for _, u := range m.users {
		if u.Providers != nil && u.Providers[p.Name] == uid {
			rec = u
			break
		}
	}
	if rec == nil && email != "" {
		if id, ok := m.byEmail[email]; ok && m.users[id] != nil {
			rec = m.users[id]
			if rec.Providers == nil {
				rec.Providers = map[string]string{}
			}
			rec.Providers[p.Name] = uid
		}
	}
	if rec == nil {
		m.nextID++
		rec = &record{
			ID:        m.nextID,
			Name:      name,
			Email:     email,
			Salt:      newSalt(),
			Roles:     []string{m.defaultRole},
			Providers: map[string]string{p.Name: uid},
			CreatedAt: time.Now(),
		}
		m.users[rec.ID] = rec
		if email != "" {
			m.byEmail[email] = rec.ID
		}
	}
	snapshot := cloneRecord(rec)
	m.mu.Unlock()

	token, expires := m.issueToken(snapshot.ID)
	pub := publicUser(snapshot)
	payload := webman.M{"user_id": pub.ID, "email": pub.Email, "provider": p.Name, "via": "oauth"}
	c.App().Hooks().DoAction("user.oauth", payload, c)
	c.App().Events().Emit("user.oauth", payload)
	return c.JSON(http.StatusOK, webman.M{
		"code":    0,
		"message": "ok",
		"data": webman.M{
			"provider":   p.Name,
			"user":       pub,
			"token":      token,
			"token_type": "Bearer",
			"expires_in": int(time.Until(expires).Seconds()),
		},
	})
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
