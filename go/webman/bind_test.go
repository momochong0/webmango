package webman

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

type scalarForm struct {
	Str   string  `form:"str"`
	Int   int     `form:"int"`
	Int8  int8    `form:"int8"`
	Uint  uint    `form:"uint"`
	Float float64 `form:"float"`
	Bool  bool    `form:"bool"`
	Ptr   *int    `form:"ptr"`
	Slice []int   `form:"nums"`
	NoTag string
	Skip  string `form:"-"`
	When  time.Time
	priv  string
}

func TestBindValuesScalars(t *testing.T) {
	vals := url.Values{
		"str":    {"hello"},
		"int":    {"-12"},
		"int8":   {"127"},
		"uint":   {"9"},
		"float":  {"2.5"},
		"bool":   {"true"},
		"ptr":    {"7"},
		"nums[]": {"1", "2", "3"},
		"NoTag":  {"nt"},
		"Skip":   {"ignored"},
		"When":   {"2026-01-01"},
	}
	var dst scalarForm
	if err := bindValues(&dst, vals); err != nil {
		t.Fatalf("bindValues: %v", err)
	}
	if dst.Str != "hello" || dst.Int != -12 || dst.Int8 != 127 || dst.Uint != 9 || dst.Float != 2.5 || !dst.Bool {
		t.Fatalf("标量绑定结果异常: %+v", dst)
	}
	if dst.Ptr == nil || *dst.Ptr != 7 {
		t.Errorf("指针字段=%v", dst.Ptr)
	}
	if !reflect.DeepEqual(dst.Slice, []int{1, 2, 3}) {
		t.Errorf("切片字段=%v", dst.Slice)
	}
	if dst.NoTag != "nt" || dst.Skip != "" || dst.priv != "" {
		t.Errorf("标签语义异常: %+v", dst)
	}
	if !dst.When.IsZero() {
		t.Errorf("time.Time 字段应被跳过: %v", dst.When)
	}

	// 切片也支持不带 [] 的键名
	var dst2 scalarForm
	if err := bindValues(&dst2, url.Values{"nums": {"4", "5"}}); err != nil || !reflect.DeepEqual(dst2.Slice, []int{4, 5}) {
		t.Errorf("无 [] 后缀切片绑定失败: %v %v", dst2.Slice, err)
	}
}

func TestBindValuesErrors(t *testing.T) {
	if err := bindValues(scalarForm{}, url.Values{}); err == nil {
		t.Error("非指针目标应报错")
	}
	var nilPtr *scalarForm
	if err := bindValues(nilPtr, url.Values{}); err == nil {
		t.Error("nil 指针目标应报错")
	}
	notStruct := 1
	if err := bindValues(&notStruct, url.Values{}); err == nil {
		t.Error("非结构体目标应报错")
	}

	cases := []struct {
		key, val, wantField, wantMsg string
	}{
		{"int", "abc", "字段 Int", "不是合法的整数"},
		{"int8", "999", "字段 Int8", "不是合法的整数"},
		{"uint", "-1", "字段 Uint", "不是合法的无符号整数"},
		{"float", "x", "字段 Float", "不是合法的浮点数"},
		{"bool", "maybe", "字段 Bool", "不是合法的布尔值"},
		{"ptr", "bad", "字段 Ptr", "不是合法的整数"},
		{"nums", "bad", "字段 Slice", "不是合法的整数"},
	}
	for _, tc := range cases {
		var dst scalarForm
		err := bindValues(&dst, url.Values{tc.key: {tc.val}})
		if err == nil || !strings.Contains(err.Error(), tc.wantField) || !strings.Contains(err.Error(), tc.wantMsg) {
			t.Errorf("key=%s 错误=%v，期望包含 %q 与 %q", tc.key, err, tc.wantField, tc.wantMsg)
		}
	}

	// 不支持的字段类型
	type unsupported struct {
		M map[string]string `form:"m"`
	}
	if err := bindValues(&unsupported{}, url.Values{"m": {"x"}}); err == nil || !strings.Contains(err.Error(), "不支持的字段类型") {
		t.Errorf("不支持类型错误=%v", err)
	}
}

func TestBindValuesMissingAndPointerReuse(t *testing.T) {
	existing := 5
	dst := scalarForm{Ptr: &existing, Slice: []int{9}}
	if err := bindValues(&dst, url.Values{}); err != nil {
		t.Fatal(err)
	}
	if dst.Ptr != &existing || *dst.Ptr != 5 || !reflect.DeepEqual(dst.Slice, []int{9}) {
		t.Errorf("缺失字段不应修改已有值: %+v", dst)
	}
}
