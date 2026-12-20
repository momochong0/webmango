package webman

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestHTTPErrorHelpers(t *testing.T) {
	if e := NewError(418, "茶壶"); e.Status != http.StatusTeapot || e.Message != "茶壶" || e.Data != nil || e.Error() != "茶壶" {
		t.Errorf("NewError=%+v", e)
	}
	if e := NewError(418, "茶壶", M{"a": 1}); e.Data == nil {
		t.Error("NewError data 未设置")
	}
	if e := BadRequest("bad"); e.Status != 400 || e.Message != "bad" {
		t.Errorf("BadRequest=%+v", e)
	}
	if e := Unauthorized("no"); e.Status != 401 {
		t.Errorf("Unauthorized=%+v", e)
	}
	if e := Forbidden("stop"); e.Status != 403 {
		t.Errorf("Forbidden=%+v", e)
	}
	if e := NotFound(); e.Status != 404 || e.Message != "Not Found" {
		t.Errorf("NotFound()=%+v", e)
	}
	if e := NotFound(""); e.Message != "Not Found" {
		t.Errorf("NotFound(空)=%+v", e)
	}
	if e := NotFound("没有"); e.Message != "没有" {
		t.Errorf("NotFound(自定义)=%+v", e)
	}
	if e := MethodNotAllowed(""); e.Status != 405 || e.Message != "Method Not Allowed" {
		t.Errorf("MethodNotAllowed(空)=%+v", e)
	}
	if e := Conflict("c"); e.Status != 409 || e.Message != "c" {
		t.Errorf("Conflict=%+v", e)
	}
	if e := TooManyRequests("slow"); e.Status != 429 {
		t.Errorf("TooManyRequests=%+v", e)
	}
	if e := InternalError(""); e.Status != 500 || e.Message != "Internal Server Error" {
		t.Errorf("InternalError(空)=%+v", e)
	}
	if e := InternalError("oops", 1); e.Message != "oops" || e.Data != 1 {
		t.Errorf("InternalError=%+v", e)
	}

	cause := errors.New("db down")
	e := BadRequest("参数错误").withErr(cause)
	if !strings.Contains(e.Error(), "参数错误: db down") {
		t.Errorf("带 cause 的 Error()=%q", e.Error())
	}
	if !errors.Is(e, cause) || e.Unwrap() != cause {
		t.Error("Unwrap 未返回 cause")
	}
	if he, ok := AsHTTPError(fmt.Errorf("wrap: %w", e)); !ok || he != e {
		t.Errorf("AsHTTPError 应能解包: %v %v", he, ok)
	}
	if _, ok := AsHTTPError(cause); ok {
		t.Error("普通 error 不应识别为 HTTPError")
	}
	if s := stackString(); !strings.Contains(s, "goroutine") {
		t.Errorf("stackString 内容异常: %q", s[:20])
	}
}
