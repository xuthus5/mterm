package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

var pluginRenderableViews = map[string]bool{
	"page": true, "section": true, "row": true, "stack": true, "card": true,
	"text": true, "markdown": true, "code": true, "log": true,
	"list": true, "table": true, "status": true, "progress": true, "badge": true,
	"form": true, "text_input": true, "textarea": true, "select": true, "switch": true, "number": true,
	"button": true, "toolbar": true, "confirm": true,
	"empty": true, "banner": true, "error": true,
}

type pluginRenderStats struct {
	nodes     int
	textBytes int
}

func validatePluginRenderView(v pluginapi.View, depth int, stats *pluginRenderStats) bool {
	stats.nodes++
	if stats.nodes > pluginapi.MaxUIViewNodes || depth > pluginapi.MaxUIViewDepth {
		return false
	}
	if !pluginRenderableViews[v.Type] {
		return false
	}
	addText := func(text string) bool {
		if !utf8.ValidString(text) {
			return false
		}
		for _, r := range text {
			if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
				return false
			}
		}
		stats.textBytes += len(text)
		return stats.textBytes <= pluginapi.MaxUITextBytes
	}
	for _, text := range []string{v.Text, v.Label, v.Description, v.Hint, v.Placeholder, v.Value, v.Tone, v.Language, v.ID, v.ActionID, v.Method} {
		if !addText(text) {
			return false
		}
	}
	for _, identifier := range []string{v.ID, v.ActionID, v.Method} {
		if strings.ContainsFunc(identifier, unicode.IsControl) {
			return false
		}
	}
	if len(v.MethodArgs) > 64<<10 || (len(v.MethodArgs) > 0 && !json.Valid(v.MethodArgs)) {
		return false
	}
	if len(v.ID) > 128 || len(v.ActionID) > 128 || len(v.Method) > 128 {
		return false
	}
	if math.IsNaN(v.Progress) || math.IsInf(v.Progress, 0) || math.IsNaN(v.Total) || math.IsInf(v.Total, 0) ||
		v.Progress < 0 || v.Progress > 100 || v.Total < 0 || (v.Total > 0 && v.Progress > v.Total) {
		return false
	}
	if v.Min != nil && (math.IsNaN(*v.Min) || math.IsInf(*v.Min, 0)) ||
		v.Max != nil && (math.IsNaN(*v.Max) || math.IsInf(*v.Max, 0)) ||
		v.Min != nil && v.Max != nil && *v.Min > *v.Max {
		return false
	}
	if len(v.Values) > 60 {
		return false
	}
	for _, value := range v.Values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	if len(v.Options) > 100 {
		return false
	}
	seenOptions := map[string]bool{}
	for _, option := range v.Options {
		if len(option.Value) > 256 || len(option.Label) > 256 || seenOptions[option.Value] || !addText(option.Value) || !addText(option.Label) {
			return false
		}
		seenOptions[option.Value] = true
	}
	for _, column := range v.Columns {
		if len(column.Label) > 4096 || !addText(column.Label) ||
			math.IsNaN(float64(column.Width)) || math.IsInf(float64(column.Width), 0) || column.Width < 0 || column.Width > 4096 ||
			math.IsNaN(float64(column.Grow)) || math.IsInf(float64(column.Grow), 0) || column.Grow < 0 || column.Grow > 100 {
			return false
		}
	}
	if v.Type == "table" {
		expectedColumns := len(v.Columns)
		if expectedColumns == 0 && len(v.Rows) > 0 {
			expectedColumns = len(v.Rows[0])
		}
		for _, row := range v.Rows {
			if len(row) != expectedColumns {
				return false
			}
			for _, cell := range row {
				if len(cell) > 4096 || !addText(cell) {
					return false
				}
			}
		}
	}
	if v.Type == "button" && v.ActionID == "" && v.Method == "" && !v.Disabled {
		return false
	}
	if v.Type == "select" && len(v.Options) == 0 {
		return false
	}
	if len(v.Items) > pluginapi.MaxListItems || len(v.Rows) > pluginapi.MaxListItems || len(v.Columns) > 32 || len(v.Children) > 256 {
		return false
	}
	for _, item := range v.Items {
		if strings.ContainsFunc(item.ID+item.ActionID, unicode.IsControl) {
			return false
		}
		if len(item.ID) > 128 || len(item.ActionID) > 128 || len(item.Fields) > 32 {
			return false
		}
		for _, text := range []string{item.ID, item.ActionID, item.Title, item.Subtitle, item.Description, item.Value, item.Badge, item.Tone} {
			if !addText(text) {
				return false
			}
		}
		for _, field := range item.Fields {
			if len(field.Label) > 128 || len(field.Value) > 4096 || !addText(field.Label) || !addText(field.Value) {
				return false
			}
		}
	}
	for _, child := range v.Children {
		if !validatePluginRenderView(child, depth+1, stats) {
			return false
		}
	}
	return true
}

func pluginViewHasAction(view pluginapi.View, actionID string) bool {
	if actionID == "" {
		return false
	}
	if view.ActionID == actionID || view.Method == actionID {
		return true
	}
	for _, item := range view.Items {
		if item.ActionID == actionID {
			return true
		}
	}
	for _, child := range view.Children {
		if pluginViewHasAction(child, actionID) {
			return true
		}
	}
	return false
}

func pluginViewPathIndices(path string) []int {
	path = strings.TrimPrefix(path, "v")
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return nil
	}
	parts := strings.Split(path, "/")
	indices := make([]int, 0, len(parts))
	for _, part := range parts {
		index, err := strconv.Atoi(part)
		if err != nil || index < 0 {
			return nil
		}
		indices = append(indices, index)
	}
	return indices
}

func (s *pluginDockState) peekView(indices []int) pluginapi.View {
	if s == nil || s.view == nil {
		return pluginapi.View{}
	}
	return pluginViewAtIndices(s.view.Peek(), indices)
}

func (s *pluginDockState) currentView(indices []int) pluginapi.View {
	if s == nil || s.view == nil {
		return pluginapi.View{}
	}
	return pluginViewAtIndices(s.view.Get(), indices)
}

