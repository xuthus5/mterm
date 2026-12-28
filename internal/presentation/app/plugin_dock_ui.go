package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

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
	if a.services == nil || a.services.Plugins == nil {
		state.err = uiPluginDockError + uiPluginSessionUnavailable
		a.pluginDockChanged()
		return
	}
	state.loading = true
	state.err = ""
	a.pluginDockChanged()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	service := a.services.Plugins
	pluginID, entryID := state.pluginID, state.entryID
	session := a.pluginSessionForDock(state)
	go func() {
		response, err := service.Open(ctx, pluginID, entryID, session)
		cancel()
		a.onMain(func() {
			if a.plugins.docks[state.key] != state {
				return
			}
			state.loading = false
			if err != nil {
				state.err = uiPluginDockError + pluginErrorText("PLG-RPC", err)
				a.pluginDockChanged()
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
		a.pluginDockChanged()
		return
	}
	a.pluginDockApplyResponse(state, response)
	a.pluginDockChanged()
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
			if state.refreshing && state.hasResponse {
				ui.Text(uiPluginWaiting).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
			}
			ui.Button("").Label(uiPluginDockRefresh).Tooltip(uiPluginDockRefresh).Style(pluginDockIconButtonStyle()).OnClick(func() {
				a.refreshPluginDock(state)
			}).Children(func() { ui.Icon(iconRefresh).Style(iconStyle(13)) })
			ui.Button("").Label(uiPluginDockClose).Tooltip(uiPluginDockClose).Style(pluginDockIconButtonStyle()).OnClick(func() {
				a.closePluginDock(sessionKey)
			}).Children(func() { ui.Icon(iconX).Style(iconStyle(13)) })
		})
		switch {
		case state.loading && !state.hasResponse:
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
				ui.Text(uiPluginDockLoading).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted)))
			})
		case !state.hasResponse && state.err != "":
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(10)).Children(func() {
				pluginBanner(state.err, s.Palette.Danger, iconInfo, typ)
				ui.Button(uiPluginRetry).Label(uiPluginRetry).OnClick(func() { a.loadPluginDock(state) })
			})
		case state.hasResponse:
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(8)).Children(func() {
					if state.err != "" {
						pluginBanner(state.err, s.Palette.Danger, iconInfo, typ)
					}
					a.pluginDockRenderView(state, state.response.View, "v", 0, false)
				})
			})
		default:
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(uiPluginDockLoading).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted)))
			})
		}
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
	a.pluginDockChanged()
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
				if state.response.View.RefreshMs > 0 && !state.paused && a.pluginDockStateVisible(state) {
					delay := time.Duration(state.response.View.RefreshMs) * time.Millisecond
					if delay < 2*time.Second {
						delay = 2 * time.Second
					}
					a.schedulePluginDockRefresh(state, delay)
				}
				a.pluginDockChanged()
				return
			}
			if response.CloseOnOK {
				state.err = ""
				state.refreshing = false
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
		a.pluginDockChanged()
		return
	}
	values, err := collectPluginFormValues(state)
	if err != nil {
		state.err = pluginErrorText("PLG-DOCK", err)
		a.pluginDockChanged()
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
	typ := a.pluginTypography()
	label := view.Label
	if label == "" {
		label = view.Text
	}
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
			if view.Type == "section" && label != "" {
				ui.Text(label).Style(typ.style(typ.heading, s.FontWeight(s.Semibold), s.Wrap(true)))
			}
			if view.Description != "" {
				ui.Text(view.Description).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
			}
			children(inForm || view.Type == "form")
		})
	case "row", "toolbar":
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			children(inForm)
		})
	case "text", "badge":
		if view.Type == "badge" {
			color := pluginToneColor(view.Tone)
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
				ui.Box().Style(dot(color))
				ui.Text(view.Text).Tooltip(view.Text).Style(listGrowCellStyle(1, 0,
					typ.style(typ.meta, s.FontWeight(s.Medium), s.TextColor(color)))).TooltipTruncated()
			})
			return
		}
		if view.Label != "" && view.Text != "" && view.Label != view.Text {
			ui.Text(view.Label).Style(typ.style(typ.meta, s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		}
		text := view.Text
		if text == "" {
			text = view.Label
		}
		if text != "" {
			ui.Text(text).Style(typ.style(typ.body, s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
		}
		if view.Hint != "" {
			ui.Text(view.Hint).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
		}
	case "markdown":
		a.pluginSafeMarkdown(state.pluginID, view.Text, typ)
	case "code":
		if view.Language != "" || view.Label != "" {
			caption := view.Language
			if caption == "" {
				caption = view.Label
			}
			ui.Text(caption).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
		}
		ui.ScrollView().Style(s.Width(s.Fill), s.Padding(8), s.Background(s.Palette.Background),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
			ui.Text(view.Text).Style(typ.style(typ.meta, mono, s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
		})
	case "log":
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(180), s.Padding(8), s.Background(s.Palette.Background),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
			lines := strings.Split(view.Text, "\n")
			if len(lines) > 300 {
				lines = lines[len(lines)-300:]
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for _, line := range lines {
					ui.Text(line).Tooltip(line).Style(typ.style(typ.meta, mono, s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
				}
			})
		})
	case "list":
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
			if label != "" {
				ui.Text(label).Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
			}
			for _, item := range view.Items {
				item := item
				a.pluginDockListItem(state, item, typ)
			}
		})
	case "table":
		a.pluginDockTableView(state, view, typ)
	case "status":
		color := pluginToneColor(view.Tone)
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(8, 10),
			s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(color)).Children(func() {
			ui.Box().Style(dot(color))
			text := view.Text
			if text == "" {
				text = view.Label
			}
			ui.Text(text).Tooltip(text).Style(listGrowCellStyle(1, 0,
				typ.style(typ.body, s.TextColor(color)))).TooltipTruncated()
		})
	case "progress":
		value := view.Progress
		if view.Total > 0 {
			value = view.Progress / view.Total * 100
		}
		value = max(0, min(100, value)) / 100
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			if label != "" {
				ui.Text(label).Style(typ.style(typ.meta, s.TextColor(s.Palette.Text)))
			}
			ui.ProgressBar(float32(value))
			if view.Description != "" {
				ui.Text(view.Description).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
			}
			if len(view.Values) >= 2 {
				trendLabel := uiPluginTrend
				if label != "" {
					trendLabel = label + " · " + uiPluginTrend
				}
				trendColor := pluginToneColor(view.Tone)
				if strings.TrimSpace(view.Tone) == "" {
					trendColor = s.Palette.Accent
				}
				trendValues := append([]float64(nil), view.Values...)
				ui.Box().Label(trendLabel).Tooltip(trendLabel).Style(s.Width(s.Fill), s.Height(26),
					s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(4)).
					Draw(func(p *ui.Painter, r ui.Rect) {
						points := pluginSparklinePoints(trendValues, r.W-4, r.H-6)
						if len(points) < 2 {
							return
						}
						for i := 1; i < len(points); i++ {
							p.Line(r.X+2+points[i-1].X, r.Y+3+points[i-1].Y, r.X+2+points[i].X, r.Y+3+points[i].Y, 1.5, trendColor)
						}
					})
			}
		})
	case "text_input", "textarea", "select", "switch", "number":
		ctrl := a.pluginDockFormControl(state, path, view)
		a.pluginDockFormField(ctrl, view, typ)
	case "button":
		disabled := view.Disabled
		actionID := view.ActionID
		methodAction := false
		if actionID == "" {
			actionID = view.Method
			methodAction = actionID != ""
		}
		var button ui.Element
		if view.Tone == "primary" {
			button = ui.PrimaryButton(view.Label)
		} else {
			button = ui.Button(view.Label)
		}
		button = button.Label(view.Label).Tooltip(pluginViewTooltip(view)).Disabled(disabled)
		if view.Tone == "danger" {
			button = button.Style(s.Of(s.Background(s.Palette.Danger), s.BorderWidth(0), s.TextColor(a.appTokens().OnDanger)))
		}
		button.OnClick(func() {
			if methodAction {
				a.sendPluginDockEvent(state, pluginapi.UIEvent{
					EventID: fmt.Sprintf("pevt-%d", time.Now().UnixNano()),
					Kind:    "action", Action: actionID, Value: append(json.RawMessage(nil), view.MethodArgs...),
				})
				return
			}
			a.pluginDockAction(state, actionID, nil)
		})
	case "empty":
		ui.Column().Style(s.Width(s.Fill), s.Padding(18), s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
			text := view.Text
			if text == "" {
				text = view.Label
			}
			ui.Text(text).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		})
	case "banner", "error":
		color := pluginToneColor(view.Tone)
		if view.Type == "error" {
			color = s.Palette.Danger
		}
		pluginBanner(label, color, iconInfo, typ)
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

