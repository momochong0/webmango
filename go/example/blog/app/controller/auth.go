package controller

import (
	"strings"
	"time"

	"github.com/momochong0/webmango/go/example/blog/app/middleware"
	"github.com/momochong0/webmango/go/webman"
)

// AuthController 演示 Session（文件驱动、HMAC 签名 Cookie）与鉴权中间件。
type AuthController struct{}

func NewAuthController() *AuthController { return &AuthController{} }

type loginReq struct {
	Username string `json:"username" form:"username"`
	Password string `json:"password" form:"password"`
}

// Login POST /api/login  演示账号: admin / 123456
func (a *AuthController) Login(c *webman.Context) error {
	var req loginReq
	if err := c.Bind(&req); err != nil {
		return err
	}
	if req.Username != "admin" || req.Password != "123456" {
		return webman.Unauthorized("用户名或密码错误")
	}
	s := c.Session()
	if s == nil {
		return webman.InternalError("Session 未初始化")
	}
	s.Set("user", req.Username)
	s.Set("login_at", time.Now().Format("2006-01-02 15:04:05"))
	return c.JSON(200, webman.M{"code": 0, "message": "登录成功", "data": webman.M{"session_id": s.ID(), "user": req.Username}})
}

// Me GET /api/me 受 auth 中间件保护（见 route/route.go）
func (a *AuthController) Me(c *webman.Context) error {
	return c.JSON(200, webman.M{
		"code": 0, "message": "ok",
		"data": webman.M{"user": c.Get("auth.user"), "session": c.Session().All(), "bearer_demo": middleware.DemoToken},
	})
}

// Logout POST /api/logout 销毁 Session。
func (a *AuthController) Logout(c *webman.Context) error {
	if s := c.Session(); s != nil {
		s.Destroy()
	}
	return c.JSON(200, webman.M{"code": 0, "message": "已退出登录"})
}

// SessionSet GET /session/set?key=name&value=webmango
func (a *AuthController) SessionSet(c *webman.Context) error {
	s := c.Session()
	if s == nil {
		return webman.InternalError("Session 未初始化")
	}
	key := c.Query("key", "name")
	val := c.Query("value", "webmango")
	s.Set(key, val)
	return c.JSON(200, webman.M{"code": 0, "data": webman.M{"key": key, "value": val, "session_id": s.ID()}})
}

// SessionGet GET /session/get?key=name
func (a *AuthController) SessionGet(c *webman.Context) error {
	s := c.Session()
	if s == nil {
		return webman.InternalError("Session 未初始化")
	}
	key := c.Query("key", "name")
	return c.JSON(200, webman.M{
		"code": 0,
		"data": webman.M{"key": key, "value": s.Get(key), "all": s.All(), "session_id": s.ID()},
	})
}

// Upload POST /api/upload 演示文件上传。
func (a *AuthController) Upload(c *webman.Context) error {
	fh, err := c.UploadFile("file")
	if err != nil {
		return err
	}
	dst := c.App().RuntimeDir() + "/uploads/" + sanitizeFilename(fh.Filename)
	if err := c.SaveUploadedFile(fh, dst); err != nil {
		return webman.InternalError("保存上传文件失败")
	}
	return c.JSON(200, webman.M{"code": 0, "message": "上传成功", "data": webman.M{"filename": fh.Filename, "size": fh.Size}})
}

func sanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" || name == "." || name == ".." {
		return "upload.bin"
	}
	return name
}
