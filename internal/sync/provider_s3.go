package sync

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type S3Provider struct{ *objectProvider }

var _ RemoteProvider = (*S3Provider)(nil)

type s3Objects struct {
	base   *url.URL
	prefix string
	cfg    S3Config
	client *http.Client
}

// NewS3Provider accepts an AWS/S3-compatible endpoint supporting conditional
// PutObject. Use PathStyle for local MinIO and Region "auto" for Cloudflare R2.
func NewS3Provider(cfg S3Config, deviceID string, client *http.Client) (*S3Provider, error) {
	if !safeSegment(cfg.Bucket) || strings.ContainsAny(cfg.Bucket, ":?#@ %") ||
		cfg.AccessKeyID == "" || cfg.SecretKey == "" {
		return nil, errors.New("sync: S3 的桶名或访问凭据缺失或无效")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = "https://s3." + cfg.Region + ".amazonaws.com"
	}
	base, err := parseEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	prefix, err := objectPrefix(cfg.Prefix)
	if err != nil {
		return nil, err
	}
	if cfg.PathStyle {
		u := atPath(base, cfg.Bucket)
		base = &u
	} else {
		if strings.Contains(base.Hostname(), ":") {
			return nil, errors.New("sync: IPv6 S3 地址请使用路径式访问")
		}
		base.Host = cfg.Bucket + "." + base.Host
	}
	return &S3Provider{&objectProvider{objects: &s3Objects{base, prefix, cfg, remoteClient(client, false)}, deviceID: deviceID}}, nil
}

func (s *s3Objects) request(ctx context.Context, method, key string, body []byte, etag string) (*http.Response, error) {
	u := atPath(s.base, strings.TrimLeft(s.prefix+"/"+key, "/"))
	// S3 does not normalize object paths. Sign and send exactly the same
	// byte-wise RFC3986 encoding, preserving separators and escaping '+'.
	u.RawPath = awsURIEncode(u.Path, true)
	const op = "S3"
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, transportError(ctx, op, err)
	}
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/json")
		objectCondition(req, etag)
	}
	signV4(req, s.cfg, body, time.Now())
	res, err := s.client.Do(req)
	if err != nil {
		return nil, transportError(ctx, op, err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if method == http.MethodPut && (res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusNotImplemented) {
			// Some S3-compatible services (including native OSS) reject
			// conditional PutObject. Preserve the CAS guarantee instead of
			// retrying with an unconditional overwrite.
			var detail struct {
				Code string `xml:"Code"`
			}
			if res.StatusCode == http.StatusNotImplemented ||
				(xml.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&detail) == nil && detail.Code == "NotImplemented") {
				res.Body.Close()
				return nil, ErrConditionalPUT
			}
		}
		res.Body.Close()
		return nil, &HTTPError{StatusCode: res.StatusCode, operation: op}
	}
	return res, nil
}

func (s *s3Objects) get(ctx context.Context, key string) ([]byte, string, error) {
	res, err := s.request(ctx, http.MethodGet, key, nil, "")
	if err != nil {
		return nil, "", err
	}
	data, err := readBody(ctx, res, "S3 下载", int64(objectLimit(key)))
	return data, res.Header.Get("ETag"), err
}

func (s *s3Objects) put(ctx context.Context, key string, data []byte, tag string) error {
	res, err := s.request(ctx, http.MethodPut, key, data, tag)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

func (s *s3Objects) delete(ctx context.Context, key string) error {
	res, err := s.request(ctx, http.MethodDelete, key, nil, "")
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

func awsURIEncode(s string, slash bool) string {
	const digits = "0123456789ABCDEF"
	var out strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '-', c == '.', c == '_', c == '~', slash && c == '/':
			out.WriteByte(c)
		default:
			out.WriteByte('%')
			out.WriteByte(digits[c>>4])
			out.WriteByte(digits[c&15])
		}
	}
	return out.String()
}

func canonicalQuery(values url.Values) string {
	var pairs []string
	for k, list := range values {
		name := awsURIEncode(k, false)
		for _, val := range list {
			pairs = append(pairs, name+"="+awsURIEncode(val, false))
		}
	}
	sort.Strings(pairs)
	return strings.Join(pairs, "&")
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func sigMAC(key []byte, value string) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(value))
	return h.Sum(nil)
}

func signV4(req *http.Request, cfg S3Config, body []byte, now time.Time) {
	const algorithm = "AWS4-HMAC-SHA256"
	now = now.UTC()
	date, timestamp := now.Format("20060102"), now.Format("20060102T150405Z")
	payload := sha256Hex(body)
	req.Header.Set("X-Amz-Date", timestamp)
	req.Header.Set("X-Amz-Content-Sha256", payload)
	if cfg.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", cfg.SessionToken)
	}

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	headers := map[string]string{"host": host}
	for name, values := range req.Header {
		key := strings.ToLower(name)
		if strings.HasPrefix(key, "x-amz-") || key == "range" || key == "content-type" ||
			key == "if-match" || key == "if-none-match" {
			trimmed := make([]string, 0, len(values))
			for _, v := range values {
				trimmed = append(trimmed, strings.Join(strings.Fields(v), " "))
			}
			headers[key] = strings.Join(trimmed, ",")
		}
	}
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	var fields strings.Builder
	for _, name := range names {
		fields.WriteString(name + ":" + headers[name] + "\n")
	}
	signed := strings.Join(names, ";")
	path := awsURIEncode(req.URL.Path, true)
	if path == "" {
		path = "/"
	}
	canonical := strings.Join([]string{req.Method, path, canonicalQuery(req.URL.Query()), fields.String(), signed, payload}, "\n")
	scope := date + "/" + cfg.Region + "/s3/aws4_request"
	toSign := strings.Join([]string{algorithm, timestamp, scope, sha256Hex([]byte(canonical))}, "\n")
	rootKey := []byte("AWS4" + cfg.SecretKey)
	dateKey := sigMAC(rootKey, date)
	regionKey := sigMAC(dateKey, cfg.Region)
	serviceKey := sigMAC(regionKey, "s3")
	signKey := sigMAC(serviceKey, "aws4_request")
	signature := hex.EncodeToString(sigMAC(signKey, toSign))
	clear(rootKey)
	clear(dateKey)
	clear(regionKey)
	clear(serviceKey)
	clear(signKey)
	req.Header.Set("Authorization", algorithm+" Credential="+cfg.AccessKeyID+"/"+scope+
		",SignedHeaders="+signed+",Signature="+signature)
}