func pluginViewAtIndices(root pluginapi.View, indices []int) pluginapi.View {
	current := root
	for _, index := range indices {
		if index < 0 || index >= len(current.Children) {
			return pluginapi.View{}
		}
		current = current.Children[index]
	}
	return current
}

func pluginAppendSignatureString(b *strings.Builder, value string) {
	b.WriteString(strconv.Itoa(len(value)))
	b.WriteByte(':')
	b.WriteString(value)
}

func pluginViewStructureSignature(root pluginapi.View) string {
	var b strings.Builder
	pluginWriteViewStructure(&b, root, 0)
	return b.String()
}

func pluginWriteViewStructure(b *strings.Builder, view pluginapi.View, depth int) {
	if depth > pluginapi.MaxUIViewDepth {
		b.WriteByte('!')
		return
	}
	pluginAppendSignatureString(b, view.Type)
	pluginAppendSignatureString(b, view.ID)
	switch view.Type {
	case "button":
		pluginAppendSignatureString(b, view.Tone)
	case "select":
		pluginWriteOptionsSignature(b, view.Options)
	case "text_input", "textarea", "number", "switch":
		pluginAppendSignatureString(b, view.Label)
		pluginAppendSignatureString(b, view.Placeholder)
	case "table":
		if len(view.Columns) == 0 && len(view.Rows) > 0 {
			fmt.Fprintf(b, "r%d;", len(view.Rows[0]))
		}
		for _, column := range view.Columns {
			pluginAppendSignatureString(b, column.Label)
			fmt.Fprintf(b, "%g/%g/", column.Width, column.Grow)
			pluginAppendSignatureString(b, column.Align)
		}
	}
	b.WriteByte('[')
	for _, child := range view.Children {
		pluginWriteViewStructure(b, child, depth+1)
	}
	b.WriteByte(']')
}

func pluginWriteOptionsSignature(b *strings.Builder, options []pluginapi.Option) {
	for _, option := range options {
		pluginAppendSignatureString(b, option.Value)
		pluginAppendSignatureString(b, option.Label)
	}
}

func pluginIntRange(count int) []int {
	if count <= 0 {
		return nil
	}
	out := make([]int, count)
	for i := range out {
		out[i] = i
	}
	return out
}

func (s *pluginDockState) peekListItemAt(base []int, index int) (pluginapi.Item, bool) {
	view := s.peekView(base)
	if index < 0 || index >= len(view.Items) {
		return pluginapi.Item{}, false
	}
	return view.Items[index], true
}

func (s *pluginDockState) currentListItemAt(base []int, index int) (pluginapi.Item, bool) {
	view := s.currentView(base)
	if index < 0 || index >= len(view.Items) {
		return pluginapi.Item{}, false
	}
	return view.Items[index], true
}

func pluginListItemShape(item pluginapi.Item) string {
	return fmt.Sprintf("action=%t;checked=%t;badge=%t;subtitle=%t;description=%t;fields=%d",
		item.ActionID != "", item.Checked, item.Badge != "", item.Subtitle != "", item.Description != "", len(item.Fields))
}

func pluginListItemTitle(item pluginapi.Item) string {
	if item.Title != "" {
		return item.Title
	}
	return item.Value
}

func pluginDockLogLines(text string) []string {
	lines := strings.Split(text, "\n")
	if len(lines) > 300 {
		lines = lines[len(lines)-300:]
	}
	return lines
}

func pluginReactiveBanner(text func() string, color func() s.Color, icon *ui.SVG, typ pluginTypography) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		s.Padding(8, 10), s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1),
		s.Dynamic(func() s.Attr { return s.BorderColor(color()) })).Children(func() {
		ui.Icon(icon).Style(iconStyle(13), s.NoShrink(true), s.Dynamic(func() s.Attr { return s.TextColor(color()) }))
		ui.Text(text).Tooltip(text).Style(listGrowCellStyle(1, 0, typ.style(typ.meta)),
			s.Dynamic(func() s.Attr { return s.TextColor(color()) })).TooltipTruncated()
	})
}

type pluginSparkPoint struct {
	X float32
	Y float32
}

func pluginSparklinePoints(values []float64, width, height float32) []pluginSparkPoint {
	if len(values) < 2 || width <= 0 || height <= 0 || math.IsNaN(float64(width)) || math.IsInf(float64(width), 0) ||
		math.IsNaN(float64(height)) || math.IsInf(float64(height), 0) {
		return nil
	}
	if len(values) > 60 {
		values = values[len(values)-60:]
	}
	clean := make([]float64, 0, len(values))
	for _, value := range values {
		if !math.IsNaN(value) && !math.IsInf(value, 0) {
			clean = append(clean, value)
		}
	}
	if len(clean) < 2 {
		return nil
	}
	minimum, maximum := clean[0], clean[0]
	for _, value := range clean[1:] {
		if value < minimum {
			minimum = value
		}
		if value > maximum {
			maximum = value
		}
	}
	points := make([]pluginSparkPoint, len(clean))
	span := maximum - minimum
	if math.IsNaN(span) || math.IsInf(span, 0) {
		return nil
	}
	for i, value := range clean {
		ratio := float64(0.5)
		if span > 0 {
			ratio = (value - minimum) / span
		}
		x := float32(0)
		if len(clean) > 1 {
			x = float32(i) * width / float32(len(clean)-1)
		}
		y := height - float32(ratio)*height
		points[i] = pluginSparkPoint{X: x, Y: y}
	}
	return points
}

func (a *app) pluginDockChanged() {
	if a == nil || a.plugins == nil {
		return
	}
	a.plugins.dockRev.Set(a.plugins.dockRev.Peek() + 1)
}

func (a *app) pluginContributionActive(id string) bool {
	for _, contribution := range a.plugins.toolbar.Peek() {
		if contribution.PluginID == id {
			return true
		}
	}
	return false
}

