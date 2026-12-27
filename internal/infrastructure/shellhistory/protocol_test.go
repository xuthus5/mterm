package shellhistory

import (
	"os/exec"
	"strings"
	"testing"
)

func TestDecodeBashQuoted(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "''", want: ""},
		{in: `simple`, want: "simple"},
		{in: `tail\ -n\ 20\ file`, want: "tail -n 20 file"},
		{in: `echo\ \$HOME\ \&\&\ echo\ \"x\"`, want: `echo $HOME && echo "x"`},
		{in: `$'echo "hi"\nprintf "%%s\\n" ok'`, want: "echo \"hi\"\nprintf \"%%s\\n\" ok"},
		{in: `$'a\tb'`, want: "a\tb"},
		{in: `$'a\001b\xff'`, want: "a\x01b\xff"},
		{in: `a\'b`, want: "a'b"},
		{in: `$'line\u4e2d\U0001f600'`, want: "line中😀"},
		{in: "中文\\ 测试", want: "中文 测试"},
	}
	for _, tc := range cases {
		got, ok := DecodeBashQuoted(tc.in)
		if !ok || got != tc.want {
			t.Errorf("DecodeBashQuoted(%q) = %q, %v; want %q", tc.in, got, ok, tc.want)
		}
	}
	for _, invalid := range []string{"", `'unterminated`, `$'bad\`, `\`} {
		if got, ok := DecodeBashQuoted(invalid); ok {
			t.Errorf("DecodeBashQuoted(%q) accepted as %q", invalid, got)
		}
	}
}

func TestDecodeCommandBoundsAndEmpty(t *testing.T) {
	if _, ok := DecodeCommand("''"); ok {
		t.Fatal("whitespace-only command was accepted")
	}
	if _, ok := DecodeCommand(strings.Repeat("x", MaxEncodedBytes+1)); ok {
		t.Fatal("oversized encoded command was accepted")
	}
	command := strings.Repeat("x", MaxCommandBytes+1)
	if _, ok := DecodeCommand("$'" + command + "'"); ok {
		t.Fatal("oversized decoded command was accepted")
	}
}

func TestBashBootstrapSyntaxAndToken(t *testing.T) {
	token := "0123456789abcdef0123456789abcdef"
	script := BashBootstrap(token)
	if script == "" || !strings.Contains(script, token) {
		t.Fatal("bootstrap omitted the session token")
	}
	if BashBootstrap("bad token") != "" {
		t.Fatal("invalid token was accepted")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	cmd := exec.Command(bash, "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bootstrap syntax: %v: %s", err, out)
	}
	rc := strings.ReplaceAll(bashHistoryRC, "__MTERM_TOKEN__", token)
	rc = strings.ReplaceAll(rc, "__MTERM_MAX__", "16384")
	cmd = exec.Command(bash, "-n")
	cmd.Stdin = strings.NewReader(rc)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rc syntax: %v: %s", err, out)
	}
}
