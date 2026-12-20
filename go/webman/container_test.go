package webman

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

type containerDep struct {
	Name string
}

func TestContainerBindGetSingleton(t *testing.T) {
	c := NewContainer()
	created := 0
	c.Bind("dep", func(ct *Container) (any, error) {
		created++
		return &containerDep{Name: "svc"}, nil
	})
	if !c.Has("dep") || c.Has("missing") {
		t.Fatal("Has 行为异常")
	}
	v1, err := c.Get("dep")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	v2, _ := c.Get("dep")
	if v1 != v2 || created != 1 {
		t.Fatalf("单例应只创建一次: created=%d same=%v", created, v1 == v2)
	}
	if dep := v1.(*containerDep); dep.Name != "svc" {
		t.Errorf("实例内容异常: %+v", dep)
	}
	// Make 每次创建新实例
	m1, _ := c.Make("dep")
	m2, _ := c.Make("dep")
	if m1 == m2 || created != 3 {
		t.Fatalf("Make 应每次创建: created=%d", created)
	}
	// Instance 覆盖工厂
	c.Instance("dep", &containerDep{Name: "override"})
	if v, _ := c.Get("dep"); v.(*containerDep).Name != "override" {
		t.Errorf("Instance 未覆盖: %v", v)
	}
	// Instance 后再 Make 走 Get（返回已有实例）
	mm, _ := c.Make("dep")
	if mm.(*containerDep).Name != "override" {
		t.Errorf("Instance 后 Make 应返回已有实例: %v", mm)
	}
	// 再次 Bind 覆盖实例
	c.Bind("dep", func(ct *Container) (any, error) { return &containerDep{Name: "rebind"}, nil })
	if v, _ := c.Get("dep"); v.(*containerDep).Name != "rebind" {
		t.Errorf("Bind 未覆盖实例: %v", v)
	}
}

func TestContainerErrorsAndNames(t *testing.T) {
	c := NewContainer()
	if _, err := c.Get("nope"); err == nil || !strings.Contains(err.Error(), "未注册") {
		t.Fatalf("未注册 Get 错误=%v", err)
	}
	if _, err := c.Make("nope"); err == nil || !strings.Contains(err.Error(), "未注册") {
		t.Fatalf("未注册 Make 错误=%v", err)
	}
	boom := errors.New("boom")
	c.Bind("bad", func(ct *Container) (any, error) { return nil, boom })
	if _, err := c.Get("bad"); err == nil || !errors.Is(err, boom) {
		t.Fatalf("工厂错误应被包装: %v", err)
	}
	if _, err := c.Make("bad"); err == nil || !errors.Is(err, boom) {
		t.Fatalf("Make 工厂错误应被包装: %v", err)
	}
	c.Instance("z", 1)
	c.Instance("a", 2)
	c.Bind("m", func(ct *Container) (any, error) { return 3, nil })
	if got := c.Names(); !reflect.DeepEqual(got, []string{"a", "bad", "m", "z"}) {
		t.Errorf("Names()=%v", got)
	}
}

func TestContainerGenericsAndDefault(t *testing.T) {
	old := Default()
	SetDefaultContainer(NewContainer())
	defer SetDefaultContainer(old)

	created := 0
	Bind[*containerDep](func(c *Container) (*containerDep, error) {
		created++
		return &containerDep{Name: "generic"}, nil
	})
	d, err := Resolve[*containerDep]()
	if err != nil || d.Name != "generic" {
		t.Fatalf("Resolve: %v %v", d, err)
	}
	if MustResolve[*containerDep]() != d || created != 1 {
		t.Fatalf("MustResolve 未复用单例: created=%d", created)
	}
	m, err := Make[*containerDep]()
	if err != nil || m == d || created != 2 {
		t.Fatalf("Make[T] 应创建新实例: %v created=%d", err, created)
	}
	// 类型不匹配：以同名注册了错误类型的实例
	Default().Instance(typeName[*containerDep](), "not-a-dep")
	if _, err := Resolve[*containerDep](); err == nil {
		t.Fatal("类型不匹配的 Resolve 应报错")
	}
	if _, err := Make[*containerDep](); err == nil {
		t.Fatal("类型不匹配的 Make 应报错")
	}
	// Set 按类型名覆盖
	Set[*containerDep](&containerDep{Name: "set"})
	if got := MustResolve[*containerDep](); got.Name != "set" {
		t.Errorf("Set 后 Resolve=%v", got)
	}
	// 未注册时 MustResolve panic
	func() {
		defer func() {
			if recover() == nil {
				t.Error("未注册类型 MustResolve 应 panic")
			}
		}()
		MustResolve[containerDep]()
	}()
}

func TestContainerInvoke(t *testing.T) {
	c := NewContainer()
	c.Instance(typeName[*containerDep](), &containerDep{Name: "invoked"})
	c.Instance(typeName[int](), 3)

	results, err := c.Invoke(func(d *containerDep, n int) (string, int) {
		return d.Name, n * 2
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if len(results) != 2 || results[0] != "invoked" || results[1] != 6 {
		t.Fatalf("Invoke 返回值=%v", results)
	}
	if _, err := c.Invoke("not a func"); err == nil {
		t.Error("Invoke 非函数应报错")
	}
	if _, err := c.Invoke(func(s string) {}); err == nil {
		t.Error("缺少依赖时应报错")
	}
	c.Instance(typeName[int](), "not-int")
	if _, err := c.Invoke(func(n int) {}); err == nil {
		t.Error("依赖类型不匹配时应报错")
	}
}