func (a *app) pluginToolbarContributionByID(id string) (application.PluginContribution, bool) {
	for _, contribution := range a.plugins.toolbar.Peek() {
		if contribution.PluginID == id {
			return contribution, true
		}
	}
	return application.PluginContribution{}, false
}

func (a *app) activatePluginContribution(sessionKey string, contribution application.PluginContribution) {
	if contribution.Entry.Surface == plugin.SurfaceWindow {
		if status, ok := a.pluginStatusByID(contribution.PluginID); ok {
			a.openPluginOwnWindow(status)
		}
		return
	}
	a.openPluginDock(sessionKey, contribution)
}

func (a *app) openPluginDock(sessionKey string, contribution application.PluginContribution) {
	if a == nil || a.plugins == nil || sessionKey == "" {
		return
	}
	mode := "plugin:" + contribution.PluginID
	if current := a.sessionDockMode[sessionKey]; current != "" && current != mode {
		a.pluginPauseDock(sessionKey)
	}
	key := a.pluginDockKey(sessionKey, contribution.PluginID)
	state := a.plugins.docks[key]
	if state == nil {
		state = &pluginDockState{
			key: key, pluginID: contribution.PluginID, entryID: contribution.Entry.ID,
			pluginName: contribution.PluginName, scope: contribution.Entry.Scope,
			formControls: map[string]*pluginFormControl{},
		}
		state.ensureReactiveState()
		a.plugins.docks[key] = state
	}
	state.entryID = contribution.Entry.ID
	state.pluginName = contribution.PluginName
	state.scope = contribution.Entry.Scope
	a.sessionDockMode[sessionKey] = mode
	a.touchFilePanelLayout()
	state.paused = false
	if state.hasResponse {
		a.pluginDockChanged()
		if state.response.View.RefreshMs > 0 {
			a.schedulePluginDockRefresh(state, time.Duration(state.response.View.RefreshMs)*time.Millisecond)
		}
		a.refreshPluginDock(state)
		return
	}
	a.loadPluginDock(state)
}

func (a *app) loadPluginDock(state *pluginDockState) {
	if state == nil || state.loading {
		return
	}
	state.ensureReactiveState()
	if a.services == nil || a.services.Plugins == nil {
		state.err = uiPluginDockError + uiPluginSessionUnavailable
		state.syncReactiveState()
		return
	}
	state.loading = true
	state.err = ""
	state.syncReactiveState()
	seq := state.refreshSeq
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	state.cancelRequest = cancel
	service := a.services.Plugins
	pluginID, entryID := state.pluginID, state.entryID
	session := a.pluginSessionForDock(state)
	go func() {
		response, err := service.Open(ctx, pluginID, entryID, session)
		cancel()
		a.onMain(func() {
			if a.plugins.docks[state.key] != state || state.refreshSeq != seq {
				return
			}
			state.cancelRequest = nil
			state.loading = false
			if err != nil {
				state.err = uiPluginDockError + pluginErrorText("PLG-RPC", err)
				state.syncReactiveState()
				return
			}
			a.pluginDockReceiveResponse(state, response)
		})
	}()
}

func (a *app) pluginDockReceiveResponse(state *pluginDockState, response pluginapi.UIResponse) {
	if state == nil {
		return
	}
	stats := &pluginRenderStats{}
	if !validatePluginRenderView(response.View, 0, stats) {
		state.loading = false
		state.refreshing = false
		state.err = uiPluginDockError + uiPluginManifestInvalid
		state.syncReactiveState()
		return
	}
	a.pluginDockApplyResponse(state, response)
}

func (a *app) closePluginDock(sessionKey string) {
	mode := a.sessionDockMode[sessionKey]
	if !strings.HasPrefix(mode, "plugin:") {
		return
	}
	a.pluginPauseDock(sessionKey)
	fallback := a.fallbackBuiltInDockMode(sessionKey)
	if fallback == "" {
		delete(a.sessionDockMode, sessionKey)
	} else {
		a.sessionDockMode[sessionKey] = fallback
	}
	a.touchFilePanelLayout()
	a.pluginDockChanged()
}

func (a *app) pluginDockPanel(sessionKey, pluginID string) {
	state := a.pluginDockState(sessionKey, pluginID)
	if state == nil {
		return
	}
	state.ensureReactiveState()
	typ := a.pluginTypography()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Background(s.Palette.Surface)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Height(36),
			s.Padding(0, 10), s.Gap(6), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			if contribution, ok := a.pluginToolbarContributionByID(pluginID); ok && len(contribution.Icon) > 0 {
				pluginIconBytes(contribution.Icon, contribution.IconMIME, state.pluginName, 16)
			} else {
				pluginIconBytes(nil, "", state.pluginName, 16)
			}
			ui.Text(a.pluginDockPanelTitle(state)).Tooltip(a.pluginDockPanelTitle(state)).Style(listGrowCellStyle(1, 0,
				typ.style(typ.control, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))).TooltipTruncated()
			ui.Text(uiPluginWaiting).Hidden(func() bool {
				status := state.status.Get()
				return !(status.refreshing && status.hasResponse)
			}).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
			ui.Button("").Label(uiPluginDockRefresh).Tooltip(uiPluginDockRefresh).Style(pluginDockIconButtonStyle()).OnClick(func() {
				a.refreshPluginDock(state)
			}).Children(func() { ui.Icon(iconRefresh).Style(iconStyle(13)) })
			ui.Button("").Label(uiPluginDockClose).Tooltip(uiPluginDockClose).Style(pluginDockIconButtonStyle()).OnClick(func() {
				a.closePluginDock(sessionKey)
			}).Children(func() { ui.Icon(iconX).Style(iconStyle(13)) })
		})
		a.pluginDockScrollContent(state, typ)
		a.pluginDockEmptyState(state, typ)
	})
}

