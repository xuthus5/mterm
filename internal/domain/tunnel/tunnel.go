// Package tunnel contains pure validation and normalization rules for saved
// SSH forwarding profiles. Runtime listeners remain in infrastructure.
package tunnel

import (
	"errors"
	"fmt"
	"net"
	"strings"

	"mterm/internal/domain/model"
)

const (
	ProtocolLocal  = "local"
	ProtocolRemote = "remote"
	ProtocolSOCKS5 = "socks5"
)

// IsValidProtocol reports whether protocol is one of the supported modes.
func IsValidProtocol(protocol string) bool {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case ProtocolLocal, ProtocolRemote, ProtocolSOCKS5:
		return true
	default:
		return false
	}
}

// NormalizeProfile trims and canonicalizes a saved forwarding profile. The
// returned bool reports whether the listener is exposed beyond loopback.
func NormalizeProfile(v model.TunnelProfile) (model.TunnelProfile, bool, error) {
	v.Name = strings.TrimSpace(v.Name)
	if v.Name == "" {
		return model.TunnelProfile{}, false, errors.New("隧道配置名称不能为空")
	}
	v.HostID = strings.TrimSpace(v.HostID)
	if v.HostID == "" {
		return model.TunnelProfile{}, false, errors.New("请选择关联主机")
	}
	v.Protocol = strings.ToLower(strings.TrimSpace(v.Protocol))
	if !IsValidProtocol(v.Protocol) {
		return model.TunnelProfile{}, false, fmt.Errorf("不支持的转发类型: %s", v.Protocol)
	}
	v.ListenHost = normalizeHost(v.ListenHost)
	if v.ListenHost == "" {
		v.ListenHost = "127.0.0.1"
	}
	if err := validateHost(v.ListenHost); err != nil {
		return model.TunnelProfile{}, false, fmt.Errorf("监听地址无效: %w", err)
	}
	if v.ListenPort < 1 || v.ListenPort > 65535 {
		return model.TunnelProfile{}, false, fmt.Errorf("监听端口必须是 1-65535: %d", v.ListenPort)
	}
	if v.Protocol == ProtocolSOCKS5 {
		v.TargetHost = ""
		v.TargetPort = 0
	} else {
		v.TargetHost = normalizeHost(v.TargetHost)
		if err := validateHost(v.TargetHost); err != nil {
			return model.TunnelProfile{}, false, fmt.Errorf("目标地址无效: %w", err)
		}
		if v.TargetPort < 1 || v.TargetPort > 65535 {
			return model.TunnelProfile{}, false, fmt.Errorf("目标端口必须是 1-65535: %d", v.TargetPort)
		}
	}
	return v, IsExposed(v.ListenHost), nil
}

// ListenerClass groups protocols that bind the same side. Local and SOCKS5
// listen locally; remote listens on the SSH server.
func ListenerClass(protocol string) string {
	if strings.EqualFold(strings.TrimSpace(protocol), ProtocolRemote) {
		return ProtocolRemote
	}
	return ProtocolLocal
}

// IsExposed reports whether host is not a loopback address. hostnames other
// than localhost are conservatively treated as exposed.
func IsExposed(host string) bool {
	host = normalizeHost(host)
	if strings.EqualFold(host, "localhost") {
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

func normalizeHost(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return host[1 : len(host)-1]
	}
	return host
}

func validateHost(host string) error {
	if host == "" || strings.ContainsAny(host, "\x00\r\n\t /") {
		return errors.New("主机地址为空或含非法字符")
	}
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return fmt.Errorf("非法 IPv6 地址 %q", host)
	}
	return nil
}
