package webman

import (
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"
)

// bindValues 把 url.Values 按 form/json 标签绑定到结构体指针。
func bindValues(dst any, values url.Values) error {
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("绑定目标必须是非空结构体指针")
	}
	return bindStruct(rv.Elem(), values)
}

func bindStruct(sv reflect.Value, values url.Values) error {
	st := sv.Type()
	for i := 0; i < st.NumField(); i++ {
		field := st.Field(i)
		if !field.IsExported() {
			continue
		}
		fv := sv.Field(i)
		tag := field.Tag.Get("form")
		if tag == "" {
			tag = field.Tag.Get("json")
		}
		if tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name == "" {
			name = field.Name
		}
		// 嵌套结构体递归绑定
		if fv.Kind() == reflect.Struct && field.Tag.Get("form") == "" && field.Tag.Get("json") == "" {
			ft := fv.Type()
			if ft.PkgPath() != "" && !anonymousStruct(ft) {
				continue // 跳过 time.Time 等标准库类型
			}
			if err := bindStruct(fv, values); err != nil {
				return err
			}
			continue
		}
		if fv.Kind() == reflect.Pointer {
			vals, ok := values[name]
			if !ok || len(vals) == 0 {
				continue
			}
			if fv.IsNil() {
				fv.Set(reflect.New(fv.Type().Elem()))
			}
			if err := setScalar(fv.Elem(), vals[0]); err != nil {
				return fmt.Errorf("字段 %s: %w", field.Name, err)
			}
			continue
		}
		if fv.Kind() == reflect.Slice {
			vals, ok := values[name+"[]"]
			if !ok {
				vals, ok = values[name]
			}
			if !ok {
				continue
			}
			slice := reflect.MakeSlice(fv.Type(), len(vals), len(vals))
			for j, v := range vals {
				if err := setScalar(slice.Index(j), v); err != nil {
					return fmt.Errorf("字段 %s: %w", field.Name, err)
				}
			}
			fv.Set(slice)
			continue
		}
		vals, ok := values[name]
		if !ok || len(vals) == 0 {
			continue
		}
		if err := setScalar(fv, vals[0]); err != nil {
			return fmt.Errorf("字段 %s: %w", field.Name, err)
		}
	}
	return nil
}

func anonymousStruct(t reflect.Type) bool {
	// 只对自定义结构体递归（包路径非空且非 time.Time 等）
	return t.Kind() == reflect.Struct && t.PkgPath() != "" && t.Name() != "Time"
}

func setScalar(v reflect.Value, s string) error {
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
		return nil
	case reflect.Bool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return fmt.Errorf("不是合法的布尔值: %q", s)
		}
		v.SetBool(b)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(s, 10, v.Type().Bits())
		if err != nil {
			return fmt.Errorf("不是合法的整数: %q", s)
		}
		v.SetInt(n)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(s, 10, v.Type().Bits())
		if err != nil {
			return fmt.Errorf("不是合法的无符号整数: %q", s)
		}
		v.SetUint(n)
		return nil
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(s, v.Type().Bits())
		if err != nil {
			return fmt.Errorf("不是合法的浮点数: %q", s)
		}
		v.SetFloat(f)
		return nil
	default:
		return fmt.Errorf("不支持的字段类型 %s", v.Type())
	}
}
