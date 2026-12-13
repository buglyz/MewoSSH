package sync

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

type WebDAVProvider struct{ *objectProvider }

var _ RemoteProvider = (*WebDAVProvider)(nil)

type webDAVObjects struct {
	base   *url.URL
	prefix string
	cfg    WebDAVConfig
	client *http.Client
	dirs   sync.Map // collections already created or confirmed by MKCOL
}

func NewWebDAVProvider(cfg WebDAVConfig, deviceID string, client *http.Client) (*WebDAVProvider, error) {
	u, err := parseEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	prefix, err := objectPrefix(cfg.Prefix)
	if err != nil {
		return nil, err
	}
	store := &webDAVObjects{base: u, prefix: prefix, cfg: cfg, client: remoteClient(client, false)}
	return &WebDAVProvider{&objectProvider{objects: store, deviceID: deviceID}}, nil
}

func (w *webDAVObjects) path(key string) string {
	return strings.TrimLeft(w.prefix+"/"+key, "/")
}

func (w *webDAVObjects) request(ctx context.Context, method, path string, body []byte, etag string) (*http.Response, error) {
	const op = "WebDAV"
	u := atPath(w.base, path)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, transportError(ctx, op, err)
	}
	if w.cfg.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+w.cfg.BearerToken)
	} else if w.cfg.Username != "" || w.cfg.Password != "" {
		req.SetBasicAuth(w.cfg.Username, w.cfg.Password)
	}
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/json")
		objectCondition(req, etag)
	}
	res, err := w.client.Do(req)
	if err != nil {
		return nil, transportError(ctx, op, err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		return nil, &HTTPError{StatusCode: res.StatusCode, operation: op}
	}
	return res, nil
}

func (w *webDAVObjects) ensureCollections(ctx context.Context, path string) error {
	for start := 0; start < len(path); {
		next := strings.IndexByte(path[start:], '/')
		if next < 0 {
			break
		}
		start += next + 1
		dir := path[:start]
		if _, ok := w.dirs.Load(dir); ok {
			continue
		}
		res, err := w.request(ctx, "MKCOL", dir, nil, "")
		var status *HTTPError
		switch {
		case err == nil:
			res.Body.Close()
		case errors.As(err, &status) && status.StatusCode == http.StatusMethodNotAllowed:
			// RFC 4918: MKCOL on an already mapped URL returns 405.
		default:
			return err
		}
		w.dirs.Store(dir, true)
	}
	return nil
}

func (w *webDAVObjects) get(ctx context.Context, key string) ([]byte, string, error) {
	res, err := w.request(ctx, http.MethodGet, w.path(key), nil, "")
	if err != nil {
		return nil, "", err
	}
	data, err := readBody(ctx, res, "WebDAV 下载", int64(objectLimit(key)))
	return data, res.Header.Get("ETag"), err
}

func (w *webDAVObjects) put(ctx context.Context, key string, data []byte, tag string) error {
	path := w.path(key)
	if err := w.ensureCollections(ctx, path); err != nil {
		return err
	}
	res, err := w.request(ctx, http.MethodPut, path, data, tag)
	if err != nil {
		var status *HTTPError
		if errors.As(err, &status) && status.StatusCode == http.StatusConflict {
			// A collection may have been deleted since the last write.
			w.dirs.Clear()
		}
		return err
	}
	res.Body.Close()
	return nil
}

func (w *webDAVObjects) delete(ctx context.Context, key string) error {
	res, err := w.request(ctx, http.MethodDelete, w.path(key), nil, "")
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}