func (a *app) pluginDockScrollContent(state *pluginDockState, typ pluginTypography) {
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).TrackScroll(state.scroll).
		Hidden(func() bool { return !state.status.Get().hasResponse }).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(8)).Children(func() {
			pluginReactiveBanner(func() string { return state.status.Get().err }, func() s.Color {
				return s.Palette.Danger
			}, iconInfo, typ).Hidden(func() bool { return state.status.Get().err == "" })
			ui.DynamicOnFunc(func() string {
				return pluginViewStructureSignature(state.view.Get())
			}, func(_ string) {
				a.pluginDockRenderView(state, state.peekView(nil), "v", 0, false)
			}, func(a, b string) bool { return a == b })
		})
	})
}

func (a *app) pluginDockEmptyState(state *pluginDockState, typ pluginTypography) {
	errorVisible := func() bool {
		status := state.status.Get()
		return !status.loading && status.err != ""
	}
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).
		Hidden(func() bool { return state.status.Get().hasResponse }).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
			ui.Text(uiPluginDockLoading).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted)))
		}).Hidden(errorVisible)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(10)).Children(func() {
			pluginReactiveBanner(func() string { return state.status.Get().err }, func() s.Color {
				return s.Palette.Danger
			}, iconInfo, typ)
			ui.Button(uiPluginRetry).Label(uiPluginRetry).OnClick(func() { a.loadPluginDock(state) })
		}).Hidden(func() bool { return !errorVisible() })
	})
}

func (a *app) pluginSessionDockTab(sessionKey, pluginID string) {
	state := a.pluginDockState(sessionKey, pluginID)
	if state == nil {
		contribution, _ := a.pluginToolbarContributionByID(pluginID)
		state = &pluginDockState{pluginID: pluginID, pluginName: contribution.PluginName}
	}
	typ := a.pluginTypography()
	name := a.pluginDockPanelTitle(state)
	ui.Button("").Label(name).Tooltip(name).Style(s.Of(
		s.Height(24), s.Padding(0, 7), s.Gap(4), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Radius(4), s.BorderWidth(0), s.Background(s.Palette.SurfacePressed),
		s.TextColor(s.Palette.Text), s.NoShrink(true), s.Cursor(s.CursorPointer),
	)).OnClick(func() {
		if contribution, ok := a.pluginToolbarContributionByID(pluginID); ok {
			a.openPluginDock(sessionKey, contribution)
		}
	}).Children(func() {
		if contribution, ok := a.pluginToolbarContributionByID(pluginID); ok && len(contribution.Icon) > 0 {
			pluginIconBytes(contribution.Icon, contribution.IconMIME, name, 12)
		} else {
			ui.Icon(iconPlugins).Style(iconStyle(11))
		}
		ui.Text(name).Style(listGrowCellStyle(1, 96, typ.style(typ.meta, s.TextColor(s.Palette.Text))))
	})
}

func pluginDockIconButtonStyle() s.Attr {
	return s.Of(s.Width(24), s.Height(24), s.Padding(0), s.NoShrink(true), s.Radius(4),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))
}

func (a *app) sessionPluginToolbar(tab tabItem) {
	if a == nil || a.plugins == nil {
		return
	}
	paneKey := tab.activePane()
	ui.Dynamic(func() {
		contributions := a.plugins.toolbar.Get()
		if len(contributions) == 0 {
			return
		}
		winW := a.winW.Get()
		side := a.sideW.Get()
		if a.collapsed.Get() {
			side = 40
		}
		available := winW - side - 390
		slots := int(available / 32)
		if slots < 0 {
			slots = 0
		}
		visible := len(contributions)
		overflow := false
		if visible > slots {
			overflow = true
			visible = slots - 1
			if visible < 0 {
				visible = 0
			}
		}
		if visible > len(contributions) {
			visible = len(contributions)
		}
		for i := 0; i < visible; i++ {
			a.pluginToolbarButton(paneKey, contributions[i])
		}
		if overflow || visible < len(contributions) {
			ui.Button("").Label(uiPluginMorePlugins).Tooltip(uiPluginMorePlugins).Style(s.Of(
				s.Width(28), s.Height(28), s.Padding(0), s.NoShrink(true), s.Radius(3),
				s.Align(s.Center), s.Justify(s.Center), s.Background(s.Transparent), s.BorderWidth(0),
				s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
			)).PopoverMenuButton(func(m *ui.Menu) {
				for _, contribution := range contributions {
					contribution := contribution
					m.Item(contribution.PluginName + " · " + contribution.Entry.Label).OnClick(func() {
						a.activatePluginContribution(paneKey, contribution)
					})
				}
			}).Children(func() {
				ui.Icon(iconPlugins).Style(iconStyle(15))
			})
		}
	})
}

