package app

import (
	"strings"
	"unicode/utf8"

	"mterm/internal/domain/security"
)

const maxPluginErrorBytes = 512

// pluginErrorText formats a stable plugin error code plus a redacted, bounded
// summary for UI surfaces. Raw plugin stderr or provider bodies never reach the
// user unredacted.
func pluginErrorText(code string, err error) string {
	if err == nil {
		return ""
	}
	return pluginErrorSummary(code, err.Error())
}

func pluginErrorSummary(code, message string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		code = "PLG-ERROR"
	}
	message = security.Redact(strings.TrimSpace(message))
	message = strings.Join(strings.Fields(message), " ")
	if len(message) > maxPluginErrorBytes {
		cut := maxPluginErrorBytes
		for cut > 0 && !utf8.RuneStart(message[cut]) {
			cut--
		}
		message = message[:cut] + "…"
	}
	if message == "" {
		message = strings.TrimSuffix(uiPluginActionFailed, "：")
	}
	return code + ": " + message
}
