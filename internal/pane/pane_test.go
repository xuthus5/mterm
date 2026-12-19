package pane

import "testing"

func TestKeyKeepsTheFirstPaneCompatible(t *testing.T) {
	if got := Key("host-1", 0); got != "host-1" {
		t.Fatalf("first pane key = %q", got)
	}
	if got := Key("host-1", 2); got != "host-1#pane.2" {
		t.Fatalf("second pane key = %q", got)
	}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		key  string
		tab  string
		pane int
	}{
		{"host-1", "host-1", 0},
		{"host-1#pane.1", "host-1", 1},
		{"host#name#pane.3", "host#name", 3},
		{"host#pane.bad", "host#pane.bad", 0},
	} {
		tab, index := Parse(tc.key)
		if tab != tc.tab || index != tc.pane {
			t.Fatalf("Parse(%q) = %q, %d", tc.key, tab, index)
		}
	}
}
