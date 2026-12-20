package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/momochong0/webmango/go/example/blog/plugin/internal/plugintest"
	"github.com/momochong0/webmango/go/webman"
)

func uploadFile(t *testing.T, app *webman.App, token, key, filename string, content []byte, withToken bool) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if key != "" {
		_ = w.WriteField("key", key)
	}
	_ = w.Close()
	headers := map[string]string{"Content-Type": w.FormDataContentType()}
	if withToken {
		headers["X-Admin-Token"] = token
	}
	return plugintest.Do(app, http.MethodPost, "/api/storage/upload", &buf, headers)
}

type uploadResp struct {
	Data struct {
		Key         string `json:"key"`
		URL         string `json:"url"`
		Size        int    `json:"size"`
		SHA256      string `json:"sha256"`
		ContentType string `json:"content_type"`
		Driver      string `json:"driver"`
	} `json:"data"`
}

func decodeUpload(t *testing.T, rec *httptest.ResponseRecorder) uploadResp {
	t.Helper()
	var out uploadResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("解析上传响应失败: %v (%s)", err, rec.Body.String())
	}
	return out
}

func TestStorageLocalUploadServeListDelete(t *testing.T) {
	app := plugintest.Build(t, `
storage:
  driver: local
  admin_token: storage-secret
  max_bytes: 100
  allowed_extensions: [.txt, .json, .png]
  local:
    dir: storage
    public_base_url: /storage
`)
	admin := map[string]string{"X-Admin-Token": "storage-secret"}

	// 鉴权
	if rec := uploadFile(t, app, "", "", "a.txt", []byte("x"), false); rec.Code != http.StatusForbidden {
		t.Fatalf("上传无 token 应 403: %d", rec.Code)
	}

	// 上传 + 自动生成 key
	content := []byte("hello storage")
	rec := uploadFile(t, app, "storage-secret", "", "hello.txt", content, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("上传失败: %d %s", rec.Code, rec.Body.String())
	}
	up := decodeUpload(t, rec)
	keyPattern := regexp.MustCompile(`^uploads/\d{6}/\d{8}-\d{6}-[0-9a-f]{8}\.txt$`)
	if !keyPattern.MatchString(up.Data.Key) {
		t.Fatalf("自动生成的 key 异常: %q", up.Data.Key)
	}
	sum := sha256.Sum256(content)
	if up.Data.Size != len(content) || up.Data.SHA256 != hex.EncodeToString(sum[:]) || up.Data.Driver != "local" {
		t.Fatalf("上传响应异常: %+v", up.Data)
	}
	if !strings.HasPrefix(up.Data.ContentType, "text/plain") {
		t.Fatalf("Content-Type 应嗅探为 text/plain: %q", up.Data.ContentType)
	}
	if up.Data.URL != "/storage/"+up.Data.Key {
		t.Fatalf("访问 URL 异常: %q", up.Data.URL)
	}
	// 读取
	rec = plugintest.Do(app, http.MethodGet, up.Data.URL, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello storage" {
		t.Fatalf("读取上传文件失败: %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Storage-Driver") != "local" || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("读取响应头异常: %v", rec.Header())
	}

	// 指定 key（含中文与空格）
	rec = uploadFile(t, app, "storage-secret", "docs/指南 1.txt", "x.txt", []byte("中文内容"), true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("自定义 key 上传失败: %d %s", rec.Code, rec.Body.String())
	}
	up2 := decodeUpload(t, rec)
	if up2.Data.Key != "docs/指南 1.txt" || up2.Data.URL != "/storage/docs/%E6%8C%87%E5%8D%97%201.txt" {
		t.Fatalf("中文 key/URL 异常: %+v", up2.Data)
	}
	rec = plugintest.Do(app, http.MethodGet, up2.Data.URL, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "中文内容" {
		t.Fatalf("中文 key 读取失败: %d %q", rec.Code, rec.Body.String())
	}

	// 扩展名限制、大小限制、非法 key
	rec = uploadFile(t, app, "storage-secret", "", "evil.exe", []byte("x"), true)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不支持的文件类型") {
		t.Fatalf("扩展名限制未生效: %d %s", rec.Code, rec.Body.String())
	}
	rec = uploadFile(t, app, "storage-secret", "", "big.txt", bytes.Repeat([]byte("a"), 150), true)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("大小限制未生效: %d %s", rec.Code, rec.Body.String())
	}
	for _, badKey := range []string{"../../etc/passwd", "/", "a/../../b.txt"} {
		rec = uploadFile(t, app, "storage-secret", badKey, "a.txt", []byte("x"), true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("非法 key %q 应 400: %d %s", badKey, rec.Code, rec.Body.String())
		}
	}

	// 列表：前缀过滤与鉴权
	rec = plugintest.Do(app, http.MethodGet, "/api/storage/files", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("列表无 token 应 403: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/storage/files?prefix=docs/", nil, admin)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) || !strings.Contains(rec.Body.String(), "docs/指南 1.txt") {
		t.Fatalf("列表过滤异常: %d %s", rec.Code, rec.Body.String())
	}
	rec = plugintest.Do(app, http.MethodGet, "/api/storage/files?prefix=nothing", nil, admin)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":0`) || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("空前缀列表应返回空数组: %s", rec.Body.String())
	}

	// 删除
	rec = plugintest.Do(app, http.MethodDelete, "/api/storage/files/docs/%E6%8C%87%E5%8D%97%201.txt", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("删除无 token 应 403: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodDelete, "/api/storage/files/docs/%E6%8C%87%E5%8D%97%201.txt", nil, admin)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("删除失败: %d %s", rec.Code, rec.Body.String())
	}
	rec = plugintest.Do(app, http.MethodGet, up2.Data.URL, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("删除后读取应 404: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodDelete, "/api/storage/files/docs/%E6%8C%87%E5%8D%97%201.txt", nil, admin)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("重复删除应 404: %d", rec.Code)
	}
}

type fakeS3 struct {
	mu         sync.Mutex
	objects    map[string][]byte
	types      map[string]string
	lastAuth   string
	lastPath   string
	lastMethod string
	lastSHA    string
	lastCT     string
}

func newFakeS3(t *testing.T) (*fakeS3, *httptest.Server) {
	t.Helper()
	f := &fakeS3{objects: map[string][]byte{}, types: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/test-bucket/"
		key := strings.TrimPrefix(r.URL.Path, prefix)
		if !strings.HasPrefix(r.URL.Path, prefix) || key == "" {
			// ListObjectsV2
			if r.Method != http.MethodGet || r.URL.Query().Get("list-type") != "2" {
				http.Error(w, "unsupported bucket op", http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			f.lastAuth = r.Header.Get("Authorization")
			f.lastMethod = r.Method
			f.lastPath = r.URL.Path
			pre := r.URL.Query().Get("prefix")
			type content struct {
				Key          string `xml:"Key"`
				Size         int64  `xml:"Size"`
				LastModified string `xml:"LastModified"`
			}
			result := struct {
				XMLName     xml.Name  `xml:"ListBucketResult"`
				IsTruncated bool      `xml:"IsTruncated"`
				Contents    []content `xml:"Contents"`
			}{}
			for k, v := range f.objects {
				if strings.HasPrefix(k, pre) {
					result.Contents = append(result.Contents, content{Key: k, Size: int64(len(v)), LastModified: "2026-12-20T10:00:00Z"})
				}
			}
			w.Header().Set("Content-Type", "application/xml")
			_ = xml.NewEncoder(w).Encode(result)
			return
		}
		f.mu.Lock()
		f.lastAuth = r.Header.Get("Authorization")
		f.lastPath = r.URL.Path
		f.lastMethod = r.Method
		f.lastSHA = r.Header.Get("X-Amz-Content-Sha256")
		f.lastCT = r.Header.Get("Content-Type")
		f.mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.objects[key] = data
			f.types[key] = r.Header.Get("Content-Type")
			f.mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			f.mu.Lock()
			data, ok := f.objects[key]
			ct := f.types[key]
			f.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			if ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			_, _ = w.Write(data)
		case http.MethodDelete:
			f.mu.Lock()
			_, ok := f.objects[key]
			delete(f.objects, key)
			f.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func s3YAML(endpoint, publicBase string) string {
	return fmt.Sprintf(`
storage:
  driver: s3
  admin_token: storage-secret
  max_bytes: 1048576
  s3:
    endpoint: %s
    region: us-east-1
    bucket: test-bucket
    access_key: AKIDTEST
    secret_key: SECRETTEST
    path_style: true
    public_base_url: %q
`, endpoint, publicBase)
}

func TestStorageS3CompatibleDriver(t *testing.T) {
	fake, srv := newFakeS3(t)
	app := plugintest.Build(t, s3YAML(srv.URL, ""))
	admin := map[string]string{"X-Admin-Token": "storage-secret"}

	// 上传：走 S3 兼容协议
	content := []byte("s3 hello")
	rec := uploadFile(t, app, "storage-secret", "", "note.txt", content, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("s3 上传失败: %d %s", rec.Code, rec.Body.String())
	}
	up := decodeUpload(t, rec)
	if up.Data.Driver != "s3" || up.Data.URL != "/storage/"+up.Data.Key {
		t.Fatalf("s3 上传响应异常: %+v", up.Data)
	}
	sum := sha256.Sum256(content)
	fake.mu.Lock()
	if fake.lastMethod != http.MethodPut || !strings.HasPrefix(fake.lastPath, "/test-bucket/uploads/") {
		t.Fatalf("S3 PUT 请求异常: %s %s", fake.lastMethod, fake.lastPath)
	}
	if !strings.HasPrefix(fake.lastAuth, "AWS4-HMAC-SHA256 Credential=AKIDTEST/") ||
		!strings.Contains(fake.lastAuth, "/us-east-1/s3/aws4_request") ||
		!strings.Contains(fake.lastAuth, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") ||
		!strings.Contains(fake.lastAuth, "Signature=") {
		t.Fatalf("SigV4 Authorization 头异常: %q", fake.lastAuth)
	}
	if fake.lastSHA != hex.EncodeToString(sum[:]) {
		t.Fatalf("x-amz-content-sha256 异常: %q", fake.lastSHA)
	}
	if !strings.HasPrefix(fake.lastCT, "text/plain") {
		t.Fatalf("上传 Content-Type 异常: %q", fake.lastCT)
	}
	stored, ok := fake.objects[up.Data.Key]
	fake.mu.Unlock()
	if !ok || string(stored) != "s3 hello" {
		t.Fatalf("对象未写入 S3: %q", stored)
	}

	// 读取（代理模式）
	rec = plugintest.Do(app, http.MethodGet, up.Data.URL, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "s3 hello" || rec.Header().Get("X-Storage-Driver") != "s3" {
		t.Fatalf("s3 读取失败: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}

	// 列表（ListObjectsV2，带 prefix）
	rec = plugintest.Do(app, http.MethodGet, "/api/storage/files?prefix=uploads/", nil, admin)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) || !strings.Contains(rec.Body.String(), up.Data.Key) {
		t.Fatalf("s3 列表异常: %d %s", rec.Code, rec.Body.String())
	}
	fake.mu.Lock()
	if fake.lastMethod != http.MethodGet || fake.lastPath != "/test-bucket/" {
		t.Fatalf("ListObjectsV2 请求异常: %s %s", fake.lastMethod, fake.lastPath)
	}
	fake.mu.Unlock()

	// 删除与 404
	rec = plugintest.Do(app, http.MethodDelete, "/api/storage/files/"+up.Data.Key, nil, admin)
	if rec.Code != http.StatusOK {
		t.Fatalf("s3 删除失败: %d %s", rec.Code, rec.Body.String())
	}
	rec = plugintest.Do(app, http.MethodGet, up.Data.URL, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("s3 删除后读取应 404: %d", rec.Code)
	}
	rec = plugintest.Do(app, http.MethodDelete, "/api/storage/files/"+up.Data.Key, nil, admin)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("s3 重复删除应 404: %d", rec.Code)
	}

	// 配置 public_base_url 时 upload 直接返回 CDN 风格 URL
	cdn := plugintest.Build(t, s3YAML(srv.URL, "https://cdn.example.com/media"))
	rec = uploadFile(t, cdn, "storage-secret", "public/logo.txt", "logo.txt", []byte("logo"), true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("cdn 模式上传失败: %d %s", rec.Code, rec.Body.String())
	}
	if up := decodeUpload(t, rec); up.Data.URL != "https://cdn.example.com/media/public/logo.txt" {
		t.Fatalf("public_base_url 未生效: %q", up.Data.URL)
	}
}

func TestStorageS3ConfigValidation(t *testing.T) {
	if _, err := newS3Driver(map[string]any{"endpoint": "http://127.0.0.1:9000"}); err == nil || !strings.Contains(err.Error(), "s3 驱动需要配置") {
		t.Fatalf("缺少配置应报错: %v", err)
	}
	if _, err := newS3Driver(map[string]any{"endpoint": "://bad", "bucket": "b", "access_key": "a", "secret_key": "s"}); err == nil {
		t.Fatalf("非法 endpoint 应报错")
	}
}
