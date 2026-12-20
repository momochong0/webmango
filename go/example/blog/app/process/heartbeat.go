// Package process 包含示例自定义进程（对应 webman 的 app/process 目录）。
// 进程处理器在包 init() 中注册到全局注册表，主进程据此按 config/process.yaml 拉起子进程。
package process

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/momochong0/webmango/go/webman"
)

func init() {
	// 心跳/定时任务进程
	webman.RegisterProcess("heartbeat", func() webman.Process { return &Heartbeat{} })
	// 独立 TCP 回显服务进程
	webman.RegisterProcess("echo", func() webman.Process { return &EchoServer{} })
}

// Heartbeat 是一个常驻定时任务进程：按配置间隔写 runtime/heartbeat.txt 并输出日志。
type Heartbeat struct{}

// Start 阻塞运行直到 ctx 被取消（reload / stop / master 失联）。
func (h *Heartbeat) Start(ctx context.Context, w *webman.WorkerHandle) error {
	intervalSec := w.Config.Int("process.heartbeat.interval", 5)
	if intervalSec <= 0 {
		intervalSec = 5
	}
	interval := time.Duration(intervalSec) * time.Second
	beatFile := filepath.Join(w.Config.String("app.runtime_path", "runtime"), "heartbeat.txt")
	if err := os.MkdirAll(filepath.Dir(beatFile), 0o755); err != nil {
		return err
	}
	beat := func(n int64) {
		line := fmt.Sprintf("pid=%d index=%d count=%d beat=%d time=%s\n",
			os.Getpid(), w.Index, w.Count, n, time.Now().Format(time.RFC3339))
		_ = os.WriteFile(beatFile, []byte(line), 0o644)
		w.Logger.Infof("心跳 #%d 已写入 %s", n, beatFile)
	}
	beat(0)
	tk := time.NewTicker(interval)
	defer tk.Stop()
	for n := int64(1); ; n++ {
		select {
		case <-ctx.Done():
			w.Logger.Infof("心跳进程收到退出信号，已停止（共 %d 次）", n-1)
			return nil
		case <-tk.C:
			beat(n)
		}
	}
}

// EchoServer 是一个独立 TCP 服务进程：收到一行文本后回显并关闭连接。
type EchoServer struct{}

// Start 使用 WorkerHandle.ServeTCP 在 listen 地址上提供服务，ctx 取消时优雅关闭。
func (e *EchoServer) Start(ctx context.Context, w *webman.WorkerHandle) error {
	w.Logger.Infof("TCP 回显服务启动，监听 %s", w.Addr())
	return w.ServeTCP(ctx, func(conn net.Conn) {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 1024)
		n, err := conn.Read(buf)
		if err != nil && n == 0 {
			return
		}
		msg := strings.TrimSpace(string(buf[:n]))
		if msg == "ping" {
			_, _ = conn.Write([]byte("pong\n"))
			return
		}
		_, _ = conn.Write([]byte("echo:" + msg + "\n"))
	})
}
