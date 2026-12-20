// Package hooks 提供 WordPress 风格的 Action / Filter 钩子机制，作为 webmango 插件的扩展点。
//
//   - Action（动作）：在某个事件点依次执行多个回调，无返回值（类似 do_action）。
//   - Filter（过滤器）：把值依次交给多个回调加工，最终返回加工后的值（类似 apply_filters）。
//   - 同一个 tag 下按 priority 升序执行（数值越小越先执行，默认 10），相同优先级按注册顺序执行。
//
// 每个 App 拥有独立的 Hooks 实例（见 App.Hooks），因此测试与多应用互不影响。
package hooks

import (
	"sort"
	"sync"
)

// DefaultPriority 是未显式指定优先级时的默认值。
const DefaultPriority = 10

// ActionFunc 是动作回调，可接收任意参数。
type ActionFunc func(args ...any)

// FilterFunc 是过滤器回调：value 为上一个过滤器的返回值，args 为调用方传入的附加参数。
type FilterFunc func(value any, args ...any) any

type actionEntry struct {
	id       uint64
	priority int
	order    uint64
	fn       ActionFunc
}

type filterEntry struct {
	id       uint64
	priority int
	order    uint64
	fn       FilterFunc
}

// Hooks 是并发安全的分发器：支持动态注册/移除，执行时按优先级顺序调用。
type Hooks struct {
	mu      sync.RWMutex
	seq     uint64
	actions map[string][]*actionEntry
	filters map[string][]*filterEntry
}

// New 创建空的钩子分发器。
func New() *Hooks {
	return &Hooks{
		actions: make(map[string][]*actionEntry),
		filters: make(map[string][]*filterEntry),
	}
}

func priorityOf(p []int) int {
	if len(p) == 0 {
		return DefaultPriority
	}
	return p[0]
}

// AddAction 注册动作回调，返回回调 ID（可用于 RemoveAction）。
func (h *Hooks) AddAction(tag string, fn ActionFunc, priority ...int) uint64 {
	if fn == nil || tag == "" {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	e := &actionEntry{id: h.seq, priority: priorityOf(priority), order: h.seq, fn: fn}
	list := h.actions[tag]
	idx := sort.Search(len(list), func(i int) bool { return list[i].priority > e.priority })
	list = append(list, nil)
	copy(list[idx+1:], list[idx:])
	list[idx] = e
	h.actions[tag] = list
	return e.id
}

// RemoveAction 按 ID 移除动作回调，返回是否移除成功。
func (h *Hooks) RemoveAction(tag string, id uint64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.actions[tag]
	for i, e := range list {
		if e.id == id {
			h.actions[tag] = append(list[:i], list[i+1:]...)
			if len(h.actions[tag]) == 0 {
				delete(h.actions, tag)
			}
			return true
		}
	}
	return false
}

// DoAction 触发动作：按优先级顺序调用该 tag 下的全部回调。
func (h *Hooks) DoAction(tag string, args ...any) {
	h.mu.RLock()
	list := h.actions[tag]
	entries := make([]*actionEntry, len(list))
	copy(entries, list)
	h.mu.RUnlock()
	for _, e := range entries {
		e.fn(args...)
	}
}

// AddFilter 注册过滤器回调，返回回调 ID（可用于 RemoveFilter）。
func (h *Hooks) AddFilter(tag string, fn FilterFunc, priority ...int) uint64 {
	if fn == nil || tag == "" {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	e := &filterEntry{id: h.seq, priority: priorityOf(priority), order: h.seq, fn: fn}
	list := h.filters[tag]
	idx := sort.Search(len(list), func(i int) bool { return list[i].priority > e.priority })
	list = append(list, nil)
	copy(list[idx+1:], list[idx:])
	list[idx] = e
	h.filters[tag] = list
	return e.id
}

// RemoveFilter 按 ID 移除过滤器回调，返回是否移除成功。
func (h *Hooks) RemoveFilter(tag string, id uint64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.filters[tag]
	for i, e := range list {
		if e.id == id {
			h.filters[tag] = append(list[:i], list[i+1:]...)
			if len(h.filters[tag]) == 0 {
				delete(h.filters, tag)
			}
			return true
		}
	}
	return false
}

// ApplyFilters 依次调用过滤器并返回最终值；没有注册任何过滤器时原样返回 value。
func (h *Hooks) ApplyFilters(tag string, value any, args ...any) any {
	h.mu.RLock()
	list := h.filters[tag]
	entries := make([]*filterEntry, len(list))
	copy(entries, list)
	h.mu.RUnlock()
	for _, e := range entries {
		value = e.fn(value, args...)
	}
	return value
}

// HasAction 判断某个 tag 下是否注册了动作回调。
func (h *Hooks) HasAction(tag string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.actions[tag]) > 0
}

// HasFilter 判断某个 tag 下是否注册了过滤器回调。
func (h *Hooks) HasFilter(tag string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.filters[tag]) > 0
}

// ActionCount 返回某个 tag 下的动作回调数量。
func (h *Hooks) ActionCount(tag string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.actions[tag])
}

// FilterCount 返回某个 tag 下的过滤器回调数量。
func (h *Hooks) FilterCount(tag string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.filters[tag])
}