func (a *app) pluginToolbarButton(paneKey string, contribution application.PluginContribution) {
	active := a.sessionDockMode[paneKey] == "plugin:"+contribution.PluginID
	label := contribution.PluginName
	if label == "" {
		label = contribution.Entry.Label
	}
	tooltip := label
	if contribution.Entry.Label != "" && contribution.Entry.Label != label {
		tooltip = label + " · " + contribution.Entry.Label
	}
	button := ui.Button("").Label(label).Tooltip(tooltip).Style(s.Of(
		s.Width(28), s.Height(28), s.Padding(0), s.NoShrink(true), s.Radius(3),
		s.Align(s.Center), s.Justify(s.Center), s.Background(s.Transparent), s.BorderWidth(0),
		s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Checked(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)).Checked(active)
	if contribution.Entry.Surface == plugin.SurfaceMenu {
		button = button.PopoverMenuButton(func(m *ui.Menu) {
			m.Item(uiPluginMenuOpen).OnClick(func() { a.openPluginDock(paneKey, contribution) })
		})
	} else {
		button = button.OnClick(func() { a.activatePluginContribution(paneKey, contribution) })
	}
	button.Children(func() {
		if len(contribution.Icon) == 0 {
			pluginIconBytes(nil, "", label, 18)
		} else {
			pluginIconBytes(contribution.Icon, contribution.IconMIME, label, 18)
		}
		if contribution.HasError {
			ui.Box().Label(uiPluginBadgeError).Tooltip(uiPluginBadgeError).Style(s.Of(
				s.Width(5), s.Height(5), s.Radius(999), s.Background(s.Palette.Danger),
				s.Position(s.Absolute), s.Top(3), s.Right(3),
			))
		} else if contribution.HasUpdate {
			ui.Box().Label(uiPluginBadgeUpdate).Tooltip(uiPluginBadgeUpdate).Style(s.Of(
				s.Width(5), s.Height(5), s.Radius(999), s.Background(s.Palette.Accent),
				s.Position(s.Absolute), s.Top(3), s.Right(3),
			))
		}
	})
}

func (a *app) sendPluginDockEvent(state *pluginDockState, event pluginapi.UIEvent) {
	if state == nil || a.services == nil || a.services.Plugins == nil {
		return
	}
	a.stopPluginDockRefresh(state)
	state.refreshing = true
	state.err = ""
	state.paused = false
	state.syncReactiveState()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	state.cancelRequest = cancel
	seq := state.refreshSeq
	service := a.services.Plugins
	pluginID, entryID := state.pluginID, state.entryID
	session := a.pluginSessionForDock(state)
	eventCopy := event
	go func() {
		response, err := service.Event(ctx, pluginID, entryID, session, eventCopy)
		cancel()
		a.onMain(func() {
			if a.services == nil || a.plugins == nil || a.plugins.docks[state.key] != state || state.refreshSeq != seq {
				return
			}
			state.refreshing = false
			state.cancelRequest = nil
			if err != nil {
				state.err = pluginErrorText("PLG-DOCK", err)
				state.syncReactiveState()
				if state.response.View.RefreshMs > 0 && !state.paused && a.pluginDockStateVisible(state) {
					delay := time.Duration(state.response.View.RefreshMs) * time.Millisecond
					if delay < 2*time.Second {
						delay = 2 * time.Second
					}
					a.schedulePluginDockRefresh(state, delay)
				}
				return
			}
			if response.CloseOnOK {
				state.err = ""
				state.refreshing = false
				state.syncReactiveState()
				a.closePluginDock(state.key.sessionKey)
				return
			}
			a.pluginDockReceiveResponse(state, response)
		})
	}()
}

func (a *app) pluginDockAction(state *pluginDockState, actionID string, extra map[string]any) {
	if state == nil || actionID == "" {
		return
	}
	if !pluginViewHasAction(state.response.View, actionID) {
		state.err = uiPluginActionUnknown
		state.syncReactiveState()
		return
	}
	values, err := collectPluginFormValues(state)
	if err != nil {
		state.err = pluginErrorText("PLG-DOCK", err)
		state.syncReactiveState()
		return
	}
	payload := map[string]any{"actionId": actionID}
	if len(values) > 0 {
		payload["values"] = values
	}
	for key, value := range extra {
		payload[key] = value
	}
	a.sendPluginDockEvent(state, pluginapi.UIEvent{
		EventID: fmt.Sprintf("pevt-%d", time.Now().UnixNano()),
		Kind:    "action", Action: actionID, Value: encodePluginEventValue(payload),
	})
}

func (a *app) pluginDockRefreshAction(state *pluginDockState) {
	if state == nil {
		return
	}
	a.sendPluginDockEvent(state, pluginapi.UIEvent{
		EventID: fmt.Sprintf("pevt-%d", time.Now().UnixNano()), Kind: "action", Action: "refresh",
	})
}

func (a *app) pluginDockRenderView(state *pluginDockState, view pluginapi.View, path string, depth int, inForm bool) {
	if state == nil || depth > pluginapi.MaxUIViewDepth {
		return
	}
	loc := pluginViewPathIndices(path)
	current := func() pluginapi.View { return state.currentView(loc) }
	typ := a.pluginTypography()
	children := func(childInForm bool) {
		for i, child := range view.Children {
			a.pluginDockRenderView(state, child, fmt.Sprintf("%s/%d", path, i), depth+1, childInForm)
		}
	}
	switch view.Type {
	case "page", "stack", "section", "card", "form", "confirm":
		attrs := []s.Attr{s.Width(s.Fill), s.MinWidth(0), s.Direction(s.Vertical), s.Gap(8)}
		if view.Type == "card" || view.Type == "confirm" {
			attrs = append(attrs, s.Padding(10), s.Background(s.Palette.Surface),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(7))
		}
		ui.Column().Style(s.Of(attrs...)).Children(func() {
			if view.Type == "section" {
				sectionLabel := func() string {
					value := current()
					if value.Label != "" {
						return value.Label
					}
					return value.Text
				}
				ui.Text(sectionLabel).Hidden(func() bool { return sectionLabel() == "" }).
					Style(typ.style(typ.heading, s.FontWeight(s.Semibold), s.Wrap(true)))
			}
			ui.Text(func() string { return current().Description }).Hidden(func() bool { return current().Description == "" }).
				Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
			children(inForm || view.Type == "form")
		})
	case "row", "toolbar":
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			children(inForm)
		})
	case "text", "badge":
		if view.Type == "badge" {
			color := func() s.Color { return pluginToneColor(current().Tone) }
			text := func() string { return current().Text }
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Dynamic(func() s.Attr { return dot(color()) }))
				ui.Text(text).Tooltip(text).Style(listGrowCellStyle(1, 0,
					typ.style(typ.meta, s.FontWeight(s.Medium))), s.Dynamic(func() s.Attr { return s.TextColor(color()) })).TooltipTruncated()
			})
			return
		}
		text := func() string {
			value := current()
			if value.Text != "" {
				return value.Text
			}
			return value.Label
		}
		ui.Text(func() string { return current().Label }).Hidden(func() bool {
			value := current()
			return !(value.Label != "" && value.Text != "" && value.Label != value.Text)
		}).Style(typ.style(typ.meta, s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		ui.Text(text).Hidden(func() bool { return text() == "" }).
			Style(typ.style(typ.body, s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
		ui.Text(func() string { return current().Hint }).Hidden(func() bool { return current().Hint == "" }).
			Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
	case "markdown":
		a.pluginDockMarkdown(state, loc, typ)
	case "code":
		caption := func() string {
			value := current()
			if value.Language != "" {
				return value.Language
			}
			return value.Label
		}
		ui.Text(caption).Hidden(func() bool { return caption() == "" }).
			Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
		ui.ScrollView().Style(s.Width(s.Fill), s.Padding(8), s.Background(s.Palette.Background),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
			ui.Text(func() string { return current().Text }).Style(typ.style(typ.meta, mono, s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
		})
	case "log":
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(180), s.Padding(8), s.Background(s.Palette.Background),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
			lines := ui.NewMemoFunc(func() []string {
				return pluginDockLogLines(current().Text)
			}, func(a, b []string) bool { return slices.Equal(a, b) })
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.For(func() []int { return pluginIntRange(len(lines.Get())) }, func(index int) int { return index }, func(index int) {
					line := func() string {
						all := lines.Get()
						if index < len(all) {
							return all[index]
						}
						return ""
					}
					ui.Text(line).Tooltip(line).Style(typ.style(typ.meta, mono, s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
				})
			})
		})
	case "list":
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
			listLabel := func() string {
				value := current()
				if value.Label != "" {
					return value.Label
				}
				return value.Text
			}
			ui.Text(listLabel).Hidden(func() bool { return listLabel() == "" }).
				Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
			ui.For(func() []int { return pluginIntRange(len(state.currentView(loc).Items)) }, func(index int) int { return index }, func(index int) {
				ui.DynamicOnFunc(func() string {
					item, ok := state.currentListItemAt(loc, index)
					if !ok {
						return ""
					}
					return pluginListItemShape(item)
				}, func(_ string) {
					item, ok := state.peekListItemAt(loc, index)
					if !ok {
						return
					}
					a.pluginDockListItem(state, loc, index, item, typ)
				}, func(a, b string) bool { return a == b })
			})
		})
	case "table":
		a.pluginDockTableView(state, view, loc, typ)
	case "status":
		color := func() s.Color { return pluginToneColor(current().Tone) }
		text := func() string {
			value := current()
			if value.Text != "" {
				return value.Text
			}
			return value.Label
		}
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(8, 10),
			s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1),
			s.Dynamic(func() s.Attr { return s.BorderColor(color()) })).Children(func() {
			ui.Box().Style(s.Dynamic(func() s.Attr { return dot(color()) }))
			ui.Text(text).Tooltip(text).Style(listGrowCellStyle(1, 0, typ.style(typ.body)),
				s.Dynamic(func() s.Attr { return s.TextColor(color()) })).TooltipTruncated()
		})
	case "progress":
		label := func() string {
			value := current()
			if value.Label != "" {
				return value.Label
			}
			return value.Text
		}
		progressValue := func() float64 {
			value := current()
			percent := value.Progress
			if value.Total > 0 {
				percent = value.Progress / value.Total * 100
			}
			return max(0, min(100, percent)) / 100
		}
		description := func() string { return current().Description }
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			ui.Text(label).Hidden(func() bool { return label() == "" }).
				Style(typ.style(typ.meta, s.TextColor(s.Palette.Text)))
			ui.ProgressBar(progressValue)
			ui.Text(description).Hidden(func() bool { return description() == "" }).
				Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
			trendLabel := func() string {
				if labelText := label(); labelText != "" {
					return labelText + " · " + uiPluginTrend
				}
				return uiPluginTrend
			}
			trend := ui.Box().Label(trendLabel).Tooltip(trendLabel).
				Hidden(func() bool { return len(current().Values) < 2 }).
				Style(s.Width(s.Fill), s.Height(26), s.Background(s.Palette.Background),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(4))
			trend.Draw(func(p *ui.Painter, r ui.Rect) {
				value := state.peekView(loc)
				points := pluginSparklinePoints(value.Values, r.W-4, r.H-6)
				if len(points) < 2 {
					return
				}
				color := pluginDockTrendColor(value.Tone)
				for i := 1; i < len(points); i++ {
					p.Line(r.X+2+points[i-1].X, r.Y+3+points[i-1].Y, r.X+2+points[i].X, r.Y+3+points[i].Y, 1.5, color)
				}
			})
			ui.Effect(func() {
				_ = state.view.Get()
				trend.Repaint()
			})
		})
	case "text_input", "textarea", "select", "switch", "number":
		ctrl := a.pluginDockFormControl(state, path, view)
		a.pluginDockFormField(state, ctrl, view, path, typ)
	case "button":
		buttonLabel := func() string { return current().Label }
		var button ui.Element
		if view.Tone == "primary" {
			button = ui.PrimaryButton(buttonLabel)
		} else {
			button = ui.Button(buttonLabel)
		}
		button = button.Label(buttonLabel).Tooltip(func() string { return pluginViewTooltip(current()) }).
			Disabled(func() bool { return current().Disabled })
		if view.Tone == "danger" {
			button = button.Style(s.Of(s.Background(s.Palette.Danger), s.BorderWidth(0), s.TextColor(a.appTokens().OnDanger)))
		}
		button.OnClick(func() {
			value := current()
			actionID := value.ActionID
			methodAction := false
			if actionID == "" {
				actionID = value.Method
				methodAction = actionID != ""
			}
			if actionID == "" {
				return
			}
			if methodAction {
				a.sendPluginDockEvent(state, pluginapi.UIEvent{
					EventID: fmt.Sprintf("pevt-%d", time.Now().UnixNano()),
					Kind:    "action", Action: actionID, Value: append(json.RawMessage(nil), value.MethodArgs...),
				})
				return
			}
			a.pluginDockAction(state, actionID, nil)
		})
	case "empty":
		text := func() string {
			value := current()
			if value.Text != "" {
				return value.Text
			}
			return value.Label
		}
		ui.Column().Style(s.Width(s.Fill), s.Padding(18), s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
			ui.Text(text).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		})
	case "banner", "error":
		text := func() string {
			value := current()
			if value.Label != "" {
				return value.Label
			}
			return value.Text
		}
		color := func() s.Color {
			value := current()
			if value.Type == "error" {
				return s.Palette.Danger
			}
			return pluginToneColor(value.Tone)
		}
		pluginReactiveBanner(text, color, iconInfo, typ).Hidden(func() bool { return strings.TrimSpace(text()) == "" })
	default:
		pluginBanner(uiPluginManifestInvalid, s.Palette.Danger, iconInfo, typ)
	}
}

