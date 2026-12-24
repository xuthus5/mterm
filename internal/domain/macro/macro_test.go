package macro

import (
	"testing"

	"mterm/internal/domain/model"
)

func TestMacroValidationConflictsAndDanger(t *testing.T) {
	m := New(nil)
	a, err := m.Put("", model.Macro{Name: "logs", Command: "rm -rf /", Shortcut: "Ctrl+1"})
	if err != nil {
		t.Fatal(err)
	}
	if !a.Dangerous {
		t.Fatal("dangerous command not marked")
	}
	for _, command := range []string{
		"echo ready\nrm -rf /",
		"echo ready\r\nrm -rf /",
		"echo ready\nchmod -R 777 /",
	} {
		if !Dangerous(command) {
			t.Fatalf("multiline dangerous command not marked: %q", command)
		}
	}
	if _, err := m.Put("", model.Macro{Name: "logs", Command: "ls"}); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err := m.Put("", model.Macro{Name: "other", Command: "ls", Shortcut: "Ctrl+1"}); err == nil {
		t.Fatal("shortcut conflict accepted")
	}
	if _, err := m.Put("", model.Macro{Name: "bad", Command: "ls", Shortcut: "banana"}); err == nil {
		t.Fatal("bad shortcut accepted")
	}
}
