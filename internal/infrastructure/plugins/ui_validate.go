package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	pluginapi "mterm/pkg/pluginapi/v1"
)

var allowedViewTypes = map[string]bool{
	"page": true, "section": true, "row": true, "stack": true, "card": true,
	"grid": true, "stat": true, "chart": true,
	"tabs": true,
	"text": true, "markdown": true, "code": true, "log": true,
	"list": true, "table": true, "status": true, "progress": true, "badge": true,
	"form": true, "text_input": true, "textarea": true, "select": true, "switch": true, "number": true,
	"button": true, "toolbar": true, "confirm": true,
	"empty": true, "banner": true, "error": true,
}

var allowedChartFormats = map[string]bool{"": true, "number": true, "percent": true, "bytes": true, "rate": true}

type viewStats struct {
	nodes       int
	textBytes   int
	actionCount int
}

func decodeUIResponse(raw json.RawMessage) (pluginapi.UIResponse, error) {
	if len(raw) == 0 || len(raw) > pluginapi.MaxFrameBytes || !utf8.Valid(raw) {
		return pluginapi.UIResponse{}, errors.New("插件 UI 响应为空、超过上限或不是 UTF-8")
	}
	var response pluginapi.UIResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return response, fmt.Errorf("解析插件 UI: %w", err)
	}
	if response.Revision < 0 {
		return response, errors.New("插件 UI 修订号无效")
	}
	if len(response.Title) > 200 || !utf8.ValidString(response.Title) || containsDisallowedControl(response.Title, true) {
		return response, errors.New("插件 UI 标题无效")
	}
	if response.View.Type == "" {
		return response, errors.New("插件返回空视图")
	}
	stats := &viewStats{}
	if err := validateView(response.View, 0, stats); err != nil {
		return response, err
	}
	return response, nil
}