func pluginViewTooltip(v pluginapi.View) string {
	if v.Hint != "" {
		return v.Hint
	}
	return v.Label
}

func pluginToneColor(tone string) s.Color {
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "success", "ok", "positive":
		return s.Palette.Success
	case "warning", "warn":
		return s.Palette.Warning
	case "danger", "error", "critical":
		return s.Palette.Danger
	case "accent", "info", "primary":
		return s.Palette.Accent
	default:
		return s.Palette.TextMuted
	}
}

func (a *app) pluginDockListItem(state *pluginDockState, listLoc []int, index int, item pluginapi.Item, typ pluginTypography) {
	currentItem := func() pluginapi.Item {
		value, ok := state.currentListItemAt(listLoc, index)
		if !ok {
			return pluginapi.Item{}
		}
		return value
	}
	title := func() string { return pluginListItemTitle(currentItem()) }
	content := func() {
		ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
			if item.Checked {
				ui.Box().Style(dot(s.Palette.Success))
			}
			ui.Text(title).Tooltip(title).Style(listGrowCellStyle(1, 0,
				typ.style(typ.body, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))).TooltipTruncated()
			if item.Badge != "" {
				badge := func() string { return currentItem().Badge }
				ui.Text(badge).Tooltip(badge).Style(listFixedCellStyle(78, typ.style(typ.meta)),
					s.Dynamic(func() s.Attr { return s.TextColor(pluginToneColor(currentItem().Tone)) })).TooltipTruncated()
			}
		})
		if item.Subtitle != "" {
			subtitle := func() string { return currentItem().Subtitle }
			ui.Text(subtitle).Tooltip(subtitle).Style(listGrowCellStyle(1, 0,
				typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
		}
		if item.Description != "" {
			description := func() string { return currentItem().Description }
			ui.Text(description).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
		}
		if len(item.Fields) > 0 {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for fieldIndex := range item.Fields {
					fieldIndex := fieldIndex
					field := func() pluginapi.ItemField {
						value := currentItem()
						if fieldIndex < len(value.Fields) {
							return value.Fields[fieldIndex]
						}
						return pluginapi.ItemField{}
					}
					ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
						fieldLabel := func() string { return field().Label }
						fieldValue := func() string { return field().Value }
						ui.Text(fieldLabel).Style(listFixedCellStyle(92, typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))).Tooltip(fieldLabel)
						ui.Text(fieldValue).Tooltip(fieldValue).Style(listGrowCellStyle(1, 0,
							typ.style(typ.meta, s.TextColor(s.Palette.Text)))).TooltipTruncated()
					})
				}
			})
		}
	}
	if item.ActionID != "" {
		ui.Button("").Label(title).Tooltip(title).Disabled(func() bool { return currentItem().Disabled }).Style(s.Of(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Direction(s.Vertical), s.Align(s.Start), s.Justify(s.Start),
			s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
		)).OnClick(func() {
			value := currentItem()
			if value.ActionID == "" || value.Disabled {
				return
			}
			a.pluginDockAction(state, value.ActionID, map[string]any{"itemId": value.ID})
		}).Children(func() { content() })
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(8, 10), s.Gap(3),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
		content()
	})
}

