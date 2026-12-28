package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type httpStatusError struct {
	Status int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("插件更新源返回 HTTP %d", e.Status)
}

func validateHTTPSURL(raw string, allowQuery bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 4096 || strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", errors.New("URL 无效")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("只允许无用户信息和片段的 HTTPS URL")
	}
	if !allowQuery && u.RawQuery != "" {
		return "", errors.New("URL 不允许包含查询参数")
	}
	return u.String(), nil
}

func (m *Manager) cachedHTTP(ctx context.Context, key, rawURL string, allowQuery bool, headers map[string]string, maxBytes int64) ([]byte, error) {
	target, err := validateHTTPSURL(rawURL, allowQuery)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = 4 << 20
	}
	cache := m.readHTTPCache(key)
	if cache.URL != target {
		cache = updateCacheEntry{}
	}
	reqHeaders := map[string]string{"Accept": "application/json", "User-Agent": "mterm-plugin-host/1"}
	for k, v := range headers {
		reqHeaders[k] = v
	}
	if cache.ETag != "" {
		reqHeaders["If-None-Match"] = cache.ETag
	}
	if cache.LastModified != "" {
		reqHeaders["If-Modified-Since"] = cache.LastModified
	}
	body, resp, err := m.doHTTPS(ctx, http.MethodGet, target, reqHeaders, maxBytes)
	if err != nil {
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && statusErr.Status == http.StatusNotModified && cache.Body != "" {
			decoded, decodeErr := base64.StdEncoding.DecodeString(cache.Body)
			if decodeErr == nil && len(decoded) > 0 && int64(len(decoded)) <= maxBytes {
				return decoded, nil
			}
		}
		return nil, err
	}
	if resp.StatusCode == http.StatusNotModified && cache.Body != "" {
		decoded, decodeErr := base64.StdEncoding.DecodeString(cache.Body)
		if decodeErr == nil && len(decoded) > 0 && int64(len(decoded)) <= maxBytes {
			return decoded, nil
		}
		return nil, errors.New("插件更新源返回 304 但本地缓存不可用")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{Status: resp.StatusCode}
	}
	updated := updateCacheEntry{
		URL: target, ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"),
		Body: base64.StdEncoding.EncodeToString(body), FetchedAt: m.now(),
	}
	m.writeHTTPCache(key, updated)
	return body, nil
}

func (m *Manager) doHTTPS(ctx context.Context, method, target string, headers map[string]string, maxBytes int64) ([]byte, *http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, target, nil)
		if err != nil {
			return nil, nil, errors.New("创建插件网络请求失败")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if req.Header.Get("User-Agent") == "" {
			req.Header.Set("User-Agent", "mterm-plugin-host/1")
		}
		resp, err := m.config.HTTPClient.Do(req)
		if err != nil {
			lastErr = err
			if !retryableNetError(err) || attempt == 2 {
				return nil, nil, errors.New("插件网络请求失败")
			}
			if !sleepContext(ctx, m.config.UpdateRetryBase<<attempt) {
				return nil, nil, ctx.Err()
			}
			continue
		}
		if resp.StatusCode == http.StatusNotModified {
			_ = resp.Body.Close()
			return nil, resp, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = &httpStatusError{Status: resp.StatusCode}
			retryDelay := retryAfterDelay(resp, m.config.UpdateRetryBase<<attempt)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
			_ = resp.Body.Close()
			if attempt == 2 {
				return nil, nil, lastErr
			}
			if !sleepContext(ctx, retryDelay) {
				return nil, nil, ctx.Err()
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
			_ = resp.Body.Close()
			return nil, nil, &httpStatusError{Status: resp.StatusCode}
		}
		if resp.ContentLength > maxBytes && resp.ContentLength > 0 {
			_ = resp.Body.Close()
			return nil, nil, errors.New("插件响应超过大小上限")
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if retryableNetError(readErr) && attempt < 2 {
				lastErr = readErr
				if !sleepContext(ctx, m.config.UpdateRetryBase<<attempt) {
					return nil, nil, ctx.Err()
				}
				continue
			}
			return nil, nil, errors.New("读取插件网络响应失败")
		}
		if int64(len(body)) > maxBytes {
			return nil, nil, errors.New("插件响应超过大小上限")
		}
		return body, resp, nil
	}
	return nil, nil, lastErr
}

func retryableNetError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "timeout") || strings.Contains(lower, "temporary") || strings.Contains(lower, "connection reset") || strings.Contains(lower, "eof")
}