func validateView(v pluginapi.View, depth int, stats *viewStats) error {
	stats.nodes++
	depth++
	if stats.nodes > pluginapi.MaxUIViewNodes {
		return errors.New("插件 UI 超过节点数量上限")
	}
	if depth > pluginapi.MaxUIViewDepth {
		return errors.New("插件 UI 超过嵌套层级上限")
	}
	if !allowedViewTypes[v.Type] {
		return fmt.Errorf("插件 UI 使用了不支持的组件: %s", cleanBounded(v.Type, 64))
	}
	texts := []string{v.Text, v.Label, v.Description, v.Placeholder, v.Hint, v.Value, v.Tone, v.Language, v.ID, v.ActionID, v.Method}
	for _, text := range texts {
		if !utf8.ValidString(text) {
			return errors.New("插件 UI 文本不是合法 UTF-8")
		}
		if containsDisallowedControl(text, true) {
			return errors.New("插件 UI 文本包含控制字符")
		}
		stats.textBytes += len(text)
		if stats.textBytes > pluginapi.MaxUITextBytes {
			return errors.New("插件 UI 总文本超过上限")
		}
	}
	for _, identifier := range []string{v.ID, v.ActionID, v.Method} {
		if containsDisallowedControl(identifier, false) {
			return errors.New("插件 UI 标识包含控制字符")
		}
	}
	if len(v.ID) > 128 || len(v.ActionID) > 128 || len(v.Method) > 128 {
		return errors.New("插件 UI 标识超过长度上限")
	}
	if len(v.MethodArgs) > 64<<10 || (len(v.MethodArgs) > 0 && !json.Valid(v.MethodArgs)) {
		return errors.New("插件 UI 动作参数无效或超过上限")
	}
	if v.ActionID != "" || v.Method != "" {
		stats.actionCount++
		if stats.actionCount > pluginapi.MaxUIViewNodes {
			return errors.New("插件 UI 动作数量超过上限")
		}
	}
	if v.RefreshMs < 0 || (v.RefreshMs > 0 && (v.RefreshMs < 500 || v.RefreshMs > 600000)) {
		return errors.New("插件 UI 刷新间隔无效")
	}
	if v.Progress < 0 || v.Progress > 100 || v.Total < 0 || (v.Total > 0 && v.Progress > v.Total) {
		return errors.New("插件 UI 进度值无效")
	}
	if v.Min != nil && v.Max != nil && *v.Min > *v.Max {
		return errors.New("插件 UI 数值范围无效")
	}
	if v.GridColumns < 0 || v.GridColumns > 8 {
		return errors.New("插件 UI 网格列数无效")
	}
	if !allowedChartFormats[v.Format] {
		return errors.New("插件 UI 图表格式无效")
	}
	if len(v.Options) > 100 {
		return errors.New("插件 UI 选项超过上限")
	}
	if len(v.Tabs) > 32 {
		return errors.New("插件 UI 页签超过上限")
	}
	seenTabs := map[string]bool{}
	for _, tab := range v.Tabs {
		if len(tab.Value) > 128 || tab.Value == "" || seenTabs[tab.Value] {
			return errors.New("插件 UI 页签值无效或重复")
		}
		if len(tab.Label) > 256 || len(tab.Badge) > 64 || len(tab.Tone) > 32 {
			return errors.New("插件 UI 页签文本超过上限")
		}
		seenTabs[tab.Value] = true
		if len(tab.ActionID) > 128 || containsDisallowedControl(tab.ActionID, false) {
			return errors.New("插件 UI 页签动作无效")
		}
		if !tab.Disabled && tab.ActionID == "" {
			return errors.New("插件 UI 启用页签缺少动作标识")
		}
		for _, text := range []string{tab.Label, tab.Badge, tab.Tone} {
			if !utf8.ValidString(text) || containsDisallowedControl(text, true) {
				return errors.New("插件 UI 页签文本无效")
			}
			stats.textBytes += len(text)
			if stats.textBytes > pluginapi.MaxUITextBytes {
				return errors.New("插件 UI 总文本超过上限")
			}
		}
	}
	for _, value := range v.Values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return errors.New("插件 UI 趋势值无效")
		}
	}
	if len(v.Series) > 4 {
		return errors.New("插件 UI 图表序列超过上限")
	}
	for _, series := range v.Series {
		if len(series.Values) > 60 {
			return errors.New("插件 UI 趋势点超过上限")
		}
		for _, text := range []string{series.Label, series.Tone} {
			if !utf8.ValidString(text) || containsDisallowedControl(text, true) {
				return errors.New("插件 UI 图表序列文本无效")
			}
			stats.textBytes += len(text)
			if stats.textBytes > pluginapi.MaxUITextBytes {
				return errors.New("插件 UI 总文本超过上限")
			}
		}
		for _, value := range series.Values {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return errors.New("插件 UI 趋势值无效")
			}
		}
	}
	if math.IsNaN(v.Progress) || math.IsInf(v.Progress, 0) || math.IsNaN(v.Total) || math.IsInf(v.Total, 0) {
		return errors.New("插件 UI 进度值无效")
	}
	if v.Min != nil && (math.IsNaN(*v.Min) || math.IsInf(*v.Min, 0)) ||
		v.Max != nil && (math.IsNaN(*v.Max) || math.IsInf(*v.Max, 0)) {
		return errors.New("插件 UI 数值范围无效")
	}
	seenOptions := map[string]bool{}
	for _, option := range v.Options {
		if len(option.Value) > 256 || len(option.Label) > 256 || containsDisallowedControl(option.Value+option.Label, true) {
			return errors.New("插件 UI 选项无效")
		}
		if seenOptions[option.Value] {
			return errors.New("插件 UI 选项值重复")
		}
		seenOptions[option.Value] = true
		stats.textBytes += len(option.Value) + len(option.Label)
		if stats.textBytes > pluginapi.MaxUITextBytes {
			return errors.New("插件 UI 总文本超过上限")
		}
	}
	if len(v.Items) > pluginapi.MaxListItems || len(v.Rows) > pluginapi.MaxListItems {
		return errors.New("插件 UI 列表超过上限")
	}
	if len(v.Columns) > 32 {
		return errors.New("插件 UI 表格列数超过上限")
	}
	if len(v.Children) > 256 {
		return errors.New("插件 UI 子节点超过上限")
	}
	if v.Type == "button" && v.ActionID == "" && v.Method == "" && !v.Disabled {
		return errors.New("插件 UI 按钮缺少动作标识")
	}
	if v.Type == "table" {
		for _, column := range v.Columns {
			if !utf8.ValidString(column.Label) || containsDisallowedControl(column.Label, true) || len(column.Label) > 4096 {
				return errors.New("插件 UI 表格列名无效")
			}
			if math.IsNaN(float64(column.Width)) || math.IsInf(float64(column.Width), 0) || column.Width < 0 || column.Width > 4096 ||
				math.IsNaN(float64(column.Grow)) || math.IsInf(float64(column.Grow), 0) || column.Grow < 0 || column.Grow > 100 {
				return errors.New("插件 UI 表格列宽无效")
			}
			stats.textBytes += len(column.Label)
			if stats.textBytes > pluginapi.MaxUITextBytes {
				return errors.New("插件 UI 总文本超过上限")
			}
		}
		expectedColumns := len(v.Columns)
		if expectedColumns == 0 && len(v.Rows) > 0 {
			expectedColumns = len(v.Rows[0])
		}
		for _, row := range v.Rows {
			if len(row) != expectedColumns {
				return errors.New("插件 UI 表格行列数不一致")
			}
			for _, cell := range row {
				if len(cell) > 4096 || containsDisallowedControl(cell, true) {
					return errors.New("插件 UI 表格单元格无效或超过上限")
				}
				stats.textBytes += len(cell)
				if stats.textBytes > pluginapi.MaxUITextBytes {
					return errors.New("插件 UI 总文本超过上限")
				}
			}
		}
	}
	if len(v.Values) > 60 {
		return errors.New("插件 UI 趋势点超过上限")
	}
	for _, item := range v.Items {
		if containsDisallowedControl(item.ID, false) || containsDisallowedControl(item.ActionID, false) {
			return errors.New("插件列表项标识包含控制字符")
		}
		for _, text := range []string{item.ID, item.ActionID, item.Title, item.Subtitle, item.Description, item.Value, item.Badge, item.Tone} {
			if !utf8.ValidString(text) || containsDisallowedControl(text, true) {
				return errors.New("插件列表项文本无效")
			}
			stats.textBytes += len(text)
			if stats.textBytes > pluginapi.MaxUITextBytes {
				return errors.New("插件 UI 总文本超过上限")
			}
		}
		if len(item.Actions) > 4 {
			return errors.New("插件列表项操作超过上限")
		}
		seenActions := map[string]bool{}
		for _, action := range item.Actions {
			if len(action.ID) > 64 || len(action.ActionID) > 128 || containsDisallowedControl(action.ID, false) || containsDisallowedControl(action.ActionID, false) {
				return errors.New("插件列表项操作标识无效")
			}
			if len(action.Label) > 64 || len(action.Tone) > 32 {
				return errors.New("插件列表项操作文本超过上限")
			}
			if action.ActionID == "" && !action.Disabled {
				return errors.New("插件列表项启用操作缺少动作标识")
			}
			if action.ID != "" {
				if seenActions[action.ID] {
					return errors.New("插件列表项操作标识重复")
				}
				seenActions[action.ID] = true
			}
			for _, text := range []string{action.Label, action.Tone} {
				if !utf8.ValidString(text) || containsDisallowedControl(text, true) {
					return errors.New("插件列表项操作文本无效")
				}
				stats.textBytes += len(text)
				if stats.textBytes > pluginapi.MaxUITextBytes {
					return errors.New("插件 UI 总文本超过上限")
				}
			}
		}
		if len(item.ID) > 128 || len(item.ActionID) > 128 || len(item.Fields) > 32 {
			return errors.New("插件列表项字段超过上限")
		}
		for _, field := range item.Fields {
			if !utf8.ValidString(field.Label+field.Value) || containsDisallowedControl(field.Label+field.Value, true) || len(field.Label) > 128 || len(field.Value) > 4096 {
				return errors.New("插件列表项详情无效")
			}
			stats.textBytes += len(field.Label) + len(field.Value)
			if stats.textBytes > pluginapi.MaxUITextBytes {
				return errors.New("插件 UI 总文本超过上限")
			}
		}
	}
	if v.Type == "select" && len(v.Options) == 0 {
		return errors.New("插件 UI 下拉框缺少选项")
	}
	if v.Type == "markdown" || v.Type == "code" || v.Type == "log" {
		if strings.ContainsRune(v.Text, '\x00') {
			return errors.New("插件 UI 文本包含空字符")
		}
	}
	for _, child := range v.Children {
		if err := validateView(child, depth, stats); err != nil {
			return err
		}
	}
	return nil
}

func containsDisallowedControl(value string, allowWhitespace bool) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			if allowWhitespace && (r == '\n' || r == '\r' || r == '\t') {
				continue
			}
			return true
		}
	}
	return false
}
