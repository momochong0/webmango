package webman

import (
	"errors"
	"fmt"
	"net/http"
	"runtime"
)

// HTTPError 表示一个可以直接转换成 HTTP 响应的业务/框架错误。
type HTTPError struct {
	Status  int
	Message string
	Data    any
	Err     error
}

func (e *HTTPError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	return e.Message
}

func (e *HTTPError) Unwrap() error { return e.Err }

// NewError 创建 HTTPError。
func NewError(status int, message string, data ...any) *HTTPError {
	e := &HTTPError{Status: status, Message: message}
	if len(data) > 0 {
		e.Data = data[0]
	}
	return e
}

func BadRequest(msg string, data ...any) *HTTPError {
	return NewError(http.StatusBadRequest, msg, data...)
}
func Unauthorized(msg string, data ...any) *HTTPError {
	return NewError(http.StatusUnauthorized, msg, data...)
}
func Forbidden(msg string, data ...any) *HTTPError {
	return NewError(http.StatusForbidden, msg, data...)
}
func NotFound(msg ...string) *HTTPError {
	m := "Not Found"
	if len(msg) > 0 && msg[0] != "" {
		m = msg[0]
	}
	return NewError(http.StatusNotFound, m)
}
func MethodNotAllowed(msg string, data ...any) *HTTPError {
	if msg == "" {
		msg = "Method Not Allowed"
	}
	return NewError(http.StatusMethodNotAllowed, msg, data...)
}
func Conflict(msg string, data ...any) *HTTPError { return NewError(http.StatusConflict, msg, data...) }
func TooManyRequests(msg string, data ...any) *HTTPError {
	return NewError(http.StatusTooManyRequests, msg, data...)
}
func InternalError(msg string, data ...any) *HTTPError {
	if msg == "" {
		msg = "Internal Server Error"
	}
	return NewError(http.StatusInternalServerError, msg, data...)
}

// withErr 附带底层错误（不覆盖业务消息）。
func (e *HTTPError) withErr(err error) *HTTPError {
	e.Err = err
	return e
}

func stackString(skip ...int) string {
	buf := make([]byte, 8192)
	n := runtime.Stack(buf, false)
	return string(buf[:n])
}

// AsHTTPError 尝试把 error 转换成 *HTTPError。
func AsHTTPError(err error) (*HTTPError, bool) {
	var he *HTTPError
	if errors.As(err, &he) {
		return he, true
	}
	return nil, false
}
