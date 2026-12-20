//go:build unix

package webman

import (
	"context"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// listenTCP 在 Unix 系统上启用 SO_REUSEPORT，使多个 worker 进程可同时监听同一端口，
// 由内核在进程间负载均衡，并支持「先起新进程、再停旧进程」的零停机平滑重启。
func listenTCP(addr string) (net.Listener, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var serr error
			if err := c.Control(func(fd uintptr) {
				serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
			}); err != nil {
				return err
			}
			return serr
		},
	}
	return lc.Listen(context.Background(), "tcp", addr)
}

const reusePortSupported = true
