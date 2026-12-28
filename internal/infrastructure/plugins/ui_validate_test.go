package plugins

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	pluginapi "mterm/pkg/pluginapi/v1"
)

func TestPluginDeclarativeUIValidation(t *testing.T) {
	response := pluginapi.UIResponse{Revision: 1, Title: "Overview", View: pluginapi.View{
		Type: "page", Children: []pluginapi.View{
			{Type: "markdown", Text: "# Title\n\n- item"},
			{Type: "status", Tone: "success", Text: "Healthy"},
			{Type: "progress", Progress: 42, Total: 100},
			{Type: "button", Label: "Run", Method: "run-method", MethodArgs: json.RawMessage(`{"direct":true}`)},
			{Type: "list", Children: []pluginapi.View{{Type: "button", Label: "Refresh", ActionID: "refresh"}}},
			{Type: "table", Columns: []pluginapi.Column{{Label: "Name", Grow: 1}}, Rows: [][]string{{"pod-a"}}},
			{Type: "form", Children: []pluginapi.View{
				{Type: "text_input", Label: "Name", Value: "demo"},
				{Type: "select", Label: "Mode", Options: []pluginapi.Option{{Value: "a", Label: "A"}}},
			}},
		},
	}}
	raw, _ := json.Marshal(response)
	if _, err := decodeUIResponse(raw); err != nil {
		t.Fatalf("valid declarative UI rejected: %v", err)
	}
}

func TestPluginUISchemaLimitsAndMalformedInput(t *testing.T) {
	encode := func(view pluginapi.View) json.RawMessage {
		raw, _ := json.Marshal(pluginapi.UIResponse{Revision: 1, View: view})
		return raw
	}
	if _, err := decodeUIResponse([]byte(`{bad`)); err == nil {
		t.Fatal("malformed UI JSON accepted")
	}
	if _, err := decodeUIResponse([]byte{0xff, '{', '}'}); err == nil {
		t.Fatal("invalid UTF-8 UI accepted")
	}
	if _, err := decodeUIResponse(encode(pluginapi.View{Type: "webview", Text: "native"})); err == nil {
		t.Fatal("unknown UI component accepted")
	}
	if _, err := decodeUIResponse(encode(pluginapi.View{Type: "text", Text: strings.Repeat("x", pluginapi.MaxUITextBytes+1)})); err == nil {
		t.Fatal("oversized UI text accepted")
	}
	deep := pluginapi.View{Type: "text", Text: "leaf"}
	for i := 0; i < pluginapi.MaxUIViewDepth+1; i++ {
		deep = pluginapi.View{Type: "stack", Children: []pluginapi.View{deep}}
	}
	if _, err := decodeUIResponse(encode(deep)); err == nil {
		t.Fatal("over-deep UI tree accepted")
	}
	many := pluginapi.View{Type: "page"}
	for i := 0; i < pluginapi.MaxUIViewNodes+1; i++ {
		many.Children = append(many.Children, pluginapi.View{Type: "text", Text: "x"})
	}
	if _, err := decodeUIResponse(encode(many)); err == nil {
		t.Fatal("oversized UI node count accepted")
	}
	for _, view := range []pluginapi.View{
		{Type: "button", Label: "Missing action"},
		{Type: "button", Label: "Bad method", Method: "bad\nmethod"},
		{Type: "list", Items: []pluginapi.Item{{ActionID: "bad\x00action"}}},
		{Type: "table", Columns: []pluginapi.Column{{Label: "A"}}, Rows: [][]string{{"one", "two"}}},
		{Type: "table", Rows: [][]string{{"one"}, {"one", "two"}}},
		{Type: "table", Columns: []pluginapi.Column{{Label: "A", Width: 5000}}, Rows: [][]string{{"one"}}},
		{Type: "table", Columns: []pluginapi.Column{{Label: "A", Grow: -1}}, Rows: [][]string{{"one"}}},
		{Type: "progress", Progress: 120, Total: 100},
		{Type: "select", Options: []pluginapi.Option{{Value: "a", Label: "A"}, {Value: "a", Label: "B"}}},
		{Type: "button", Label: "Too large", Method: "run", MethodArgs: json.RawMessage(`"` + strings.Repeat("x", 64<<10) + `"`)},
		{Type: "text", Text: "bad\x00text"},
		{Type: "text", Text: "x", RefreshMs: 100},
	} {
		if _, err := decodeUIResponse(encode(view)); err == nil {
			t.Fatalf("invalid view accepted: %+v", view)
		}
	}
	if err := validateView(pluginapi.View{Type: "progress", Progress: 50, Total: 100, Values: []float64{math.Inf(1)}}, 0, &viewStats{}); err == nil {
		t.Fatal("non-finite progress trend value accepted")
	}
}
