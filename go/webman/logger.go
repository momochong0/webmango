package webman

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// LogLevel 日志级别。
type LogLevel int

const (
	LevelDebug LogLevel = iota
	LevelInfo
	LevelWarn
	LevelError
)

func ParseLevel(s string) LogLevel {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

func (l LogLevel) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	default:
		return "INFO"
	}
}

// LogConfig 对应 config/log.yaml。
type LogConfig struct {
	Level   string `yaml:"level" json:"level"`
	Dir     string `yaml:"dir" json:"dir"`
	File    string `yaml:"file" json:"file"`
	Console bool   `yaml:"console" json:"console"`
	Prefix  string `yaml:"-" json:"-"` // 仅用于 master 等内部进程区分日志来源
}

type logCore struct {
	mu      sync.Mutex
	level   LogLevel
	console bool
	dir     string
	file    string
	prefix  string
	out     *os.File
	curDate string
}

// Logger 是轻量级按天切分的日志器，可安全并发使用；With 派生的子日志器共享底层输出。
type Logger struct {
	core   *logCore
	fields []any
}

// NewLogger 根据配置创建日志器；basePath 用于解析相对目录。
// 当 cfg.Dir 与 cfg.File 均为空时仅输出到控制台。
func NewLogger(cfg LogConfig, basePath string) *Logger {
	level := ParseLevel(cfg.Level)
	dir := cfg.Dir
	file := cfg.File
	if dir == "" && file == "" {
		// 仅控制台
		return &Logger{core: &logCore{level: level, console: cfg.Console, prefix: cfg.Prefix}}
	}
	if dir == "" {
		dir = "runtime/logs"
	}
	if !filepath.IsAbs(dir) && basePath != "" {
		dir = filepath.Join(basePath, dir)
	}
	if file == "" {
		file = "webmango"
	}
	return &Logger{core: &logCore{level: level, console: cfg.Console, dir: dir, file: file, prefix: cfg.Prefix}}
}

// With 返回附带固定字段的子日志器。
func (l *Logger) With(kv ...any) *Logger {
	if l == nil {
		return l
	}
	fields := make([]any, 0, len(l.fields)+len(kv))
	fields = append(fields, l.fields...)
	fields = append(fields, kv...)
	return &Logger{core: l.core, fields: fields}
}

// SetPrefix 设置日志前缀（如 "[master] "）。
func (l *Logger) SetPrefix(p string) {
	if l != nil && l.core != nil {
		l.core.prefix = p
	}
}

// SetConsole 开/关控制台输出。
func (l *Logger) SetConsole(on bool) {
	if l != nil && l.core != nil {
		l.core.console = on
	}
}

func (l *Logger) log(level LogLevel, msg string, kv ...any) {
	if l == nil || l.core == nil || level < l.core.level {
		return
	}
	now := time.Now()
	var b strings.Builder
	b.WriteString(now.Format("2006-01-02 15:04:05.000"))
	b.WriteByte(' ')
	b.WriteString(fmt.Sprintf("[%-5s] ", level.String()))
	if l.core.prefix != "" {
		b.WriteString(l.core.prefix)
	}
	b.WriteString(msg)
	writeKV := func(pairs []any) {
		for i := 0; i < len(pairs); i += 2 {
			b.WriteByte(' ')
			b.WriteString(fmt.Sprint(pairs[i]))
			b.WriteByte('=')
			if i+1 < len(pairs) {
				b.WriteString(formatLogValue(pairs[i+1]))
			}
		}
	}
	writeKV(l.fields)
	writeKV(kv)
	b.WriteByte('\n')
	line := b.String()

	c := l.core
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dir != "" {
		date := now.Format("2006-01-02")
		if c.out == nil || c.curDate != date {
			if c.out != nil {
				_ = c.out.Close()
				c.out = nil
			}
			if err := os.MkdirAll(c.dir, 0o755); err == nil {
				name := c.file
				if strings.Contains(name, "{date}") {
					name = strings.ReplaceAll(name, "{date}", date)
				} else {
					name = fmt.Sprintf("%s-%s.log", name, date)
				}
				if f, err := os.OpenFile(filepath.Join(c.dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
					c.out = f
					c.curDate = date
				}
			}
		}
		if c.out != nil {
			_, _ = c.out.WriteString(line)
		} else if !c.console {
			fmt.Fprint(os.Stderr, line)
			return
		}
	}
	if c.console {
		fmt.Fprint(os.Stdout, line)
	}
}

func formatLogValue(v any) string {
	s := fmt.Sprint(v)
	if s == "" || strings.ContainsAny(s, " \t\n\"=") {
		return fmt.Sprintf("%q", s)
	}
	return s
}

func (l *Logger) Debug(msg string, kv ...any) { l.log(LevelDebug, msg, kv...) }
func (l *Logger) Info(msg string, kv ...any)  { l.log(LevelInfo, msg, kv...) }
func (l *Logger) Warn(msg string, kv ...any)  { l.log(LevelWarn, msg, kv...) }
func (l *Logger) Error(msg string, kv ...any) { l.log(LevelError, msg, kv...) }

func (l *Logger) Debugf(format string, args ...any) { l.log(LevelDebug, fmt.Sprintf(format, args...)) }
func (l *Logger) Infof(format string, args ...any)  { l.log(LevelInfo, fmt.Sprintf(format, args...)) }
func (l *Logger) Warnf(format string, args ...any)  { l.log(LevelWarn, fmt.Sprintf(format, args...)) }
func (l *Logger) Errorf(format string, args ...any) { l.log(LevelError, fmt.Sprintf(format, args...)) }

// Close 关闭日志文件。
func (l *Logger) Close() error {
	if l == nil || l.core == nil {
		return nil
	}
	l.core.mu.Lock()
	defer l.core.mu.Unlock()
	if l.core.out != nil {
		err := l.core.out.Close()
		l.core.out = nil
		return err
	}
	return nil
}

var (
	stdLoggerMu sync.RWMutex
	stdLogger   = &Logger{core: &logCore{level: LevelInfo, console: true}}
)

// Log 返回全局日志器。
func Log() *Logger {
	stdLoggerMu.RLock()
	defer stdLoggerMu.RUnlock()
	return stdLogger
}

// SetLogger 设置全局日志器。
func SetLogger(l *Logger) {
	if l == nil {
		return
	}
	stdLoggerMu.Lock()
	stdLogger = l
	stdLoggerMu.Unlock()
}
