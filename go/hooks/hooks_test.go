package hooks

import (
	"reflect"
	"testing"
)

func TestActionsRunInPriorityThenRegistrationOrder(t *testing.T) {
	h := New()
	var order []string
	h.AddAction("boot", func(args ...any) { order = append(order, "default-1") })
	h.AddAction("boot", func(args ...any) { order = append(order, "early") }, 1)
	h.AddAction("boot", func(args ...any) { order = append(order, "default-2") })
	h.AddAction("boot", func(args ...any) { order = append(order, "late") }, 99)
	h.AddAction("boot", func(args ...any) { order = append(order, "early-2") }, 1)
	if h.ActionCount("boot") != 5 {
		t.Fatalf("ActionCount: %d", h.ActionCount("boot"))
	}

	h.DoAction("boot", "a", 1)
	want := []string{"early", "early-2", "default-1", "default-2", "late"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("执行顺序 = %v, want %v", order, want)
	}
}

func TestFiltersChainValueAndArgs(t *testing.T) {
	h := New()
	h.AddFilter("title", func(v any, args ...any) any {
		return v.(string) + "-default"
	})
	h.AddFilter("title", func(v any, args ...any) any {
		return v.(string) + ":" + args[0].(string)
	}, 5)
	h.AddFilter("title", func(v any, args ...any) any {
		return "[" + v.(string) + "]"
	}, 20)

	got := h.ApplyFilters("title", "hello", "arg")
	if got != "[hello:arg-default]" {
		t.Fatalf("ApplyFilters = %v", got)
	}
	// 无过滤器的 tag 原样返回
	if v := h.ApplyFilters("none", 42); v != 42 {
		t.Fatalf("none = %v", v)
	}
}

func TestRemoveCallbacksAndNilSafety(t *testing.T) {
	h := New()
	called := 0
	id1 := h.AddAction("a", func(args ...any) { called++ })
	id2 := h.AddAction("a", func(args ...any) { called += 10 }, 20)
	if id1 == 0 || id2 == 0 {
		t.Fatalf("AddAction 应返回非零 ID: %d %d", id1, id2)
	}
	if !h.RemoveAction("a", id1) || h.RemoveAction("a", id1) {
		t.Fatalf("RemoveAction 返回值异常")
	}
	h.DoAction("a")
	if called != 10 {
		t.Fatalf("called = %d", called)
	}
	if h.HasAction("a") == false {
		t.Fatalf("仍有剩余动作")
	}
	if !h.RemoveAction("a", id2) || h.HasAction("a") {
		t.Fatalf("全部移除后 HasAction 应为 false")
	}

	fid := h.AddFilter("f", func(v any, args ...any) any { return "x" })
	if !h.HasFilter("f") || h.FilterCount("f") != 1 {
		t.Fatalf("filter 计数异常")
	}
	if !h.RemoveFilter("f", fid) || h.HasFilter("f") {
		t.Fatalf("RemoveFilter 异常")
	}
	// nil 回调与空 tag 应被忽略
	if h.AddAction("", func(args ...any) {}) != 0 || h.AddFilter("f", nil) != 0 {
		t.Fatalf("非法注册应返回 0")
	}
}

func TestConcurrentRegistrationAndExecution(t *testing.T) {
	h := New()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			h.AddAction("tick", func(args ...any) {})
			h.AddFilter("val", func(v any, args ...any) any { return v })
		}
	}()
	for i := 0; i < 200; i++ {
		h.DoAction("tick")
		_ = h.ApplyFilters("val", i)
	}
	<-done
	if h.ActionCount("tick") != 200 || h.FilterCount("val") != 200 {
		t.Fatalf("并发注册计数错误: %d %d", h.ActionCount("tick"), h.FilterCount("val"))
	}
}
