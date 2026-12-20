package webman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoggerLevelsFormatAndRotationFile(t *testing.T) {
	dir := t.TempDir()
	lg := NewLogger(LogConfig{Level: "warn", Dir: dir, File: "app"}, "")
	lg.SetPrefix("[test] ")
	lg.With("worker", 1, "msg", "a b").Warn("hello", "key", "x=y")
	lg.Info("info-should-be-filtered")
	lg.Debugf("debug %d", 1)
	lg.Error("error-line")
	lg.Errorf("error %s", "fmt")
	if err := lg.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Close 可重复调用
	if err := lg.Close(); err != nil {
		t.Fatalf("重复 Close: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("日志目录内容=%v err=%v", entries, err)
	}
	name := entries[0].Name()
	if !strings.HasPrefix(name, "app-") || !strings.HasSuffix(name, ".log") {
		t.Fatalf("日志文件名格式异常: %s", name)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, name))
	text := string(raw)
	for _, want := range []string{"[WARN ] [test] hello", `worker=1`, `key="x=y"`} {
		if !strings.Contains(text, want) {
			t.Errorf("日志内容缺少 %q:\n%s", want, text)
		}
	}
	// level=warn 时 info/debug 不输出
	if strings.Contains(text, "info-should-be-filtered") || strings.Contains(text, "debug 1") {
		t.Errorf("低于级别的日志不应输出:\n%s", text)
	}
	if !strings.Contains(text, "[ERROR] [test] error-line") || !strings.Contains(text, "error fmt") {
		t.Errorf("ERROR 日志缺失:\n%s", text)
	}

	// 重新创建同名 logger 追加写入
	lg2 := NewLogger(LogConfig{Level: "info", Dir: dir, File: "app"}, "")
	lg2.Info("second")
	_ = lg2.Close()
	raw, _ = os.ReadFile(filepath.Join(dir, name))
	if strings.Count(string(raw), "second") != 1 || !strings.Contains(string(raw), "error-line") {
		t.Errorf("追加写入异常:\n%s", raw)
	}

	// 文件名含 {date} 占位符
	lg3 := NewLogger(LogConfig{Level: "info", Dir: dir, File: "daily-{date}.log"}, "")
	lg3.Info("dated")
	_ = lg3.Close()
	found := false
	entries, _ = os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "daily-") && strings.HasSuffix(e.Name(), ".log") {
			found = true
		}
	}
	if !found {
		t.Errorf("{date} 占位符未生效: %v", entries)
	}

	// 相对目录按 basePath 解析；仅控制台时不创建文件
	base := t.TempDir()
	lg4 := NewLogger(LogConfig{Level: "info", Dir: "logs", File: "rel"}, base)
	lg4.Info("relative")
	_ = lg4.Close()
	if files, _ := filepath.Glob(filepath.Join(base, "logs", "rel-*.log")); len(files) != 1 {
		t.Errorf("相对日志目录未按 basePath 解析: %v", files)
	}
	lg5 := NewLogger(LogConfig{Level: "error", Console: false, File: "console-only"}, base)
	lg5.Info("filtered")
	lg5.SetConsole(false)
	lg5.Debug("filtered")
	_ = lg5.Close() // 无文件，安全返回
}

func TestLoggerHelpers(t *testing.T) {
	cases := map[string]LogLevel{"debug": LevelDebug, "INFO": LevelInfo, "warn": LevelWarn, "warning": LevelWarn, "error": LevelError, "": LevelInfo, "other": LevelInfo}
	for in, want := range cases {
		if got := ParseLevel(in); got != want {
			t.Errorf("ParseLevel(%q)=%v，期望 %v", in, got, want)
		}
	}
	if LevelDebug.String() != "DEBUG" || LevelInfo.String() != "INFO" || LevelWarn.String() != "WARN" || LevelError.String() != "ERROR" {
		t.Error("LogLevel.String 异常")
	}
	if formatLogValue("plain") != "plain" || formatLogValue("a b") != `"a b"` || formatLogValue("") != `""` || formatLogValue(3) != "3" {
		t.Error("formatLogValue 异常")
	}
	// nil logger 安全
	var nilLogger *Logger
	nilLogger.Info("x")
	nilLogger.SetPrefix("p")
	nilLogger.SetConsole(true)
	if err := nilLogger.Close(); err != nil {
		t.Errorf("nil Close: %v", err)
	}
	if (&Logger{}).With("a", 1) == nil {
		t.Error("With 返回 nil")
	}
	// 全局日志器
	old := Log()
	defer SetLogger(old)
	custom := NewLogger(LogConfig{Level: "error"}, "")
	SetLogger(custom)
	if Log() != custom {
		t.Error("SetLogger 未生效")
	}
	SetLogger(nil)
	if Log() != custom {
		t.Error("SetLogger(nil) 不应修改全局日志器")
	}
}
