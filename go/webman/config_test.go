package webman

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExpandEnv(t *testing.T) {
	t.Setenv("WEBMANGO_TEST_ENV", "from-env")
	cases := []struct{ in, want string }{
		{"${WEBMANGO_TEST_ENV}", "from-env"},
		{"prefix-${WEBMANGO_TEST_ENV}-suffix", "prefix-from-env-suffix"},
		{"${WEBMANGO_TEST_MISSING:fallback}", "fallback"},
		{"${WEBMANGO_TEST_ENV:fallback}", "from-env"},
		{"${WEBMANGO_TEST_MISSING:}", ""},
		{"${WEBMANGO_TEST_MISSING}", ""},
		{"no placeholders", "no placeholders"},
		{"$WEBMANGO_TEST_ENV", "$WEBMANGO_TEST_ENV"},
	}
	for _, tc := range cases {
		if got := expandEnv(tc.in); got != tc.want {
			t.Errorf("expandEnv(%q)=%q，期望 %q", tc.in, got, tc.want)
		}
	}
}

func TestConfigLoadAndGetters(t *testing.T) {
	t.Setenv("WEBMANGO_TEST_DSN", "mysql://env")
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "server.yaml"), `
listen: http://127.0.0.1:9000
count: 3
ratio: 1.5
debug: true
str_bool: "false"
str_int: "42"
timeout: 15
short: 250ms
tags: [a, b, "3"]
dsn: ${WEBMANGO_TEST_DSN}
empty_env: "${WEBMANGO_TEST_NOPE:}"
nested:
  a:
    b: deep
`)
	writeTestFile(t, filepath.Join(dir, "extra.json"), `{"name":"json","nums":[1,2,3],"flag":true}`)
	writeTestFile(t, filepath.Join(dir, "ignore.txt"), `not a config`)

	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Dir() != dir {
		t.Errorf("Dir()=%q", cfg.Dir())
	}
	if got := cfg.String("server.listen", "def"); got != "http://127.0.0.1:9000" {
		t.Errorf("listen=%q", got)
	}
	if got := cfg.String("server.missing", "def"); got != "def" {
		t.Errorf("missing string=%q", got)
	}
	if got := cfg.String("server.count", "def"); got != "3" {
		t.Errorf("String 读取数字=%q", got)
	}
	if got := cfg.Int("server.count", 9); got != 3 {
		t.Errorf("count=%d", got)
	}
	if got := cfg.Int("server.str_int", 9); got != 42 {
		t.Errorf("str_int=%d", got)
	}
	if got := cfg.Int("server.ratio", 0); got != 1 {
		t.Errorf("ratio 转 int=%d", got)
	}
	if got := cfg.Int("server.listen", 9); got != 9 {
		t.Errorf("非法 int 应返回默认值，得到 %d", got)
	}
	if got := cfg.Float("server.ratio", 0); got != 1.5 {
		t.Errorf("ratio=%v", got)
	}
	if got := cfg.Bool("server.debug", false); !got {
		t.Error("debug 应为 true")
	}
	if got := cfg.Bool("server.str_bool", true); got {
		t.Error("str_bool 应为 false")
	}
	if got := cfg.Duration("server.timeout", 0); got != 15*time.Second {
		t.Errorf("timeout=%v", got)
	}
	if got := cfg.Duration("server.short", 0); got != 250*time.Millisecond {
		t.Errorf("short=%v", got)
	}
	if got := cfg.Duration("server.missing", time.Minute); got != time.Minute {
		t.Errorf("默认 duration=%v", got)
	}
	if tags := cfg.Strings("server.tags"); len(tags) != 3 || tags[0] != "a" || tags[2] != "3" {
		t.Errorf("tags=%v", tags)
	}
	if single := cfg.Strings("server.listen"); len(single) != 1 || single[0] != "http://127.0.0.1:9000" {
		t.Errorf("Strings 读取单字符串=%v", single)
	}
	if cfg.Strings("server.missing") != nil {
		t.Error("缺失列表应返回 nil")
	}
	if got := cfg.String("server.dsn", ""); got != "mysql://env" {
		t.Errorf("环境变量展开失败: %q", got)
	}
	if got := cfg.String("server.empty_env", "x"); got != "" {
		t.Errorf("空默认值环境变量展开失败: %q", got)
	}
	if got := cfg.String("server.nope", "x"); got != "x" {
		t.Errorf("缺失字符串应返回默认值: %q", got)
	}
	if got := cfg.String("server.nested.a.b", ""); got != "deep" {
		t.Errorf("深层路径读取失败: %q", got)
	}
	if !cfg.Has("server.nested.a") || cfg.Has("server.nested.x") {
		t.Error("Has 行为异常")
	}
	if cfg.Has("ignore") {
		t.Error("非 yaml/json 文件不应被加载")
	}
	// JSON 文件
	if got := cfg.String("extra.name", ""); got != "json" {
		t.Errorf("JSON 配置读取失败: %q", got)
	}
	if got := cfg.Bool("extra.flag", false); !got {
		t.Errorf("JSON 布尔读取失败: %v", got)
	}
	if nums := cfg.Strings("extra.nums"); len(nums) != 3 || nums[1] != "2" {
		t.Errorf("JSON 数组=%v", nums)
	}
	// Map / Section
	if m := cfg.Section("extra"); m == nil || m["name"] != "json" {
		t.Errorf("Section(extra)=%v", m)
	}
	if m := cfg.Map("server.missing"); m != nil {
		t.Errorf("缺失 Map 应为 nil: %v", m)
	}
	// 解构
	var sc struct {
		Listen string   `json:"listen"`
		Count  int      `json:"count"`
		Tags   []string `json:"tags"`
	}
	if err := cfg.Unmarshal("server", &sc); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if sc.Listen != "http://127.0.0.1:9000" || sc.Count != 3 || len(sc.Tags) != 3 {
		t.Errorf("Unmarshal 结果异常: %+v", sc)
	}
	if err := cfg.Unmarshal("server.missing", &sc); err == nil {
		t.Error("不存在的配置项 Unmarshal 应报错")
	}

	// Reload：磁盘变化后重新读取
	writeTestFile(t, filepath.Join(dir, "server.yaml"), "listen: http://127.0.0.1:9001\ncount: 7\n")
	if err := cfg.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := cfg.Int("server.count", 0); got != 7 {
		t.Errorf("Reload 后 count=%d", got)
	}
	if got := cfg.String("server.listen", ""); got != "http://127.0.0.1:9001" {
		t.Errorf("Reload 后 listen=%q", got)
	}
}

