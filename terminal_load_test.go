package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

func TestTerminalLoadRejectsWrongABILibrary(t *testing.T) {
	if os.Getenv("MTERM_TERMINAL_LOAD_HELPER") == "1" {
		err := terminal.Load()
		if err == nil {
			t.Fatal("terminal.Load accepted a library with no ghostty symbols")
		}
		t.Logf("LOAD_ERROR: %v", err)
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("ABI fixture builds an ELF shared library")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		cc, err = exec.LookPath("gcc")
	}
	if err != nil {
		t.Skip("cc is unavailable; cannot build the wrong-ABI fixture")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "wrong_abi.c")
	library := filepath.Join(dir, "libghostty-vt.so")
	if err := os.WriteFile(source, []byte("int mterm_wrong_abi(void) { return 1; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command(cc, "-shared", "-fPIC", "-o", library, source)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build wrong-ABI library: %v\n%s", err, out)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestTerminalLoadRejectsWrongABILibrary$", "-test.v")
	cmd.Env = append(os.Environ(),
		"MTERM_TERMINAL_LOAD_HELPER=1",
		"MYGO_GHOSTTY_VT="+library,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper process: %v\n%s", err, out)
	}
	got := string(out)
	if !strings.Contains(got, "not a libghostty-vt this package binds") {
		t.Fatalf("load error is not explicit about the incompatible ABI:\n%s", got)
	}
	if !strings.Contains(got, library) {
		t.Fatalf("load error does not name the rejected library:\n%s", got)
	}
}

func TestTerminalUnavailableMessageHasRebuildHint(t *testing.T) {
	msg := terminalUnavailableMessage(errors.New("wrong architecture"))
	for _, want := range []string{"终端组件不可用", "wrong architecture", "mygo build", "libghostty-vt", "架构"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q does not contain %q", msg, want)
		}
	}
}
