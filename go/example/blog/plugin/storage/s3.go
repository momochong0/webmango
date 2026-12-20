package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// S3Driver 实现 S3 兼容对象存储协议（AWS Signature V4）：适用于 AWS S3、阿里云 OSS、
// 腾讯云 COS、七牛 Kodo、MinIO 等支持 S3 兼容接口的服务。
type S3Driver struct {
	endpoint   *url.URL
	region     string
	bucket     string
	accessKey  string
	secretKey  string
	pathStyle  bool
	publicBase string
	client     *http.Client
}

func newS3Driver(cfg map[string]any) (*S3Driver, error) {
	endpoint := confString(cfg, "endpoint", "")
	bucket := confString(cfg, "bucket", "")
	accessKey := confString(cfg, "access_key", "")
	secretKey := confString(cfg, "secret_key", "")
	if endpoint == "" || bucket == "" || accessKey == "" || secretKey == "" {
		return nil, &configError{msg: "s3 驱动需要配置 endpoint、bucket、access_key、secret_key"}
	}
	u, err := url.Parse(strings.TrimRight(endpoint, "/"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, &configError{msg: "s3.endpoint 不是合法 URL"}
	}
	return &S3Driver{
		endpoint:   u,
		region:     confString(cfg, "region", "us-east-1"),
		bucket:     bucket,
		accessKey:  accessKey,
		secretKey:  secretKey,
		pathStyle:  confBool(cfg, "path_style", true),
		publicBase: strings.TrimRight(confString(cfg, "public_base_url", ""), "/"),
		client:     &http.Client{Timeout: 30 * time.Second},
	}, nil
}

// Name 返回驱动名。
func (d *S3Driver) Name() string { return "s3" }

func (d *S3Driver) buildURL(key string, query url.Values) string {
	u := *d.endpoint
	basePath := strings.TrimRight(u.Path, "/")
	if d.pathStyle {
		if key == "" {
			u.Path = basePath + "/" + d.bucket + "/"
		} else {
			u.Path = basePath + "/" + d.bucket + "/" + key
		}
	} else {
		u.Host = d.bucket + "." + u.Host
		if key == "" {
			u.Path = basePath + "/"
		} else {
			u.Path = basePath + "/" + key
		}
	}
	u.RawQuery = canonicalQueryString(query)
	return u.String()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func awsEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func canonicalQueryString(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, awsEscape(k)+"="+awsEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// signV4 给请求添加 AWS Signature Version 4 头（x-amz-date 与 Authorization）。
// 签名头：host;x-amz-content-sha256;x-amz-date。
func signV4(req *http.Request, payloadHash, accessKey, secretKey, region, service string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	dateStamp := now.UTC().Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := canonicalQueryString(req.URL.Query())
	canonicalHeaders := "host:" + req.URL.Host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := strings.Join([]string{
		req.Method, canonicalURI, canonicalQuery, canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")
	scope := dateStamp + "/" + region + "/" + service + "/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, scope, signedHeaders, signature))
}

func (d *S3Driver) do(ctx context.Context, method, key string, query url.Values, body []byte, contentType string) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.buildURL(key, query), reader)
	if err != nil {
		return nil, err
	}
	payloadHash := sha256Hex(body)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if body != nil && contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	signV4(req, payloadHash, d.accessKey, d.secretKey, d.region, "s3", time.Now().UTC())
	return d.client.Do(req)
}

func s3ResponseError(op string, resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	msg := strings.TrimSpace(string(raw))
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return fmt.Errorf("s3 %s status=%d body=%s", op, resp.StatusCode, msg)
}

// Put 上传对象。
func (d *S3Driver) Put(ctx context.Context, key string, data []byte, contentType string) error {
	resp, err := d.do(ctx, http.MethodPut, key, nil, data, contentType)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s3ResponseError("put", resp)
	}
	return nil
}

// Get 读取对象；404 映射为 os.ErrNotExist。
func (d *S3Driver) Get(ctx context.Context, key string) ([]byte, string, error) {
	resp, err := d.do(ctx, http.MethodGet, key, nil, nil, "")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", os.ErrNotExist
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", s3ResponseError("get", resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, "", err
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	return data, ct, nil
}

// Delete 删除对象（404 视为已删除）。
func (d *S3Driver) Delete(ctx context.Context, key string) error {
	resp, err := d.do(ctx, http.MethodDelete, key, nil, nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return os.ErrNotExist
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s3ResponseError("delete", resp)
	}
	return nil
}

type listBucketResult struct {
	XMLName  xml.Name `xml:"ListBucketResult"`
	Contents []struct {
		Key          string `xml:"Key"`
		Size         int64  `xml:"Size"`
		LastModified string `xml:"LastModified"`
	} `xml:"Contents"`
}

// List 通过 ListObjectsV2 列出对象（可按前缀过滤）。
func (d *S3Driver) List(ctx context.Context, prefix string) ([]Object, error) {
	q := url.Values{}
	q.Set("list-type", "2")
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	resp, err := d.do(ctx, http.MethodGet, "", q, nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return []Object{}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, s3ResponseError("list", resp)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	var result listBucketResult
	if err := xml.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("解析 S3 列表响应失败: %w", err)
	}
	out := make([]Object, 0, len(result.Contents))
	for _, c := range result.Contents {
		obj := Object{Key: c.Key, Size: c.Size}
		if t, err := time.Parse(time.RFC3339, c.LastModified); err == nil {
			obj.LastModified = t.UTC()
		}
		out = append(out, obj)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// PublicURL 返回 CDN/公共访问地址；未配置 public_base_url 时返回空串（走插件代理）。
func (d *S3Driver) PublicURL(key string) string {
	if d.publicBase == "" {
		return ""
	}
	return d.publicBase + "/" + escapeKeyPath(key)
}
