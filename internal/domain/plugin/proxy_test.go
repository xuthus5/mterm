package plugin

import (
	"strings"
	"testing"
)

func TestPluginProxyURLNormalization(t *testing.T) {
	valid := map[string]string{
		"":                                      "",
		"   ":                                   "",
		"http://127.0.0.1:7890":                 "http://127.0.0.1:7890",
		"  HTTPS://Proxy.Example.com:8443/  ":   "https://Proxy.Example.com:8443",
		"socks5://user:pass@[::1]:1080":         "socks5://user:pass@[::1]:1080",
		"socks5h://proxy.example.com":           "socks5h://proxy.example.com",
		"http://user:p%40ss@proxy.example.com/": "http://user:p%40ss@proxy.example.com",
	}
	for input, want := range valid {
		got, err := NormalizeProxyURL(input)
		if err != nil || got != want {
			t.Fatalf("NormalizeProxyURL(%q) = %q, %v; want %q", input, got, err, want)
		}
	}

	invalid := []string{
		"ftp://127.0.0.1:21",
		"127.0.0.1:7890",
		"http://",
		"http://:7890",
		"http://host:",
		"http://host:0",
		"http://host:65536",
		"http://host:bad",
		"http://host/path",
		"http://host?token=secret",
		"http://host#fragment",
		"http://user:secret@host/path",
		"http://user:secret@host?token=secret",
		"http://user:secret@host#secret",
		"http://user:secret@host:7890/a",
		"http://host:7890\r\nX-Injected: yes",
		"http://host name:7890",
		"http://host\\evil:7890",
		"http://host:" + strings.Repeat("9", MaxProxyURLBytes),
	}
	for _, input := range invalid {
		got, err := NormalizeProxyURL(input)
		if err == nil || got != "" {
			t.Fatalf("NormalizeProxyURL(%q) = %q, %v; want error", input, got, err)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("validation error leaked input credentials: %v", err)
		}
	}
}

func TestPluginProxyURLRedaction(t *testing.T) {
	cases := map[string]string{
		"":                                      "",
		"invalid":                               "",
		"http://proxy.example.com:7890":         "http://proxy.example.com:7890",
		"http://alice:super-secret@proxy:7890/": "http://alice:******@proxy:7890",
		"https://:secret@proxy.example.com":     "https://******:******@proxy.example.com",
		"socks5://alice@proxy.example.com:1080": "socks5://alice@proxy.example.com:1080",
	}
	for input, want := range cases {
		got := RedactProxyURL(input)
		if got != want {
			t.Fatalf("RedactProxyURL(%q) = %q; want %q", input, got, want)
		}
		if strings.Contains(got, "super-secret") || strings.Contains(got, "secret@") {
			t.Fatalf("RedactProxyURL(%q) leaked credentials: %q", input, got)
		}
	}
}
