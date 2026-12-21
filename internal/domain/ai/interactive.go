package ai

import (
	"path/filepath"
	"strings"
	"unicode"
)

// InteractiveCommandReason conservatively detects commands that require an
// interactive TTY or user input. It returns a human-readable reason when the
// command must be handed back to a real terminal instead of being executed by
// MCP.
func InteractiveCommandReason(command string) (string, bool) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "命令为空", true
	}
	for _, r := range command {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return "命令包含控制字符", true
		}
	}
	segments, ok := splitCommandSegments(command)
	if !ok || len(segments) == 0 {
		return "无法安全解析命令", true
	}
	for _, segment := range segments {
		if reason, interactive := segmentNeedsTTY(segment); interactive {
			return reason, true
		}
	}
	return "", false
}

// segmentNeedsTTY classifies one simple command separated by ;, &&, || or |.
func segmentNeedsTTY(words []string) (string, bool) {
	for len(words) > 0 {
		switch words[0] {
		case "env", "command", "exec", "nohup", "time":
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				words = words[1:]
			}
			continue
		case "sudo":
			rest := words[1:]
			nonInteractive := false
			index := 0
			for index < len(rest) {
				token := rest[index]
				if token == "--" {
					index++
					break
				}
				if !strings.HasPrefix(token, "-") || token == "-" {
					break
				}
				if token == "-n" || token == "--non-interactive" {
					nonInteractive = true
					index++
					continue
				}
				if sudoOptionTakesValue(token) {
					index += 2
					continue
				}
				index++
			}
			if !nonInteractive {
				return "sudo 可能要求输入密码，需要交互式终端", true
			}
			if index > len(rest) {
				index = len(rest)
			}
			words = rest[index:]
			continue
		}
		if strings.Contains(words[0], "=") && !strings.HasPrefix(words[0], "=") {
			words = words[1:]
			continue
		}
		break
	}
	if len(words) == 0 {
		return "", false
	}
	name := strings.ToLower(filepath.Base(words[0]))
	args := words[1:]
	hasArg := func(values ...string) bool {
		for _, arg := range args {
			for _, value := range values {
				if arg == value || strings.HasPrefix(arg, value+"=") {
					return true
				}
			}
		}
		return false
	}
	hasShortFlagSet := func(chars string) bool {
		for _, arg := range args {
			if len(arg) > 1 && arg[0] == '-' && arg[1] != '-' {
				for _, r := range arg[1:] {
					if strings.ContainsRune(chars, r) {
						return true
					}
				}
			}
		}
		return false
	}
	nonFlagArgs := func() []string {
		var out []string
		stop := false
		for _, arg := range args {
			if stop {
				out = append(out, arg)
				continue
			}
			if arg == "--" {
				stop = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			out = append(out, arg)
		}
		return out
	}

	switch name {
	case "sudo":
		if !hasArg("-n", "--non-interactive") {
			return "sudo 可能要求输入密码，需要交互式终端", true
		}
		return "", false
	case "su", "login", "passwd", "ssh", "sftp", "scp", "telnet", "ftp", "nc", "ncat", "socat":
		return name + " 需要交互式终端或外部输入", true
	case "top", "htop", "btop", "watch", "vi", "vim", "nvim", "nano", "emacs", "less", "more", "man", "tmux", "screen", "minicom", "picocom":
		return name + " 是全屏交互式程序，需要 TTY", true
	case "mysql", "mariadb", "psql", "sqlite3", "redis-cli", "mongosh":
		return name + " 可能进入交互式终端；请使用批处理参数", true
	case "read":
		return "read 需要交互式输入", true
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh":
		script, hasScript := commandFlagValue(args, "-c")
		if !hasScript {
			return name + " 未使用 -c，可能进入交互式 shell", true
		}
		if reason, interactive := InteractiveCommandReason(script); interactive {
			return name + " -c 中的命令需要交互式终端: " + reason, true
		}
		return "", false
	case "python", "python3", "node", "nodejs", "ruby", "perl", "php", "lua", "irb":
		script, hasScript := commandFlagValue(args, "-c", "-e", "--eval")
		if hasScript {
			if reason, interactive := inlineScriptNeedsTTY(script); interactive {
				return reason, true
			}
			return "", false
		}
		if hasArg("-m") {
			return "", false
		}
		if len(nonFlagArgs()) > 0 {
			return "", false
		}
		return name + " 未提供脚本或 -c/-e，可能进入交互式 REPL", true
	case "docker", "podman", "kubectl":
		first := ""
		for _, arg := range args {
			if !strings.HasPrefix(arg, "-") {
				first = arg
				break
			}
		}
		if first == "exec" || first == "run" || first == "attach" || first == "logs" {
			if hasShortFlagSet("it") || hasArg("-i", "-t", "--interactive", "--tty") {
				return name + " " + first + " 使用了交互式终端参数", true
			}
		}
		return "", false
	}
	if strings.HasSuffix(name, "sh") && name != "sh" && !strings.HasSuffix(name, "bash") {
		if !hasArg("-c") {
			return name + " 可能进入交互式 shell", true
		}
	}
	for _, arg := range args {
		if arg == "read" {
			return "命令包含 read 输入操作，需要交互式终端", true
		}
	}
	return "", false
}

