package webman

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// 进程间通信使用的环境变量。
const (
	envBaseDir       = "WEBMANGO_BASE_DIR"
	envRole          = "WEBMANGO_ROLE"
	envWorkerIndex   = "WEBMANGO_WORKER_INDEX"
	envWorkerCount   = "WEBMANGO_WORKER_COUNT"
	envWorkerGen     = "WEBMANGO_WORKER_GEN"
	envMasterControl = "WEBMANGO_MASTER_CONTROL"
	envControlToken  = "WEBMANGO_CONTROL_TOKEN"
	envAcceptLoops   = "WEBMANGO_ACCEPT_LOOPS"
	envDaemon        = "WEBMANGO_DAEMON"
	headerToken      = "X-WEBMANGO-Token"
)

// controlFile 是写入 runtime/webmango.ctl.json 的控制信息，供 CLI 与 master 通信。
type controlFile struct {
	PID       int    `json:"pid"`
	Control   string `json:"control"`
	Token     string `json:"token"`
	StartedAt int64  `json:"started_at"`
	Name      string `json:"name"`
	Version   string `json:"version"`
}

func readControlFile(path string) (*controlFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cf controlFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		return nil, err
	}
	if cf.Control == "" || cf.Token == "" || cf.PID <= 0 {
		return nil, errors.New("控制文件内容无效")
	}
	return &cf, nil
}

func writeControlFile(path string, cf *controlFile) error {
	raw, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readyRequest 是 worker 启动就绪后上报给 master 的信息。
type readyRequest struct {
	Token       string `json:"token"`
	PID         int    `json:"pid"`
	Role        string `json:"role"`
	Index       int    `json:"index"`
	Generation  int    `json:"generation"`
	Control     string `json:"control"` // worker 的控制端口
	AcceptLoops int    `json:"accept_loops"`
}

// workerStatus 是 status 命令展示的 worker 信息。
type workerStatus struct {
	ID          int    `json:"id"`
	Role        string `json:"role"`
	Index       int    `json:"index"`
	PID         int    `json:"pid"`
	State       string `json:"state"`
	Generation  int    `json:"generation"`
	StartedAt   int64  `json:"started_at"`
	AcceptLoops int    `json:"accept_loops"`
}

// statusResponse 是 GET /status 的返回结构。
type statusResponse struct {
	Name      string         `json:"name"`
	Version   string         `json:"version"`
	PID       int            `json:"pid"`
	Listen    string         `json:"listen"`
	Platform  string         `json:"platform"`
	ReusePort bool           `json:"reuse_port"`
	Watch     bool           `json:"watch"`
	StartedAt int64          `json:"started_at"`
	Uptime    float64        `json:"uptime"`
	Reloads   int            `json:"reloads"`
	Restarts  int            `json:"restarts"`
	Workers   []workerStatus `json:"workers"`
}

var controlClient = &http.Client{
	Timeout: 60 * time.Second,
	Transport: &http.Transport{
		DisableKeepAlives:     true,
		MaxIdleConnsPerHost:   2,
		ResponseHeaderTimeout: 55 * time.Second,
	},
}

func postJSON(addr, path, token string, payload any, timeout time.Duration) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set(headerToken, token)
	}
	cl := controlClient
	if timeout > 0 {
		cl = &http.Client{Timeout: timeout, Transport: controlClient.Transport}
	}
	resp, err := cl.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, raw, nil
}

func getWithToken(addr, path, token string, timeout time.Duration) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set(headerToken, token)
	}
	cl := controlClient
	if timeout > 0 {
		cl = &http.Client{Timeout: timeout, Transport: controlClient.Transport}
	}
	resp, err := cl.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, raw, nil
}

// pingMaster 探测 master 是否存活。
func pingMaster(addr, token string) error {
	code, _, err := getWithToken(addr, "/__ping?token="+url.QueryEscape(token), token, 2*time.Second)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("status %d", code)
	}
	return nil
}

// notifyWorkerShutdown 通知 worker 优雅退出。
func notifyWorkerShutdown(addr, token string) error {
	code, _, err := postJSON(addr, "/__shutdown", token, nil, 3*time.Second)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("status %d", code)
	}
	return nil
}

func fetchStatus(addr, token string, timeout time.Duration) (*statusResponse, error) {
	code, raw, err := getWithToken(addr, "/status", token, timeout)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("status 接口返回 %d: %s", code, string(raw))
	}
	var st statusResponse
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}