func (a *app) pluginDockListItem(state *pluginDockState, item pluginapi.Item, typ pluginTypography) {
	runAction := func() {
		if item.ActionID == "" || item.Disabled {
			return
		}
		a.pluginDockAction(state, item.ActionID, map[string]any{"itemId": item.ID})
	}
	content := func() {
		ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
			if item.Checked {
				ui.Box().Style(dot(s.Palette.Success))
			}
			title := item.Title
			if title == "" {
				title = item.Value
			}
			ui.Text(title).Tooltip(title).Style(listGrowCellStyle(1, 0,
				typ.style(typ.body, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))).TooltipTruncated()
			if item.Badge != "" {
				color := pluginToneColor(item.Tone)
				ui.Text(item.Badge).Tooltip(item.Badge).Style(listFixedCellStyle(78,
					typ.style(typ.meta, s.TextColor(color)))).TooltipTruncated()
			}
		})
		if item.Subtitle != "" {
			ui.Text(item.Subtitle).Tooltip(item.Subtitle).Style(listGrowCellStyle(1, 0,
				typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
		}
		if item.Description != "" {
			ui.Text(item.Description).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
		}
		if len(item.Fields) > 0 {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for _, field := range item.Fields {
					ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
						ui.Text(field.Label).Style(listFixedCellStyle(92, typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))).Tooltip(field.Label)
						ui.Text(field.Value).Tooltip(field.Value).Style(listGrowCellStyle(1, 0,
							typ.style(typ.meta, s.TextColor(s.Palette.Text)))).TooltipTruncated()
					})
				}
			})
		}
	}
	if item.ActionID != "" {
		ui.Button("").Label(item.Title).Tooltip(item.Title).Disabled(item.Disabled).Style(s.Of(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Direction(s.Vertical), s.Align(s.Start), s.Justify(s.Start),
			s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
		)).OnClick(runAction).Children(func() { content() })
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(8, 10), s.Gap(3),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
		content()
	})
}

