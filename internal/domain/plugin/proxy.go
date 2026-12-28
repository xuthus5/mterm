package plugin

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxProxyURLBytes = 2048

// NormalizeProxyURL validates an optional outbound proxy URL. An empty value
// means no explicit override, so callers fall back to their default proxy
// behavior. Error messages intentionally never include the input because proxy
// URLs may carry credentials.
func NormalizeProxyURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > MaxProxyURLBytes || !utf8.ValidString(raw) ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) ||
		strings.Contains(raw, "\\") {
		return "", errors.New("代理地址格式不正确")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Host == "" {
		return "", errors.New("代理地址格式不正确")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", errors.New("代理仅支持 http、https、socks5 或 socks5h 协议")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" ||
		(u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, "?#") {
		return "", errors.New("代理地址不能包含路径、查询参数或片段")
	}
	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("代理主机与端口无效")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", errors.New("代理端口必须在 1–65535 之间")
		}
	}
	u.Scheme = scheme
	u.Path = ""
	u.RawPath = ""
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String(), nil
}

// RedactProxyURL returns a display-safe proxy URL whose credentials are
// masked. Invalid or empty input returns an empty string.
func RedactProxyURL(raw string) string {
	normalized, err := NormalizeProxyURL(raw)
	if err != nil || normalized == "" {
		return ""
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return ""
	}
	if u.User == nil {
		return u.String()
	}
	username := u.User.Username()
	auth := "******"
	if username != "" {
		auth = url.User(username).String()
	}
	if _, hasPassword := u.User.Password(); hasPassword {
		auth += ":******"
	}
	return u.Scheme + "://" + auth + "@" + u.Host
}
