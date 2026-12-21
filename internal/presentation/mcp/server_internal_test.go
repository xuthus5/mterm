package mcp

import (
	"net/http/httptest"
	"testing"
)

func TestValidLocalRequestLoopbackAndOriginRules(t *testing.T) {
	const port = 8765
	cases := []struct {
		name       string
		host       string
		remoteAddr string
		origin     string
		want       bool
	}{
		{"ipv4", "127.0.0.1:8765", "127.0.0.1:50000", "", true},
		{"localhost", "localhost:8765", "127.0.0.1:50000", "http://localhost:8765", true},
		{"ipv6", "[::1]:8765", "[::1]:50000", "http://[::1]:8765", true},
		{"wrong-port", "127.0.0.1:8766", "127.0.0.1:50000", "", false},
		{"bad-host", "evil.example:8765", "127.0.0.1:50000", "", false},
		{"cross-origin", "127.0.0.1:8765", "127.0.0.1:50000", "http://evil.example", false},
		{"null-origin", "127.0.0.1:8765", "127.0.0.1:50000", "null", false},
		{"non-loopback-peer", "127.0.0.1:8765", "192.168.1.20:50000", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "http://127.0.0.1:8765/mcp", nil)
			req.Host = tc.host
			req.RemoteAddr = tc.remoteAddr
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if got := validLocalRequest(req, port); got != tc.want {
				t.Fatalf("validLocalRequest = %t, want %t", got, tc.want)
			}
		})
	}
}
