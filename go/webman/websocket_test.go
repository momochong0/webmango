package webman

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// buildClientFrame 构造一个带掩码的客户端 WebSocket 帧（RFC 6455 要求客户端帧必须掩码）。
func buildClientFrame(fin bool, op int, payload []byte, mask [4]byte) []byte {
	var b []byte
	first := byte(op)
	if fin {
		first |= 0x80
	}
	b = append(b, first)
	n := len(payload)
	switch {
	case n < 126:
		b = append(b, byte(0x80|n))
	case n <= 0xffff:
		b = append(b, 0x80|126, byte(n>>8), byte(n))
	default:
		b = append(b, 0x80|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		b = append(b, ext[:]...)
	}
	b = append(b, mask[:]...)
	for i, c := range payload {
		b = append(b, c^mask[i%4])
	}
	return b
}

// readServerFrame 读取服务端发送的帧（服务端帧不掩码）。
func readServerFrame(t *testing.T, br *bufio.Reader) (bool, int, []byte) {
	t.Helper()
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(br, hdr); err != nil {
		t.Fatalf("读取服务端帧头失败: %v", err)
	}
	fin := hdr[0]&0x80 != 0
	op := int(hdr[0] & 0x0f)
	if hdr[1]&0x80 != 0 {
		t.Fatal("服务端帧不应带掩码")
	}
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		ext := make([]byte, 2)
		if _, err := io.ReadFull(br, ext); err != nil {
			t.Fatalf("读取扩展长度失败: %v", err)
		}
		length = uint64(binary.BigEndian.Uint16(ext))
	case 127:
		ext := make([]byte, 8)
		if _, err := io.ReadFull(br, ext); err != nil {
			t.Fatalf("读取扩展长度失败: %v", err)
		}
		length = binary.BigEndian.Uint64(ext)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(br, payload); err != nil {
		t.Fatalf("读取帧负载失败: %v", err)
	}
	return fin, op, payload
}

// wsHandshake 完成客户端握手，返回已升级的原始连接与缓冲读取器。
func wsHandshake(t *testing.T, addr, path string) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("连接 %s 失败: %v", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: keep-alive, Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatalf("发送握手请求失败: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("读取握手响应失败: %v", err)
	}
	return conn, br, resp
}

func TestWebSocketEchoThroughHijack(t *testing.T) {
	var wg sync.WaitGroup
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/ws", func(c *Context) error {
			conn, err := c.Hijack()
			if err != nil {
				return BadRequest(err.Error())
			}
			wg.Add(1)
			defer wg.Done()
			defer conn.Close()
			_ = conn.WriteJSON(M{"type": "welcome"})
			for {
				op, msg, err := conn.ReadMessage()
				if err != nil {
					return nil
				}
				if op == WSText && string(msg) == "close-me" {
					_ = conn.WriteText("bye")
					_ = conn.WriteClose(1000, "bye")
					return nil
				}
				if err := conn.WriteMessage(op, msg); err != nil {
					return nil
				}
			}
		})
	}, nil)

	srv := httptest.NewServer(app)
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	conn, br, resp := wsHandshake(t, addr, "/ws")
	defer conn.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("握手状态码=%d，期望 101", resp.StatusCode)
	}
	// RFC 6455 示例：Sec-WebSocket-Key dGhlIHNhbXBsZSBub25jZQ== 对应的 Accept
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("Sec-WebSocket-Accept=%q", got)
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		t.Fatalf("Upgrade 响应头=%q", resp.Header.Get("Upgrade"))
	}

	// 1. 服务端欢迎消息
	fin, op, payload := readServerFrame(t, br)
	if !fin || op != WSText {
		t.Fatalf("欢迎帧异常: fin=%v op=%d", fin, op)
	}
	var welcome map[string]any
	if err := json.Unmarshal(payload, &welcome); err != nil || welcome["type"] != "welcome" {
		t.Fatalf("欢迎消息异常: %s (%v)", payload, err)
	}

	mask := [4]byte{0x12, 0x34, 0x56, 0x78}

	// 2. 文本回显（短帧）
	if _, err := conn.Write(buildClientFrame(true, WSText, []byte("你好 websocket"), mask)); err != nil {
		t.Fatal(err)
	}
	if fin, op, payload = readServerFrame(t, br); !fin || op != WSText || string(payload) != "你好 websocket" {
		t.Fatalf("文本回显异常: fin=%v op=%d payload=%q", fin, op, payload)
	}

	// 3. 二进制回显
	bin := []byte{0, 1, 2, 3, 254, 255}
	if _, err := conn.Write(buildClientFrame(true, WSBinary, bin, mask)); err != nil {
		t.Fatal(err)
	}
	if fin, op, payload = readServerFrame(t, br); !fin || op != WSBinary || !bytes.Equal(payload, bin) {
		t.Fatalf("二进制回显异常: fin=%v op=%d payload=%v", fin, op, payload)
	}

	// 4. 分片消息：ReadMessage 自动重组续帧
	if _, err := conn.Write(buildClientFrame(false, WSText, []byte("frag"), mask)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(buildClientFrame(true, 0, []byte("mented-消息"), mask)); err != nil {
		t.Fatal(err)
	}
	if fin, op, payload = readServerFrame(t, br); !fin || op != WSText || string(payload) != "fragmented-消息" {
		t.Fatalf("分片重组异常: fin=%v op=%d payload=%q", fin, op, payload)
	}

	// 5. Ping → 自动回复 Pong（负载回显），且不干扰后续数据帧
	if _, err := conn.Write(buildClientFrame(true, WSPing, []byte("ping-payload"), mask)); err != nil {
		t.Fatal(err)
	}
	if fin, op, payload = readServerFrame(t, br); !fin || op != WSPong || string(payload) != "ping-payload" {
		t.Fatalf("Pong 响应异常: fin=%v op=%d payload=%q", fin, op, payload)
	}

	// 6. 126 扩展长度（200 字节）与 127 扩展长度（70000 字节）
	medium := bytes.Repeat([]byte("m"), 200)
	if _, err := conn.Write(buildClientFrame(true, WSText, medium, mask)); err != nil {
		t.Fatal(err)
	}
	if fin, op, payload = readServerFrame(t, br); !fin || op != WSText || !bytes.Equal(payload, medium) {
		t.Fatalf("126 长度帧回显异常: len=%d", len(payload))
	}
	large := bytes.Repeat([]byte("L"), 70000)
	if _, err := conn.Write(buildClientFrame(true, WSBinary, large, mask)); err != nil {
		t.Fatal(err)
	}
	if fin, op, payload = readServerFrame(t, br); !fin || op != WSBinary || !bytes.Equal(payload, large) {
		t.Fatalf("127 长度帧回显异常: len=%d", len(payload))
	}

	// 7. 主动关闭：服务端先回一条文本，再发送 Close 帧（状态码 1000）
	if _, err := conn.Write(buildClientFrame(true, WSText, []byte("close-me"), mask)); err != nil {
		t.Fatal(err)
	}
	if _, op, payload = readServerFrame(t, br); op != WSText || string(payload) != "bye" {
		t.Fatalf("关闭前文本异常: op=%d payload=%q", op, payload)
	}
	if fin, op, payload = readServerFrame(t, br); !fin || op != WSClose || len(payload) < 2 || binary.BigEndian.Uint16(payload[:2]) != 1000 {
		t.Fatalf("Close 帧异常: fin=%v op=%d payload=%v", fin, op, payload)
	}
	if string(payload[2:]) != "bye" {
		t.Fatalf("Close 原因=%q", payload[2:])
	}
	wg.Wait()
}

