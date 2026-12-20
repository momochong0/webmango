// Package event 提供进程内同步事件总线，对应 webman 的 Event 组件。
package event

import "sync"

// Listener 是事件监听器。
type Listener func(payload any)

// Dispatcher 是事件分发器。
type Dispatcher struct {
	mu        sync.RWMutex
	listeners map[string][]Listener
}

// New 创建事件分发器。
func New() *Dispatcher {
	return &Dispatcher{listeners: make(map[string][]Listener)}
}

// On 注册监听器。
func (d *Dispatcher) On(name string, l Listener) {
	if l == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.listeners[name] = append(d.listeners[name], l)
}

// Emit 同步触发事件，按注册顺序调用监听器。
func (d *Dispatcher) Emit(name string, payload any) {
	d.mu.RLock()
	ls := append([]Listener(nil), d.listeners[name]...)
	d.mu.RUnlock()
	for _, l := range ls {
		l(payload)
	}
}

// Count 返回某事件的监听器数量。
func (d *Dispatcher) Count(name string) int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.listeners[name])
}