func retryAfterDelay(resp *http.Response, fallback time.Duration) time.Duration {
	if resp == nil {
		return fallback
	}
	raw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if raw == "" {
		return fallback
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 0 {
		return fallback
	}
	if seconds > 2 {
		seconds = 2
	}
	return time.Duration(seconds) * time.Second
}

func sleepContext(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (m *Manager) httpCachePath(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(m.repoRoot(), "cache", "http-"+hex.EncodeToString(sum[:])+".json")
}

func (m *Manager) readHTTPCache(key string) updateCacheEntry {
	raw, err := os.ReadFile(m.httpCachePath(key))
	if err != nil || len(raw) > 16<<20 {
		return updateCacheEntry{}
	}
	var entry updateCacheEntry
	if json.Unmarshal(raw, &entry) != nil || len(entry.Body) > 12<<20 {
		return updateCacheEntry{}
	}
	if !entry.FetchedAt.IsZero() && m.now().Sub(entry.FetchedAt) > 30*24*time.Hour {
		return updateCacheEntry{}
	}
	return entry
}

func (m *Manager) writeHTTPCache(key string, entry updateCacheEntry) {
	raw, err := json.Marshal(entry)
	if err != nil || len(raw) > 16<<20 {
		return
	}
	path := m.httpCachePath(key)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func (m *Manager) downloadFile(ctx context.Context, rawURL string, dst string, expectedSize int64, progress func(int64, int64)) error {
	return m.downloadFileWithHeaders(ctx, rawURL, dst, expectedSize, nil, progress)
}

func (m *Manager) downloadFileWithHeaders(ctx context.Context, rawURL string, dst string, expectedSize int64, headers map[string]string, progress func(int64, int64)) error {
	target, err := validateHTTPSURL(rawURL, true)
	if err != nil {
		return err
	}
	if expectedSize <= 0 || expectedSize > maxPackageBytes {
		return errors.New("下载大小无效")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return errors.New("创建下载请求失败")
		}
		req.Header.Set("User-Agent", "mterm-plugin-host/1")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := m.config.HTTPClient.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !retryableNetError(err) || attempt == 2 {
				return errors.New("插件下载失败")
			}
			if !sleepContext(ctx, m.config.UpdateRetryBase<<attempt) {
				return ctx.Err()
			}
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = &httpStatusError{Status: resp.StatusCode}
			retryDelay := retryAfterDelay(resp, m.config.UpdateRetryBase<<attempt)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
			_ = resp.Body.Close()
			if attempt == 2 {
				return lastErr
			}
			if !sleepContext(ctx, retryDelay) {
				return ctx.Err()
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return &httpStatusError{Status: resp.StatusCode}
		}
		if resp.ContentLength > 0 && resp.ContentLength != expectedSize {
			_ = resp.Body.Close()
			return errors.New("插件下载大小与候选不一致")
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			_ = resp.Body.Close()
			return err
		}
		written, copyErr := copyWithProgress(f, resp.Body, expectedSize, progress)
		closeErr := f.Close()
		_ = resp.Body.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(dst)
			if copyErr != nil && retryableDownloadError(copyErr) && attempt < 2 && ctx.Err() == nil {
				lastErr = copyErr
				if !sleepContext(ctx, m.config.UpdateRetryBase<<attempt) {
					return ctx.Err()
				}
				continue
			}
			if copyErr != nil {
				return copyErr
			}
			return closeErr
		}
		if written != expectedSize {
			_ = os.Remove(dst)
			lastErr = errors.New("插件下载内容不完整")
			if attempt < 2 {
				if !sleepContext(ctx, m.config.UpdateRetryBase<<attempt) {
					return ctx.Err()
				}
				continue
			}
			return errors.New("插件下载大小与候选不一致")
		}
		return nil
	}
	return lastErr
}

type sourceReadError struct{ err error }

func (e *sourceReadError) Error() string { return "读取插件下载响应失败" }
func (e *sourceReadError) Unwrap() error { return e.err }

func retryableDownloadError(err error) bool {
	var readErr *sourceReadError
	return errors.As(err, &readErr) && retryableNetError(readErr.err)
}

func copyWithProgress(dst io.Writer, src io.Reader, total int64, progress func(int64, int64)) (int64, error) {
	buf := make([]byte, 32<<10)
	var written int64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if written+int64(n) > total {
				return written, errors.New("插件下载超过候选大小")
			}
			m, writeErr := dst.Write(buf[:n])
			written += int64(m)
			if writeErr != nil {
				return written, writeErr
			}
			if m != n {
				return written, io.ErrShortWrite
			}
			if progress != nil {
				progress(written, total)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return written, &sourceReadError{err: err}
		}
	}
	return written, nil
}
