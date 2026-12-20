package webman

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// WebSocket 帧操作码（RFC 6455）。
const (
	WSText   = 1
	WSBinary = 2
	WSClose  = 8
	WSPing   = 9
	WSPong   = 10
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// ErrWSClosed 表示对端已关闭 WebSocket 连接。
var ErrWSClosed = errors.New("websocket: connection closed")

// WSConn 是一个已升级的 WebSocket 连接（服务端侧），并发写安全。
type WSConn struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	mu   sync.Mutex // 保护写状态
}

// Upgrade 将 HTTP 请求升级为 WebSocket 连接。
func Upgrade(w http.ResponseWriter, r *http.Request) (*WSConn, error) {
	if r.Method != http.MethodGet {
		return nil, fmt.Errorf("websocket: 方法必须是 GET")
	}
	if !headerContainsToken(r.Header, "Connection", "upgrade") || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return nil, fmt.Errorf("websocket: 不是升级请求")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		return nil, fmt.Errorf("websocket: 仅支持版本 13")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		return nil, fmt.Errorf("websocket: 缺少 Sec-WebSocket-Key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, fmt.Errorf("websocket: 当前 ResponseWriter 不支持 Hijack")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{}) // 清除 http.Server 设置的超时
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &WSConn{conn: conn, br: rw.Reader}, nil
}

func headerContainsToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// RemoteAddr 返回对端地址。
func (c *WSConn) RemoteAddr() string { return c.conn.RemoteAddr().String() }

// SetReadDeadline 设置读超时。
func (c *WSConn) SetReadDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }

// SetWriteDeadline 设置写超时。
func (c *WSConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

// ReadMessage 读取一条完整消息（自动处理分片、Ping/Pong 与 Close 控制帧）。
func (c *WSConn) ReadMessage() (int, []byte, error) {
	var msgOp int
	var buf []byte
	for {
		fin, op, payload, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case WSClose:
			_ = c.WriteClose(1000, "")
			return 0, nil, ErrWSClosed
		case WSPing:
			_ = c.WriteMessage(WSPong, payload)
			continue
		case WSPong:
			continue
		case WSText, WSBinary:
			msgOp = op
			buf = append(buf[:0], payload...)
			if fin {
				return msgOp, buf, nil
			}
		case 0: // continuation
			if msgOp == 0 {
				return 0, nil, fmt.Errorf("websocket: 意外的续帧")
			}
			buf = append(buf, payload...)
			if len(buf) > 16<<20 {
				return 0, nil, fmt.Errorf("websocket: 消息过大")
			}
			if fin {
				return msgOp, buf, nil
			}
		default:
			return 0, nil, fmt.Errorf("websocket: 未知操作码 %d", op)
		}
	}
}

func (c *WSConn) readFrame() (fin bool, op int, payload []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(c.br, hdr[:]); err != nil {
		return
	}
	fin = hdr[0]&0x80 != 0
	op = int(hdr[0] & 0x0f)
	if hdr[0]&0x70 != 0 {
		return false, 0, nil, fmt.Errorf("websocket: 不支持扩展位")
	}
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > 16<<20 {
		return false, 0, nil, fmt.Errorf("websocket: 帧过大")
	}
	if !masked {
		return false, 0, nil, fmt.Errorf("websocket: 客户端帧必须掩码")
	}
	var mask [4]byte
	if _, err = io.ReadFull(c.br, mask[:]); err != nil {
		return
	}
	payload = make([]byte, length)
	if _, err = io.ReadFull(c.br, payload); err != nil {
		return
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return fin, op, payload, nil
}

// WriteMessage 写入一条消息帧（服务端帧不掩码）。
func (c *WSConn) WriteMessage(op int, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	var hdr []byte
	hdr = append(hdr, byte(0x80|op))
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, ext[:]...)
	}
	if _, err := c.conn.Write(hdr); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// WriteText 发送文本消息。
func (c *WSConn) WriteText(s string) error { return c.WriteMessage(WSText, []byte(s)) }

// WriteJSON 把值序列化为 JSON 文本帧发送。
func (c *WSConn) WriteJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteMessage(WSText, b)
}

// WritePing 发送 Ping。
func (c *WSConn) WritePing(payload []byte) error { return c.WriteMessage(WSPing, payload) }

// WriteClose 发送 Close 帧。
func (c *WSConn) WriteClose(code uint16, reason string) error {
	payload := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(payload, code)
	copy(payload[2:], reason)
	err := c.WriteMessage(WSClose, payload)
	_ = c.conn.Close()
	return err
}

// Close 关闭底层连接。
func (c *WSConn) Close() error { return c.conn.Close() }
