package history

import (
	"strings"
	"testing"

	"mterm/internal/domain/model"
)

func TestPrepareRejectsAndRedactsSecrets(t *testing.T) {
	if _, err := Prepare(model.HistoryEntry{HostID: "h1", Command: "password=hunter2"}, false); err == nil {
		t.Fatal("sensitive command recorded without force")
	}
	got, err := Prepare(model.HistoryEntry{HostID: "h1", Command: "token=abc123"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Command, "abc123") {
		t.Fatalf("secret leaked: %q", got.Command)
	}
}

func TestMatchFiltersHostAndPrefix(t *testing.T) {
	entry := model.HistoryEntry{HostID: "h1", Command: "ls -la"}
	if !Match(entry, "h1", "ls") || Match(entry, "h2", "ls") || Match(entry, "h1", "pwd") {
		t.Fatal("unexpected history match result")
	}
	host, prefix := NormalizeSearch(" h1 ", " LS ")
	if host != "h1" || prefix != "ls" {
		t.Fatalf("normalized = %q, %q", host, prefix)
	}
}