func TestWebSocketClientCloseAndPing(t *testing.T) {
	done := make(chan error, 1)
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/ws", func(c *Context) error {
			conn, err := c.Hijack()
			if err != nil {
				return err
			}
			defer conn.Close()
			// 服务端主动 Ping，客户端回 Pong；随后客户端发 Ping，ReadMessage 自动回 Pong
			if err := conn.WritePing([]byte("srv")); err != nil {
				done <- err
				return nil
			}
			_, _, err = conn.ReadMessage()
			done <- err
			return nil
		})
	}, nil)
	srv := httptest.NewServer(app)
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	conn, br, resp := wsHandshake(t, addr, "/ws")
	defer conn.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("握手失败: %d", resp.StatusCode)
	}
	// 收到服务端 Ping
	if fin, op, payload := readServerFrame(t, br); !fin || op != WSPing || string(payload) != "srv" {
		t.Fatalf("服务端 Ping 帧异常: fin=%v op=%d payload=%q", fin, op, payload)
	}
	mask := [4]byte{9, 8, 7, 6}
	// 客户端回 Pong（被 ReadMessage 忽略）后发送 Close 帧 → ReadMessage 返回 ErrWSClosed
	_, _ = conn.Write(buildClientFrame(true, WSPong, []byte("srv"), mask))
	_, _ = conn.Write(buildClientFrame(true, WSClose, []byte{0x03, 0xe8}, mask))
	// 服务端收到 Close 会回 Close 帧
	if fin, op, _ := readServerFrame(t, br); !fin || op != WSClose {
		t.Fatalf("服务端应回复 Close 帧: fin=%v op=%d", fin, op)
	}
	select {
	case err := <-done:
		if err != ErrWSClosed {
			t.Fatalf("服务端 ReadMessage 应返回 ErrWSClosed，实际 %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待服务端处理 Close 超时")
	}
}