func (a *app) pluginDockTableView(state *pluginDockState, view pluginapi.View, typ pluginTypography) {
	if label := view.Label; label != "" {
		ui.Text(label).Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
	}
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
		width := a.effectiveFilePanelWidth() - 28
		if tableMinWidth := minWidth; width < tableMinWidth {
			width = tableMinWidth
		}
		if width < 240 {
			width = 240
		}
		return width
	}
	cell := func(col pluginapi.Column, text string, header bool) {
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
					cell(col, col.Label, true)
				}
			})
			for _, row := range view.Rows {
				row := row
				ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
					s.Padding(5, 8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))).Children(func() {
					for i, value := range row {
						if i < len(columns) {
							cell(columns[i], value, false)
						}
					}
				})
			}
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

func (a *app) pluginDockFormField(ctrl *pluginFormControl, view pluginapi.View, typ pluginTypography) {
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
		ui.Switch(ctrl.boolean, label).Label(label).Disabled(view.Disabled)
	case "textarea":
		field := ui.TextArea(ctrl.text).Lines(2, 6).Placeholder(view.Placeholder).Label(label).
			Style(s.Width(s.Fill), s.MinHeight(54))
		if view.Disabled {
			field = field.Disabled(true)
		}
	case "select":
		values := make([]string, 0, len(ctrl.selectOptions))
		labels := map[string]string{}
		for _, option := range ctrl.selectOptions {
			values = append(values, option.Value)
			labels[option.Value] = option.Label
		}
		field := ui.SelectNamed(ctrl.text, values, func(value string) string {
			if value == "" {
				return uiPluginSelectPlaceholder
			}
			if label, ok := labels[value]; ok && label != "" {
				return label
			}
			return value
		}).Label(label).Style(s.Width(s.Fill), s.Height(30))
		if view.Disabled {
			field = field.Disabled(true)
		}
	default:
		input := ui.TextInput(ctrl.text).Label(label).Placeholder(view.Placeholder)
		input.Style(s.Width(s.Fill), s.Height(30))
		if view.Disabled {
			input.Disabled(true)
		}
	}
	if view.Description != "" || view.Hint != "" {
		text := view.Description
		if text == "" {
			text = view.Hint
		}
		ui.Text(text).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
	}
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
