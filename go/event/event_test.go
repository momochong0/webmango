package event

import (
	"sync"
	"testing"
)

func TestDispatcherOnEmitOrder(t *testing.T) {
	d := New()
	var got []string
	d.On("user.created", func(p any) { got = append(got, "a:"+p.(string)) })
	d.On("user.created", nil) // nil 监听器应被忽略
	d.On("user.created", func(p any) { got = append(got, "b:"+p.(string)) })
	d.On("other", func(p any) { got = append(got, "other") })

	if n := d.Count("user.created"); n != 2 {
		t.Fatalf("Count(user.created)=%d，期望 2", n)
	}
	if n := d.Count("missing"); n != 0 {
		t.Fatalf("Count(missing)=%d，期望 0", n)
	}

	d.Emit("user.created", "webmango")
	d.Emit("missing", nil) // 无监听器不 panic
	want := []string{"a:webmango", "b:webmango"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("触发结果=%v，期望 %v", got, want)
	}
	if d.Count("other") != 1 {
		t.Fatalf("other 监听器数量=%d", d.Count("other"))
	}
}

func TestDispatcherEmitCopiesListeners(t *testing.T) {
	// Emit 期间新增的监听器不应影响本次分发（避免持锁回调导致死锁/迭代异常）。
	d := New()
	calls := 0
	d.On("evt", func(p any) {
		calls++
		d.On("evt", func(p any) { calls += 100 })
	})
	d.Emit("evt", nil)
	if calls != 1 {
		t.Fatalf("首次 Emit 调用次数=%d，期望 1", calls)
	}
	d.Emit("evt", nil)
	if calls != 102 {
		t.Fatalf("第二次 Emit 调用次数=%d，期望 102", calls)
	}
}

func TestDispatcherConcurrent(t *testing.T) {
	d := New()
	var mu sync.Mutex
	total := 0
	for i := 0; i < 4; i++ {
		d.On("tick", func(p any) {
			mu.Lock()
			total++
			mu.Unlock()
		})
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				d.Emit("tick", nil)
				d.On("extra", func(any) {})
				_ = d.Count("tick")
			}
		}()
	}
	wg.Wait()
	if total != 8*50*4 {
		t.Fatalf("并发触发次数=%d，期望 %d", total, 8*50*4)
	}
}
