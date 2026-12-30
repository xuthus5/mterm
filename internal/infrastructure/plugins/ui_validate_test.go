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
			{Type: "grid", GridColumns: 2, Children: []pluginapi.View{
				{Type: "stat", Label: "CPU", Text: "25.0%", Tone: "success", Progress: 25, Total: 100, Values: []float64{10, 25}},
			}},
			{Type: "chart", Label: "Network", Format: "rate", Series: []pluginapi.Series{
				{Label: "RX", Tone: "accent", Values: []float64{1024, 2048}},
				{Label: "TX", Tone: "success", Values: []float64{512, 768}},
			}},
			{Type: "tabs", Value: "pods", Tabs: []pluginapi.Tab{
				{Value: "overview", Label: "Overview", ActionID: "view:overview"},
				{Value: "pods", Label: "Pods", Badge: "3", Tone: "warning", ActionID: "view:pods"},
			}},
			{Type: "button", Label: "Run", Method: "run-method", MethodArgs: json.RawMessage(`{"direct":true}`)},
			{Type: "list", Items: []pluginapi.Item{{
				ID: "pod-1", Title: "api-1", Badge: "Running", Tone: "success",
				Actions: []pluginapi.ItemAction{
					{ID: "view", Label: "View", ActionID: "detail"},
					{ID: "enter", Label: "Enter", ActionID: "pod-enter", Tone: "accent"},
				},
			}}, Children: []pluginapi.View{{Type: "button", Label: "Refresh", ActionID: "refresh"}}},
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
		{Type: "grid", GridColumns: 9},
		{Type: "chart", Format: "html"},
		{Type: "chart", Series: []pluginapi.Series{
			{Label: "1"}, {Label: "2"}, {Label: "3"}, {Label: "4"}, {Label: "5"},
		}},
		{Type: "tabs", Value: "a", Tabs: []pluginapi.Tab{{Value: "a", Label: "A"}}},
		{Type: "tabs", Value: "a", Tabs: []pluginapi.Tab{{Value: "a", Label: "A", ActionID: "x"}, {Value: "a", Label: "B", ActionID: "y"}}},
		{Type: "list", Items: []pluginapi.Item{{ID: "p", Actions: []pluginapi.ItemAction{{Label: "No action"}}}}},
		{Type: "list", Items: []pluginapi.Item{{ID: "p", Actions: []pluginapi.ItemAction{
			{ID: "1", Label: "1", ActionID: "a"}, {ID: "2", Label: "2", ActionID: "b"},
			{ID: "3", Label: "3", ActionID: "c"}, {ID: "4", Label: "4", ActionID: "d"},
			{ID: "5", Label: "5", ActionID: "e"},
		}}}},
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
	if err := validateView(pluginapi.View{Type: "chart", Series: []pluginapi.Series{{Label: "RX", Values: []float64{math.NaN()}}}}, 0, &viewStats{}); err == nil {
		t.Fatal("non-finite chart series value accepted")
	}
	if err := validateView(pluginapi.View{Type: "chart", Series: []pluginapi.Series{{Label: "bad\x00label"}}}, 0, &viewStats{}); err == nil {
		t.Fatal("control character in chart series label accepted")
	}
}