func sudoOptionTakesValue(token string) bool {
	if strings.Contains(token, "=") {
		return false
	}
	switch token {
	case "-u", "-g", "-h", "-p", "-C", "-T", "-U", "-r", "-t",
		"--user", "--group", "--host", "--prompt", "--close-from",
		"--command-timeout", "--other-user", "--role", "--type":
		return true
	default:
		return false
	}
}

func commandFlagValue(args []string, flags ...string) (string, bool) {
	for i, arg := range args {
		for _, flag := range flags {
			if arg == flag {
				if i+1 < len(args) {
					return args[i+1], true
				}
				return "", true
			}
			if strings.HasPrefix(arg, flag+"=") {
				return strings.TrimPrefix(arg, flag+"="), true
			}
			if flag == "-c" && strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") &&
				len(arg) > 2 && strings.ContainsRune(arg[1:], 'c') {
				if i+1 < len(args) {
					return args[i+1], true
				}
				return "", true
			}
		}
	}
	return "", false
}

func inlineScriptNeedsTTY(script string) (string, bool) {
	lower := strings.ToLower(script)
	for _, marker := range []string{
		"input(", "raw_input(", "sys.stdin", "process.stdin", "readline(",
		"os.stdin", "gets", "fgets(stdin", "scanf(", "prompt(",
	} {
		if strings.Contains(lower, marker) {
			return "内联脚本读取标准输入，需要交互式终端", true
		}
	}
	return "", false
}

// splitCommandSegments splits a shell command into simple commands while
// respecting single/double quotes and backslash escapes. It intentionally
// treats command substitutions and complex arithmetic as unsupported instead
// of guessing.
func splitCommandSegments(command string) ([][]string, bool) {
	var (
		segments [][]string
		current  []string
		word     strings.Builder
		hasWord  bool
		quote    rune
		escaped  bool
	)
	flushWord := func() {
		if hasWord {
			current = append(current, word.String())
			word.Reset()
			hasWord = false
		}
	}
	flushSegment := func() {
		flushWord()
		if len(current) > 0 {
			segments = append(segments, current)
			current = nil
		}
	}
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if escaped {
			word.WriteRune(r)
			hasWord = true
			escaped = false
			continue
		}
		if quote != 0 {
			if r == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
				continue
			}
			word.WriteRune(r)
			hasWord = true
			continue
		}
		switch r {
		case '\\':
			escaped = true
			hasWord = true
		case '\'', '"':
			quote = r
			hasWord = true
		case ' ', '\t':
			flushWord()
		case '\n', ';':
			flushSegment()
		case '&', '|':
			if i+1 < len(runes) && runes[i+1] == r {
				i++
			}
			flushSegment()
		case '(', ')', '`':
			return nil, false
		default:
			word.WriteRune(r)
			hasWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, false
	}
	flushSegment()
	return segments, true
}
