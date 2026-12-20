package i18n

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

const i18nYAML = `
i18n:
  default_locale: zh-CN
  supported_locales: [zh-CN, en, ja]
  messages:
    zh-CN:
      greeting: 你好
      only_default: 仅默认
      fmt_key: "你好 %s"
    en:
      greeting: Hello
      fmt_key: "Hello %s"
`

func TestI18nNegotiationCatalogAndTranslate(t *testing.T) {
	app := plugintest.Build(t, i18nYAML, plugintest.Option{
		Routes: func(r *webman.Router) {
			r.GET("/api/whoami", func(c *webman.Context) error {
				return c.String(http.StatusOK, Translate(c, "greeting")+"|"+Translate(c, "fmt_key", "bob")+"|"+Translate(c, "missing.key"))
			})
		},
		Files: map[string]string{
			"lang/ja.json": `{"greeting":"こんにちは","only_default":"既定"}`,
		},
	})

	// 1. 语言列表
	rec := plugintest.Do(app, http.MethodGet, "/api/i18n/locales", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"default":"zh-CN"`) || !strings.Contains(rec.Body.String(), `"ja"`) {
		t.Fatalf("locales 响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 2. 消息目录：en 缺 only_default 时回退默认语言
	rec = plugintest.Do(app, http.MethodGet, "/api/i18n/messages/en", nil, nil)
	body := rec.Body.String()
	for _, want := range []string{`"greeting":"Hello"`, `"only_default":"仅默认"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("en 语言包缺少 %s: %s", want, body)
		}
	}
	// ja 来自 lang/ja.json 文件
	rec = plugintest.Do(app, http.MethodGet, "/api/i18n/messages/ja", nil, nil)
	if !strings.Contains(rec.Body.String(), "こんにちは") || !strings.Contains(rec.Body.String(), `"only_default":"既定"`) {
		t.Fatalf("ja 语言包异常: %s", rec.Body.String())
	}
	// 不支持的语言 → 404
	rec = plugintest.Do(app, http.MethodGet, "/api/i18n/messages/fr", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不支持语言应 404: %d", rec.Code)
	}
	// 前缀解析：en-US → en
	rec = plugintest.Do(app, http.MethodGet, "/api/i18n/messages/en-US", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"locale":"en"`) {
		t.Fatalf("en-US 应解析为 en: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Accept-Language 协商（按 q 值）
	rec = plugintest.Do(app, http.MethodGet, "/api/whoami", nil, map[string]string{"Accept-Language": "fr;q=1, en;q=0.8, zh;q=0.5"})
	if rec.Body.String() != "Hello|Hello bob|missing.key" {
		t.Fatalf("Accept-Language 协商异常: %q", rec.Body.String())
	}
	if rec.Header().Get("Content-Language") != "en" {
		t.Fatalf("Content-Language = %q", rec.Header().Get("Content-Language"))
	}

	// 4. Cookie 优先于 Accept-Language
	rec = plugintest.Do(app, http.MethodGet, "/api/whoami", nil, map[string]string{"Accept-Language": "en", "Cookie": "locale=ja"})
	if rec.Body.String() != "こんにちは|你好 bob|missing.key" {
		t.Fatalf("Cookie 协商异常: %q", rec.Body.String())
	}

	// 5. ?lang= 优先级最高，并种下 Cookie
	rec = plugintest.Do(app, http.MethodGet, "/api/i18n/translate?key=greeting&lang=en", nil, map[string]string{"Accept-Language": "zh-CN", "Cookie": "locale=ja"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"text":"Hello"`) || !strings.Contains(rec.Body.String(), `"locale":"en"`) {
		t.Fatalf("查询参数翻译异常: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Language") != "en" {
		t.Fatalf("Content-Language = %q", rec.Header().Get("Content-Language"))
	}
	if !strings.Contains(rec.Header().Get("Set-Cookie"), "locale=en") {
		t.Fatalf("?lang= 应写入 Cookie: %q", rec.Header().Get("Set-Cookie"))
	}

	// 6. 不支持的 lang 被忽略，回退默认语言；缺 key → 400
	rec = plugintest.Do(app, http.MethodGet, "/api/whoami?lang=xx", nil, nil)
	if rec.Body.String() != "你好|你好 bob|missing.key" || rec.Header().Get("Content-Language") != "zh-CN" {
		t.Fatalf("非法 lang 回退异常: %q %q", rec.Body.String(), rec.Header().Get("Content-Language"))
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/i18n/translate", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺少 key 应 400: %d", rec.Code)
	}

	// 7. Manager 运行期追加翻译
	mgr, err := webman.Resolve[*Manager]()
	if err != nil {
		t.Fatalf("Resolve[*Manager]: %v", err)
	}
	mgr.SetMessage("en", "dynamic", "Added later")
	rec = plugintest.Do(app, http.MethodGet, "/api/i18n/translate?key=dynamic&lang=en", nil, nil)
	var payload struct {
		Data struct {
			Text string `json:"text"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Data.Text != "Added later" {
		t.Fatalf("动态翻译未生效: %s", rec.Body.String())
	}
}
