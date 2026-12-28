package plugins

import (
	"net/http"
	"net/url"
	"time"
)

func cloneDefaultHTTPTransport() *http.Transport {
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		return transport.Clone()
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// dynamicProxyRoundTripper preserves a caller-injected RoundTripper for
// normal traffic while still honoring an explicitly configured plugin-center
// proxy. Standard *http.Transport clients avoid this wrapper and keep their
// concrete transport type.
type dynamicProxyRoundTripper struct {
	manager *Manager
	base    http.RoundTripper
	proxied *http.Transport
}

func newDynamicProxyRoundTripper(manager *Manager, base http.RoundTripper) *dynamicProxyRoundTripper {
	proxied := cloneDefaultHTTPTransport()
	proxied.Proxy = func(*http.Request) (*url.URL, error) {
		return manager.currentProxyURL(), nil
	}
	return &dynamicProxyRoundTripper{manager: manager, base: base, proxied: proxied}
}

func (t *dynamicProxyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.manager.currentProxyURL() != nil {
		return t.proxied.RoundTrip(req)
	}
	if t.base == nil {
		return http.DefaultTransport.RoundTrip(req)
	}
	return t.base.RoundTrip(req)
}

func (t *dynamicProxyRoundTripper) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
	t.proxied.CloseIdleConnections()
}
