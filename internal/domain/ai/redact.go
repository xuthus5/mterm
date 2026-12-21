package ai

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"mterm/internal/domain/security"
)

const maxAuditArgumentsBytes = 2048

// RedactArguments produces a bounded, redacted audit summary for tool
// arguments. Sensitive keys, file contents and output fields are replaced
// before the remaining strings pass through security.Redact.
func RedactArguments(raw []byte) (string, bool) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return "{}", false
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		text := security.Redact(string(raw))
		return truncateAuditString(text, false), true
	}
	redacted := redactJSONValue(decoded)
	encoded, err := json.Marshal(redacted)
	if err != nil {
		return "{}", false
	}
	text := string(encoded)
	if len(text) <= maxAuditArgumentsBytes {
		return text, false
	}
	return truncateAuditString(text, true), true
}

// RedactArgumentsObject redacts an already-normalized Go argument value.
func RedactArgumentsObject(v any) (string, bool) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}", false
	}
	return RedactArguments(raw)
}

func redactJSONValue(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			if isSensitiveArgumentKey(key) {
				out[key] = sensitivePlaceholder(item)
				continue
			}
			out[key] = redactJSONValue(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = redactJSONValue(item)
		}
		return out
	case string:
		return security.Redact(value)
	default:
		return value
	}
}

func isSensitiveArgumentKey(key string) bool {
	normalized := strings.NewReplacer("_", "", "-", "", ".", "").Replace(strings.ToLower(key))
	for _, token := range []string{
		"password", "passwd", "passphrase", "token", "secret", "apikey", "privatekey",
		"credential", "authorization", "content", "stdout", "stderr", "output",
		"keycontent", "identity", "certificate",
	} {
		if strings.Contains(normalized, token) {
			return true
		}
	}
	return false
}

func sensitivePlaceholder(v any) string {
	switch value := v.(type) {
	case string:
		return fmt.Sprintf("[REDACTED %d bytes]", len(value))
	case []byte:
		return fmt.Sprintf("[REDACTED %d bytes]", len(value))
	case nil:
		return "[REDACTED]"
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return "[REDACTED]"
		}
		return fmt.Sprintf("[REDACTED %d bytes]", len(encoded))
	}
}

func truncateAuditString(s string, truncated bool) string {
	if len(s) <= maxAuditArgumentsBytes {
		return s
	}
	cut := maxAuditArgumentsBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// SafeErrorMessage redacts and bounds an error message before it is returned
// to an external client or written to an audit row.
func SafeErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	text := security.Redact(strings.TrimSpace(err.Error()))
	const limit = 512
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// RedactSafe applies the shared secret-redaction rules without truncation.
func RedactSafe(s string) string {
	return security.Redact(s)
}
