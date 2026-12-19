package history

import (
	"path/filepath"
	"testing"

	"mterm/internal/model"
)

func TestSensitiveAndBoundedHistory(t *testing.T) {
	p := filepath.Join(t.TempDir(), "history.json")
	h := New(p, 2)
	if err := h.Add(model.HistoryEntry{HostID: "h1", Command: "password=hunter2"}, false); err == nil {
		t.Fatal("sensitive command recorded")
	}
	_ = h.Add(model.HistoryEntry{HostID: "h1", Command: "ls"}, false)
	_ = h.Add(model.HistoryEntry{HostID: "h1", Command: "pwd"}, false)
	_ = h.Add(model.HistoryEntry{HostID: "h2", Command: "whoami"}, false)
	got := New(p, 2).Search("", "", 10)
	if len(got) != 2 || got[0].Command != "whoami" {
		t.Fatalf("history = %#v", got)
	}
}