func (a *app) pluginDockTableView(state *pluginDockState, view pluginapi.View, loc []int, typ pluginTypography) {
	label := func() string { return state.currentView(loc).Label }
	ui.Text(label).Hidden(func() bool { return label() == "" }).
		Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
	columns := view.Columns
	if len(columns) == 0 {
		if len(view.Rows) == 0 {
			return
		}
		columns = make([]pluginapi.Column, len(view.Rows[0]))
		for i := range columns {
			columns[i] = pluginapi.Column{Grow: 1}
		}
	}
	fixedTotal := float32(0)
	growCount := 0
	for _, col := range columns {
		if col.Width > 0 {
			fixedTotal += col.Width
		} else {
			growCount++
		}
	}
	minWidth := fixedTotal + float32(growCount)*80
	tableWidth := func() float32 {
		panelWidth := a.filePanelW.Peek()
		if panelWidth < 280 {
			panelWidth = 280
		}
		if panelWidth > 720 {
			panelWidth = 720
		}
		width := panelWidth - 28
		if tableMinWidth := minWidth; width < tableMinWidth {
			width = tableMinWidth
		}
		if width < 240 {
			width = 240
		}
		return width
	}
	cell := func(col pluginapi.Column, text func() string, header bool) {
		size := typ.meta
		weight := s.Regular
		if header {
			weight = s.Medium
		}
		attrs := []s.Attr{typ.style(size, s.FontWeight(weight), s.TextColor(s.Palette.Text))}
		if strings.EqualFold(col.Align, "right") {
			attrs = append(attrs, s.TextAlign(s.End))
		}
		if col.Width > 0 {
			ui.Text(text).Tooltip(text).Style(listFixedCellStyle(col.Width, attrs...)).TooltipTruncated()
		} else {
			grow := col.Grow
			if grow <= 0 {
				grow = 1
			}
			ui.Text(text).Tooltip(text).Style(listGrowCellStyle(grow, 0, attrs...)).TooltipTruncated()
		}
	}
	ui.ScrollView().Style(s.Width(s.Fill), s.Overflow(s.ScrollX)).Children(func() {
		ui.Column().Style(s.Width(tableWidth), s.MinWidth(0), s.Gap(0), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
			ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
				s.Padding(5, 8), s.Background(s.Palette.Background), s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(s.Palette.Border))).Children(func() {
				for _, col := range columns {
					col := col
					cell(col, func() string { return col.Label }, true)
				}
			})
			ui.For(func() []int {
				return pluginIntRange(len(state.currentView(loc).Rows))
			}, func(index int) int { return index }, func(rowIndex int) {
				ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
					s.Padding(5, 8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))).Children(func() {
					for colIndex, col := range columns {
						value := func() string {
							current := state.currentView(loc)
							if rowIndex < len(current.Rows) && colIndex < len(current.Rows[rowIndex]) {
								return current.Rows[rowIndex][colIndex]
							}
							return ""
						}
						cell(col, value, false)
					}
				})
			})
		})
	})
}

