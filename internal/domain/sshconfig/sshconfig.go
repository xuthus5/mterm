// Package sshconfig parses the portable subset of OpenSSH client config that
// mterm can represent without silently changing connection semantics.
package sshconfig

import (
	"fmt"
	"strconv"
	"strings"
)

// Host is one directly connectable alias from an OpenSSH config.
type Host struct {
	Name      string
	Addr      string
	Port      int
	User      string
	KeyPath   string
	CertPath  string
	ProxyJump string
}

// Diagnostic explains a block or option mterm could not import safely.
type Diagnostic struct {
	Line    int
	Message string
}

type block struct {
	aliases []string
	line    int
	opts    map[string]string
}

// Parse reads Host blocks. It supports HostName, User, Port, IdentityFile
// and ProxyJump. Wildcards, Match and Include are reported and skipped rather
// than converted into a direct connection that differs from OpenSSH. The
// first value of an option wins, as in OpenSSH.
func Parse(data []byte, fallbackUser string) ([]Host, []Diagnostic) {
	var blocks []block
	var cur *block
	var diags []Diagnostic
	for i, raw := range strings.Split(string(data), "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(strings.SplitN(raw, "#", 2)[0])
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		key := strings.ToLower(fields[0])
		value := strings.Trim(strings.TrimSpace(line[len(fields[0]):]), `"'`)
		switch key {
		case "host":
			blocks = append(blocks, block{aliases: fields[1:], line: lineNo, opts: map[string]string{}})
			cur = &blocks[len(blocks)-1]
			for _, alias := range fields[1:] {
				if alias == "*" || strings.ContainsAny(alias, "*?!") {
					diags = append(diags, Diagnostic{Line: lineNo, Message: fmt.Sprintf("已跳过通配符 Host %q", alias)})
				}
			}
		case "match":
			diags = append(diags, Diagnostic{Line: lineNo, Message: "已跳过 Match 块：条件匹配无法安全导入"})
			cur = nil
		case "include":
			diags = append(diags, Diagnostic{Line: lineNo, Message: "已跳过 Include：请单独导入被包含的文件"})
		default:
			if cur == nil {
				if key == "hostname" || key == "user" || key == "port" || key == "identityfile" || key == "certificatefile" || key == "proxyjump" {
					diags = append(diags, Diagnostic{Line: lineNo, Message: "全局选项位于 Host 块外，未导入"})
				}
				continue
			}
			if _, exists := cur.opts[key]; !exists {
				cur.opts[key] = value
			}
		}
	}
	var out []Host
	for _, b := range blocks {
		port := 22
		if v := b.opts["port"]; v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 65535 {
				diags = append(diags, Diagnostic{Line: b.line, Message: fmt.Sprintf("Port %q 无效", v)})
				continue
			}
			port = n
		}
		user := b.opts["user"]
		if user == "" {
			user = fallbackUser
		}
		for _, alias := range b.aliases {
			if alias == "*" || strings.ContainsAny(alias, "*?!") {
				continue
			}
			addr := b.opts["hostname"]
			if addr == "" {
				addr = alias
			}
			if strings.TrimSpace(addr) == "" || strings.TrimSpace(user) == "" {
				diags = append(diags, Diagnostic{Line: b.line, Message: fmt.Sprintf("Host %q 缺少地址或用户名", alias)})
				continue
			}
			out = append(out, Host{Name: alias, Addr: addr, Port: port, User: user,
				KeyPath: b.opts["identityfile"], CertPath: b.opts["certificatefile"], ProxyJump: b.opts["proxyjump"]})
		}
	}
	return out, diags
}

// QuickConnect parses user@host:port, user@host, or a bare host. An IPv6
// literal must be bracketed when a port follows it.
func QuickConnect(raw, fallbackUser string) (Host, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return Host{}, fmt.Errorf("快速连接地址为空或包含控制字符")
	}
	user, rest := fallbackUser, raw
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		user, rest = rest[:at], rest[at+1:]
	}
	port := 22
	if strings.HasPrefix(rest, "[") {
		end := strings.Index(rest, "]")
		if end < 0 {
			return Host{}, fmt.Errorf("快速连接地址无效")
		}
		if tail := rest[end+1:]; strings.HasPrefix(tail, ":") {
			n, err := strconv.Atoi(tail[1:])
			if err != nil {
				return Host{}, fmt.Errorf("快速连接端口无效")
			}
			port = n
		}
		rest = rest[1:end]
	} else if colon := strings.LastIndex(rest, ":"); colon >= 0 {
		if n, err := strconv.Atoi(rest[colon+1:]); err == nil {
			port, rest = n, rest[:colon]
		}
	}
	rest = strings.TrimSpace(rest)
	if rest == "" || user == "" || port < 1 || port > 65535 {
		return Host{}, fmt.Errorf("快速连接地址无效")
	}
	return Host{Name: raw, Addr: rest, Port: port, User: user}, nil
}
