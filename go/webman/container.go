package webman

import (
	"fmt"
	"reflect"
	"sort"
	"sync"
)

// Factory 创建依赖实例的工厂函数。
type Factory func(c *Container) (any, error)

// Container 是轻量级依赖注入容器，对应 webman 的 container：
// Bind 注册懒加载单例（每个 worker 进程内只创建一次），Make 每次创建新实例。
type Container struct {
	mu        sync.RWMutex
	instances map[string]any
	factories map[string]Factory
	names     map[string]any // 保留注册顺序无关，仅用于展示
}

func NewContainer() *Container {
	return &Container{
		instances: make(map[string]any),
		factories: make(map[string]Factory),
		names:     make(map[string]any),
	}
}

// Bind 注册单例工厂。
func (c *Container) Bind(name string, f Factory) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.instances, name)
	c.factories[name] = f
	c.names[name] = struct{}{}
}

// Instance 直接注册一个已存在的实例。
func (c *Container) Instance(name string, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.factories, name)
	c.instances[name] = v
	c.names[name] = struct{}{}
}

// Has 判断是否注册了指定名称。
func (c *Container) Has(name string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, ok := c.instances[name]; ok {
		return true
	}
	_, ok := c.factories[name]
	return ok
}

// Get 获取（必要时创建并缓存）单例实例。
func (c *Container) Get(name string) (any, error) {
	c.mu.RLock()
	if v, ok := c.instances[name]; ok {
		c.mu.RUnlock()
		return v, nil
	}
	f, ok := c.factories[name]
	c.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("container: 未注册 %q", name)
	}
	v, err := f(c)
	if err != nil {
		return nil, fmt.Errorf("container: 创建 %q 失败: %w", name, err)
	}
	c.mu.Lock()
	if existing, ok := c.instances[name]; ok {
		c.mu.Unlock()
		return existing, nil
	}
	c.instances[name] = v
	c.mu.Unlock()
	return v, nil
}

// Make 每次调用工厂创建新实例，不复用缓存。
func (c *Container) Make(name string) (any, error) {
	c.mu.RLock()
	f, ok := c.factories[name]
	c.mu.RUnlock()
	if !ok {
		if v, err := c.Get(name); err == nil {
			return v, nil
		}
		return nil, fmt.Errorf("container: 未注册 %q", name)
	}
	v, err := f(c)
	if err != nil {
		return nil, fmt.Errorf("container: 创建 %q 失败: %w", name, err)
	}
	return v, nil
}

// Names 返回已注册的全部名称（排序后）。
func (c *Container) Names() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]string, 0, len(c.names))
	for n := range c.names {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

var (
	defaultContainerMu sync.RWMutex
	defaultContainer   = NewContainer()
)

// Default 返回全局默认容器。
func Default() *Container {
	defaultContainerMu.RLock()
	defer defaultContainerMu.RUnlock()
	return defaultContainer
}

// SetDefaultContainer 替换全局默认容器。
func SetDefaultContainer(c *Container) {
	defaultContainerMu.Lock()
	defaultContainer = c
	defaultContainerMu.Unlock()
}

// typeName 以反射类型名作为默认注册名。
func typeName[T any]() string {
	return reflect.TypeOf((*T)(nil)).Elem().String()
}

// Bind 以类型名注册单例工厂。
func Bind[T any](f func(c *Container) (T, error)) {
	BindNamed(typeName[T](), f)
}

// BindNamed 以指定名称注册单例工厂。
func BindNamed[T any](name string, f func(c *Container) (T, error)) {
	Default().Bind(name, func(c *Container) (any, error) { return f(c) })
}

// Set 直接注入实例（以类型名注册）。
func Set[T any](v T) {
	Default().Instance(typeName[T](), v)
}

// Resolve 获取单例实例。
func Resolve[T any]() (T, error) {
	var zero T
	v, err := Default().Get(typeName[T]())
	if err != nil {
		return zero, err
	}
	t, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("container: %s 类型不匹配", typeName[T]())
	}
	return t, nil
}

// MustResolve 获取单例实例，失败时 panic（适合在启动阶段使用）。
func MustResolve[T any]() T {
	v, err := Resolve[T]()
	if err != nil {
		panic(err)
	}
	return v
}

// Make 每次创建新实例（以类型名解析工厂）。
func Make[T any]() (T, error) {
	var zero T
	v, err := Default().Make(typeName[T]())
	if err != nil {
		return zero, err
	}
	t, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("container: %s 类型不匹配", typeName[T]())
	}
	return t, nil
}

// Invoke 解析函数参数并调用，用于依赖注入式执行。
func (c *Container) Invoke(fn any) ([]any, error) {
	fv := reflect.ValueOf(fn)
	if fv.Kind() != reflect.Func {
		return nil, fmt.Errorf("container: Invoke 需要函数")
	}
	ft := fv.Type()
	args := make([]reflect.Value, 0, ft.NumIn())
	for i := 0; i < ft.NumIn(); i++ {
		pt := ft.In(i)
		name := pt.String()
		v, err := c.Get(name)
		if err != nil {
			return nil, err
		}
		rv := reflect.ValueOf(v)
		if !rv.IsValid() {
			rv = reflect.Zero(pt)
		} else if !rv.Type().AssignableTo(pt) {
			return nil, fmt.Errorf("container: 参数 %d 需要 %s，实际 %s", i, name, rv.Type())
		}
		args = append(args, rv)
	}
	out := fv.Call(args)
	results := make([]any, 0, len(out))
	for _, o := range out {
		results = append(results, o.Interface())
	}
	return results, nil
}
