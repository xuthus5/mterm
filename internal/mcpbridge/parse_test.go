package mcpbridge

import (
	"bytes"
	"testing"
)

func TestParseSSEDataHandlesCRLFAndMultipleEvents(t *testing.T) {
	events := parseSSEData([]byte("event: message\r\ndata: {\"a\":1}\r\n\r\ndata: {\"b\":2}\r\n\r\n"))
	if len(events) != 2 {
		t.Fatalf("SSE events = %d, want 2: %q", len(events), events)
	}
	if !bytes.Equal(events[0], []byte(`{"a":1}`)) || !bytes.Equal(events[1], []byte(`{"b":2}`)) {
		t.Fatalf("SSE events = %q", events)
	}
}
