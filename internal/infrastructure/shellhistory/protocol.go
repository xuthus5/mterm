package shellhistory

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// CommandOSC is the private OSC namespace used for shell command reports.
	CommandOSC = "6973"
	// MaxCommandBytes bounds a single reported command.
	MaxCommandBytes = 16 << 10
	// MaxEncodedBytes bounds the Bash %q encoded payload.
	MaxEncodedBytes = MaxCommandBytes*4 + 64
)

// ValidToken reports whether token can be embedded in the Bash bootstrap.
func ValidToken(token string) bool {
	if len(token) < 1 || len(token) > 64 {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// MarkerPrefix returns the exact OSC prefix expected for token.
func MarkerPrefix(token string) []byte {
	if !ValidToken(token) {
		return nil
	}
	return []byte("\x1b]" + CommandOSC + ";mterm;history;" + token + ";")
}

// DecodeCommand decodes a bounded Bash printf %q payload.
func DecodeCommand(encoded string) (string, bool) {
	if len(encoded) == 0 || len(encoded) > MaxEncodedBytes {
		return "", false
	}
	decoded, ok := DecodeBashQuoted(encoded)
	if !ok || len(decoded) > MaxCommandBytes || strings.TrimSpace(decoded) == "" {
		return "", false
	}
	return decoded, true
}

// DecodeBashQuoted decodes the quoting emitted by Bash's printf %q.
func DecodeBashQuoted(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	var out strings.Builder
	for i := 0; i < len(s); {
		switch s[i] {
		case '\\':
			if i+1 >= len(s) {
				return "", false
			}
			out.WriteByte(s[i+1])
			i += 2
		case '\'':
			i++
			start := i
			for i < len(s) && s[i] != '\'' {
				i++
			}
			if i >= len(s) {
				return "", false
			}
			out.WriteString(s[start:i])
			i++
		case '$':
			if i+1 >= len(s) || s[i+1] != '\'' {
				out.WriteByte(s[i])
				i++
				continue
			}
			next, ok := decodeANSIQuote(s, i+2, &out)
			if !ok {
				return "", false
			}
			i = next
		case '"':
			next, ok := decodeDoubleQuote(s, i+1, &out)
			if !ok {
				return "", false
			}
			i = next
		default:
			out.WriteByte(s[i])
			i++
		}
	}
	return out.String(), true
}

func decodeANSIQuote(s string, i int, out *strings.Builder) (int, bool) {
	for i < len(s) {
		if s[i] == '\'' {
			return i + 1, true
		}
		if s[i] != '\\' {
			out.WriteByte(s[i])
			i++
			continue
		}
		i++
		if i >= len(s) {
			return 0, false
		}
		switch s[i] {
		case 'a':
			out.WriteByte('\a')
			i++
		case 'b':
			out.WriteByte('\b')
			i++
		case 'e', 'E':
			out.WriteByte(0x1b)
			i++
		case 'f':
			out.WriteByte('\f')
			i++
		case 'n':
			out.WriteByte('\n')
			i++
		case 'r':
			out.WriteByte('\r')
			i++
		case 't':
			out.WriteByte('\t')
			i++
		case 'v':
			out.WriteByte('\v')
			i++
		case '\\', '\'', '"', '?':
			out.WriteByte(s[i])
			i++
		case 'x':
			i++
			start := i
			for i < len(s) && i-start < 2 && isHex(s[i]) {
				i++
			}
			if i == start {
				return 0, false
			}
			value, _ := strconv.ParseUint(s[start:i], 16, 8)
			out.WriteByte(byte(value))
		case 'u', 'U':
			digits := 4
			if s[i] == 'U' {
				digits = 8
			}
			i++
			if i+digits > len(s) {
				return 0, false
			}
			value, err := strconv.ParseUint(s[i:i+digits], 16, 32)
			if err != nil || !utf8.ValidRune(rune(value)) {
				return 0, false
			}
			out.WriteRune(rune(value))
			i += digits
		case 'c':
			i++
			if i >= len(s) {
				return 0, false
			}
			c := s[i]
			if c == '?' {
				out.WriteByte(0x7f)
			} else {
				out.WriteByte(c & 0x1f)
			}
			i++
		default:
			if s[i] < '0' || s[i] > '7' {
				return 0, false
			}
			start := i
			for i < len(s) && i-start < 3 && s[i] >= '0' && s[i] <= '7' {
				i++
			}
			value, _ := strconv.ParseUint(s[start:i], 8, 8)
			out.WriteByte(byte(value))
		}
	}
	return 0, false
}

func decodeDoubleQuote(s string, i int, out *strings.Builder) (int, bool) {
	for i < len(s) {
		switch s[i] {
		case '"':
			return i + 1, true
		case '\\':
			if i+1 >= len(s) {
				return 0, false
			}
			switch s[i+1] {
			case '\\', '"', '$', '`':
				out.WriteByte(s[i+1])
				i += 2
			default:
				out.WriteByte('\\')
				i++
			}
		default:
			out.WriteByte(s[i])
			i++
		}
	}
	return 0, false
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