func TestWebSocketRejectsUnmaskedClientFrame(t *testing.T) {
	serverErr := make(chan error, 1)
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/ws", func(c *Context) error {
			conn, err := c.Hijack()
			if err != nil {
				return err
			}
			defer conn.Close()
			_, _, err = conn.ReadMessage()
			serverErr <- err
			return nil
		})
	}, nil)
	srv := httptest.NewServer(app)
	defer srv.Close()
	conn, _, resp := wsHandshake(t, srv.Listener.Addr().String(), "/ws")
	defer conn.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("握手失败: %d", resp.StatusCode)
	}
	// 未掩码的客户端文本帧（协议违规）
	_, _ = conn.Write([]byte{0x81, 0x02, 'h', 'i'})
	select {
	case err := <-serverErr:
		if err == nil || !strings.Contains(err.Error(), "掩码") {
			t.Fatalf("未掩码帧应返回错误，实际 %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待服务端拒绝未掩码帧超时")
	}
}

func TestUpgradeValidationErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(r *http.Request)
		want   string
	}{
		{"非 GET 方法", func(r *http.Request) { r.Method = http.MethodPost }, "方法必须是 GET"},
		{"缺少 Upgrade 头", func(r *http.Request) { r.Header.Del("Upgrade"); r.Header.Del("Connection") }, "不是升级请求"},
		{"错误版本", func(r *http.Request) { r.Header.Set("Sec-WebSocket-Version", "8") }, "仅支持版本 13"},
		{"缺少 Key", func(r *http.Request) { r.Header.Del("Sec-WebSocket-Key") }, "缺少 Sec-WebSocket-Key"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/ws", nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		tc.mutate(req)
		if _, err := Upgrade(httptest.NewRecorder(), req); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err=%v，期望包含 %q", tc.name, err, tc.want)
		}
	}
	// 参数都合法，但 ResponseWriter 不支持 Hijack
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	if _, err := Upgrade(httptest.NewRecorder(), req); err == nil || !strings.Contains(err.Error(), "Hijack") {
		t.Errorf("不支持 Hijack 的 Writer 应报错: %v", err)
	}
	// 普通 HTTP 请求访问 WebSocket 路由：返回 400 JSON，连接未被破坏
	app, _ := newTestApp(t, nil, func(r *Router) {
		r.GET("/ws", func(c *Context) error {
			conn, err := c.Hijack()
			if err != nil {
				return BadRequest(err.Error())
			}
			defer conn.Close()
			return nil
		})
	}, nil)
	rec := doRequest(app, http.MethodPost, "/ws", nil, nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /ws 应为 405: %d", rec.Code)
	}
	rec = doRequest(app, http.MethodGet, "/ws", nil, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不是升级请求") {
		t.Fatalf("非升级 GET /ws 应 400: %d %s", rec.Code, rec.Body.String())
	}
}

func TestWebSocketFrameRoundTripLargeText(t *testing.T) {
	// 直接验证 WSConn 写出的长帧能被按 RFC 6455 解析（含 126/127 长度编码）
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	srv := &WSConn{conn: a}
	go func() {
		_ = srv.WriteMessage(WSText, bytes.Repeat([]byte("x"), 300))
		_ = srv.WriteMessage(WSBinary, bytes.Repeat([]byte("y"), 70000))
		_ = srv.WriteClose(1001, "going away")
	}()
	br := bufio.NewReader(b)
	if _, op, p := readServerFrame(t, br); op != WSText || len(p) != 300 {
		t.Fatalf("300 字节文本帧异常: op=%d len=%d", op, len(p))
	}
	if _, op, p := readServerFrame(t, br); op != WSBinary || len(p) != 70000 {
		t.Fatalf("70000 字节二进制帧异常: op=%d len=%d", op, len(p))
	}
	if _, op, p := readServerFrame(t, br); op != WSClose || binary.BigEndian.Uint16(p[:2]) != 1001 || string(p[2:]) != "going away" {
		t.Fatalf("Close 帧异常: op=%d payload=%v", op, p)
	}
}
