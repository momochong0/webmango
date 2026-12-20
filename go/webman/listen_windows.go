//go:build windows

package webman

import "net"

// listenTCP 在 Windows 上不支持 SO_REUSEPORT（多个进程绑定同一端口会被系统串行化到单个套接字），
// 因此使用普通监听；多 worker 由主进程在单个 worker 内以多个 Accept 循环实现。
func listenTCP(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

const reusePortSupported = false