func TestConfigNilSafeAndErrors(t *testing.T) {
	var nilCfg *Config
	if nilCfg.Dir() != "" || nilCfg.Has("a") || nilCfg.String("a", "d") != "d" ||
		nilCfg.Int("a", 1) != 1 || nilCfg.Float("a", 1.5) != 1.5 || nilCfg.Bool("a", true) != true ||
		nilCfg.Strings("a") != nil || nilCfg.Map("a") != nil || nilCfg.Section("a") != nil {
		t.Error("nil Config 的方法应安全返回默认值")
	}
	if _, ok := nilCfg.Get("a"); ok {
		t.Error("nil Config Get 应返回 false")
	}

	if _, err := LoadConfig(filepath.Join(t.TempDir(), "not-exist")); err == nil {
		t.Error("不存在的配置目录应报错")
	}
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "bad.yaml"), "a: [1, 2\n")
	if _, err := LoadConfig(dir); err == nil {
		t.Error("非法 YAML 应报错")
	}
	dir2 := t.TempDir()
	writeTestFile(t, filepath.Join(dir2, "bad.json"), "{bad")
	if _, err := LoadConfig(dir2); err == nil {
		t.Error("非法 JSON 应报错")
	}
}

func TestConfigSetAndCfg(t *testing.T) {
	old := Cfg()
	defer SetConfig(old)
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "app.yaml"), "name: demo\n")
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	SetConfig(cfg)
	if Cfg() != cfg || Cfg().String("app.name", "") != "demo" {
		t.Error("SetConfig/Cfg 未生效")
	}
}

func TestConfigNormalizeMap(t *testing.T) {
	// yaml.v3 可能产生 map[string]any 或 map[any]any，统一归一化
	in := map[any]any{"a": map[any]any{"b": 1}, "list": []any{map[any]any{"k": "v"}}}
	out, ok := normalizeMap(in).(map[string]any)
	if !ok {
		t.Fatalf("normalizeMap 返回 %T", normalizeMap(in))
	}
	if nested, ok := out["a"].(map[string]any); !ok || nested["b"] != 1 {
		t.Errorf("嵌套 map 未归一化: %#v", out["a"])
	}
	if list, ok := out["list"].([]any); !ok || list[0].(map[string]any)["k"] != "v" {
		t.Errorf("列表内 map 未归一化: %#v", out["list"])
	}
}

func TestReadConfigFileMissing(t *testing.T) {
	// 确认测试工具在文件缺失时的行为（os.Stat 错误是 IsNotExist）
	if _, err := os.Stat(filepath.Join(t.TempDir(), "nope")); !os.IsNotExist(err) {
		t.Errorf("期望 IsNotExist，实际 %v", err)
	}
}
