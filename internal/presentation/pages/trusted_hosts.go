// Package pages contains reusable view-model and filtering logic for native
// presentation pages.
package pages

import (
	"net"
	"path"
	"sort"
	"strconv"
	"strings"

	"mterm/internal/domain/model"
)

type TrustedHostRow struct {
	Host         string
	Algorithms   []string
	Fingerprints []string
	Markers      []string
	Sessions     []model.Host
	EntryCount   int
}

type TrustedHostEndpoint struct {
	Host    string
	Port    int
	HasPort bool
}

func GroupTrustedHostRows(entries []model.TrustedHostEntry) []TrustedHostRow {
	rows := make([]TrustedHostRow, 0)
	index := make(map[string]int)
	for _, entry := range entries {
		host := strings.TrimSpace(entry.Host)
		if host == "" {
			continue
		}
		i, ok := index[host]
		if !ok {
			i = len(rows)
			index[host] = i
			rows = append(rows, TrustedHostRow{Host: host})
		}
		row := &rows[i]
		row.EntryCount++
		row.Algorithms = appendUniqueString(row.Algorithms, entry.Type)
		row.Fingerprints = appendUniqueString(row.Fingerprints, entry.Fingerprint)
		row.Markers = appendUniqueString(row.Markers, entry.Marker)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := strings.ToLower(rows[i].Host), strings.ToLower(rows[j].Host)
		if left == right {
			return rows[i].Host < rows[j].Host
		}
		return left < right
	})
	return rows
}

func appendUniqueString(values []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func MatchTrustedHostSessions(hostField string, sessions []model.Host) []model.Host {
	var matched []model.Host
	for _, session := range sessions {
		if TrustedHostFieldMatchesSession(hostField, session) {
			matched = append(matched, session)
		}
	}
	return matched
}

func TrustedHostFieldMatchesSession(hostField string, session model.Host) bool {
	address := NormalizeTrustedHostName(session.Addr)
	port := session.Port
	if port == 0 {
		port = 22
	}
	matched := false
	for _, token := range strings.Split(hostField, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		negated := strings.HasPrefix(token, "!")
		if negated {
			token = strings.TrimSpace(strings.TrimPrefix(token, "!"))
		}
		endpoint, ok := ParseTrustedHostEndpoint(token)
		if !ok {
			continue
		}
		if endpoint.HasPort && endpoint.Port != port {
			continue
		}
		if !TrustedHostPatternMatches(endpoint.Host, address) {
			continue
		}
		if negated {
			return false
		}
		matched = true
	}
	return matched
}

func ParseTrustedHostEndpoint(raw string) (TrustedHostEndpoint, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "|") {
		return TrustedHostEndpoint{}, false
	}
	if strings.HasPrefix(raw, "[") {
		end := strings.Index(raw, "]")
		if end <= 1 {
			return TrustedHostEndpoint{}, false
		}
		endpoint := TrustedHostEndpoint{Host: NormalizeTrustedHostName(raw[1:end])}
		rest := raw[end+1:]
		if rest == "" {
			return endpoint, true
		}
		if !strings.HasPrefix(rest, ":") {
			return TrustedHostEndpoint{}, false
		}
		port, err := strconv.Atoi(rest[1:])
		if err != nil || port < 1 || port > 65535 {
			return TrustedHostEndpoint{}, false
		}
		endpoint.Port = port
		endpoint.HasPort = true
		return endpoint, true
	}
	if strings.Count(raw, ":") == 1 {
		host, portText, err := net.SplitHostPort(raw)
		if err == nil {
			port, convErr := strconv.Atoi(portText)
			if convErr == nil && port >= 1 && port <= 65535 {
				return TrustedHostEndpoint{Host: NormalizeTrustedHostName(host), Port: port, HasPort: true}, true
			}
		}
	}
	return TrustedHostEndpoint{Host: NormalizeTrustedHostName(raw)}, true
}

func NormalizeTrustedHostName(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.Trim(value, "[]")
	return strings.TrimSuffix(value, ".")
}

func TrustedHostPatternMatches(pattern, address string) bool {
	if strings.ContainsAny(pattern, "*?[") {
		matched, err := path.Match(pattern, address)
		return err == nil && matched
	}
	return pattern == address
}

func FilterTrustedHostRows(rows []TrustedHostRow, groupNames map[string]string, query string) []TrustedHostRow {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return rows
	}
	filtered := make([]TrustedHostRow, 0, len(rows))
	for _, row := range rows {
		if strings.Contains(TrustedHostRowSearchText(row, groupNames), query) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func TrustedHostRowSearchText(row TrustedHostRow, groupNames map[string]string) string {
	parts := make([]string, 0, 3+len(row.Algorithms)+len(row.Fingerprints)+len(row.Sessions)*6)
	parts = append(parts, row.Host)
	parts = append(parts, row.Algorithms...)
	parts = append(parts, row.Fingerprints...)
	parts = append(parts, row.Markers...)
	for _, session := range row.Sessions {
		parts = append(parts, session.Label(), session.Addr, session.Address(), session.User,
			session.Environment, session.Project, session.Notes, session.GroupID, groupNames[session.GroupID])
		parts = append(parts, session.Tags...)
	}
	return strings.ToLower(strings.Join(parts, "\n"))
}

func TrustedSessionDetail(session model.Host, groupNames map[string]string, ungrouped string) string {
	group := strings.TrimSpace(groupNames[session.GroupID])
	if group == "" {
		group = ungrouped
	}
	user := strings.TrimSpace(session.User)
	if user == "" {
		return group
	}
	return user + "  " + group
}

func TrustedSessionsTooltip(sessions []model.Host, groupNames map[string]string, ungrouped string) string {
	lines := make([]string, 0, len(sessions))
	for _, session := range sessions {
		lines = append(lines, session.Label()+"  "+session.Address()+"  "+TrustedSessionDetail(session, groupNames, ungrouped))
	}
	return strings.Join(lines, "\n")
}