func (a *app) pluginDockFormControl(state *pluginDockState, path string, view pluginapi.View) *pluginFormControl {
	if state.formControls == nil {
		state.formControls = map[string]*pluginFormControl{}
	}
	key := path + ":" + view.ID
	if ctrl := state.formControls[key]; ctrl != nil && ctrl.kind == view.Type {
		if view.Type == "select" {
			ctrl.selectOptions = append(ctrl.selectOptions[:0], view.Options...)
			if !pluginSelectHasValue(view.Options, ctrl.text.Peek()) {
				ctrl.text.Set(view.Value)
			}
		}
		return ctrl
	}
	ctrl := &pluginFormControl{kind: view.Type, id: view.ID}
	switch view.Type {
	case "switch":
		ctrl.boolean = ui.NewSignal(view.Checked)
	case "text_input", "textarea", "number":
		value := view.Value
		if view.Type == "number" && value == "" && view.Number != nil {
			value = strconv.FormatFloat(*view.Number, 'f', -1, 64)
		}
		ctrl.text = ui.NewSignal(value)
	case "select":
		ctrl.text = ui.NewSignal(view.Value)
		ctrl.selectOptions = append([]pluginapi.Option(nil), view.Options...)
	}
	state.formControls[key] = ctrl
	return ctrl
}

func pluginSelectHasValue(options []pluginapi.Option, value string) bool {
	for _, option := range options {
		if option.Value == value {
			return true
		}
	}
	return false
}

func (a *app) pluginDockFormField(state *pluginDockState, ctrl *pluginFormControl, view pluginapi.View, path string, typ pluginTypography) {
	loc := pluginViewPathIndices(path)
	disabled := func() bool { return state.currentView(loc).Disabled }
	label := view.Label
	if label == "" {
		label = view.ID
	}
	if label == "" {
		label = view.Placeholder
	}
	if label == "" {
		label = view.Type
	}
	switch ctrl.kind {
	case "switch":
		ui.Switch(ctrl.boolean, label).Label(label).Disabled(disabled)
	case "textarea":
		ui.TextArea(ctrl.text).Lines(2, 6).Placeholder(view.Placeholder).Label(label).
			Style(s.Width(s.Fill), s.MinHeight(54)).Disabled(disabled)
	case "select":
		values := make([]string, 0, len(ctrl.selectOptions))
		labels := map[string]string{}
		for _, option := range ctrl.selectOptions {
			values = append(values, option.Value)
			labels[option.Value] = option.Label
		}
		ui.SelectNamed(ctrl.text, values, func(value string) string {
			if value == "" {
				return uiPluginSelectPlaceholder
			}
			if label, ok := labels[value]; ok && label != "" {
				return label
			}
			return value
		}).Label(label).Style(s.Width(s.Fill), s.Height(30)).Disabled(disabled)
	default:
		ui.TextInput(ctrl.text).Placeholder(view.Placeholder).Label(label).
			Style(s.Width(s.Fill), s.Height(30)).Disabled(disabled)
	}
	text := func() string {
		value := state.currentView(loc)
		if value.Description != "" {
			return value.Description
		}
		return value.Hint
	}
	ui.Text(text).Hidden(func() bool { return text() == "" }).
		Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
}

func pluginDockTrendColor(tone string) s.Color {
	if strings.TrimSpace(tone) == "" {
		return s.Palette.Accent
	}
	return pluginToneColor(tone)
}

func (a *app) pluginDockMarkdown(state *pluginDockState, loc []int, typ pluginTypography) {
	theme := markdown.DefaultTheme(a.theme())
	theme.Font = typ.family
	theme.FontSize = typ.meta
	theme.CodeFont = monoFontFamily
	options := &markdown.Options{
		Theme: theme, PreserveLineBreaks: true,
		OnLink: func(dest string) bool {
			if strings.HasPrefix(dest, "#") {
				return false
			}
			a.openPluginLink(state.pluginID, dest)
			return true
		},
	}
	ui.ScrollView().Style(s.Width(s.Fill), s.Padding(8), s.Radius(6), s.Background(s.Palette.Background),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		markdown.View(func() string {
			return pluginTrimMarkdown(state.currentView(loc).Text)
		}, options)
	})
}

func collectPluginFormValues(state *pluginDockState) (map[string]any, error) {
	values := map[string]any{}
	if state == nil {
		return values, nil
	}
	keys := make([]string, 0, len(state.formControls))
	for key := range state.formControls {
		keys = append(keys, key)
	}
	for _, key := range keys {
		ctrl := state.formControls[key]
		if ctrl == nil {
			continue
		}
		id := state.pluginFormKey(key, ctrl)
		switch ctrl.kind {
		case "switch":
			values[id] = ctrl.boolean.Peek()
		case "number":
			text := strings.TrimSpace(ctrl.text.Peek())
			if text == "" {
				continue
			}
			value, err := strconv.ParseFloat(text, 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
				return nil, errUnknownPluginNumber{}
			}
			values[id] = value
		default:
			values[id] = ctrl.text.Peek()
		}
	}
	return values, nil
}

type errUnknownPluginNumber struct{}

func (errUnknownPluginNumber) Error() string { return uiPluginNumberInvalid }

func (s *pluginDockState) pluginFormKey(key string, ctrl *pluginFormControl) string {
	if ctrl != nil && ctrl.id != "" {
		return ctrl.id
	}
	if idx := strings.LastIndex(key, ":"); idx >= 0 && idx+1 < len(key) {
		if id := key[idx+1:]; id != "" {
			return id
		}
	}
	return key
}
