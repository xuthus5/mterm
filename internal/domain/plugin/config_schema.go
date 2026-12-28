package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	MaxConfigBytes       = 64 << 10
	MaxConfigSchemaBytes = 256 << 10
	MaxConfigDepth       = 16
	MaxConfigFields      = 128
	MaxConfigString      = 16 << 10
)

type ConfigValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e *ConfigValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return e.Field + ": " + e.Message
}

type ConfigField struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	Type        string          `json:"type"`
	Required    bool            `json:"required,omitempty"`
	Default     json.RawMessage `json:"default,omitempty"`
	Enum        []string        `json:"enum,omitempty"`
	Minimum     *float64        `json:"minimum,omitempty"`
	Maximum     *float64        `json:"maximum,omitempty"`
	MinLength   int             `json:"minLength,omitempty"`
	MaxLength   int             `json:"maxLength,omitempty"`
	Pattern     string          `json:"pattern,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
	Secret      bool            `json:"secret,omitempty"`
	Order       int             `json:"order,omitempty"`
}

type configSchemaNode struct {
	Type                 any                        `json:"type"`
	Title                string                     `json:"title"`
	Description          string                     `json:"description"`
	Required             []string                   `json:"required"`
	Properties           map[string]json.RawMessage `json:"properties"`
	AdditionalProperties any                        `json:"additionalProperties"`
	Enum                 []json.RawMessage          `json:"enum"`
	Default              json.RawMessage            `json:"default"`
	Minimum              *float64                   `json:"minimum"`
	Maximum              *float64                   `json:"maximum"`
	MinLength            int                        `json:"minLength"`
	MaxLength            int                        `json:"maxLength"`
	Pattern              string                     `json:"pattern"`
	Items                json.RawMessage            `json:"items"`
	Format               string                     `json:"format"`
	Placeholder          string                     `json:"placeholder"`
	Secret               bool                       `json:"secret"`
	Order                int                        `json:"order"`
}

// ConfigFields parses the supported, bounded JSON Schema subset into a stable
// form description. Properties are sorted by explicit order then name.
func ConfigFields(schemaRaw []byte) ([]ConfigField, error) {
	if len(schemaRaw) == 0 || len(schemaRaw) > MaxConfigSchemaBytes || !json.Valid(schemaRaw) {
		return nil, errors.New("配置 Schema 无效或超过上限")
	}
	var root configSchemaNode
	if err := json.Unmarshal(schemaRaw, &root); err != nil {
		return nil, fmt.Errorf("解析配置 Schema: %w", err)
	}
	if configSchemaType(root.Type) != "object" {
		return nil, errors.New("配置 Schema 根节点必须是 object")
	}
	if len(root.Properties) == 0 || len(root.Properties) > MaxConfigFields {
		return nil, errors.New("配置 Schema 字段数量无效")
	}
	if allowed, ok := root.AdditionalProperties.(bool); !ok || allowed {
		return nil, errors.New("配置 Schema 必须禁止未知字段")
	}
	required := map[string]bool{}
	for _, name := range root.Required {
		if !validConfigKey(name) {
			return nil, fmt.Errorf("配置必填字段名无效: %s", name)
		}
		if required[name] {
			return nil, fmt.Errorf("配置必填字段重复: %s", name)
		}
		required[name] = true
	}
	for name := range required {
		if _, ok := root.Properties[name]; !ok {
			return nil, fmt.Errorf("配置必填字段未声明: %s", name)
		}
	}
	fields := make([]ConfigField, 0, len(root.Properties))
	for name, raw := range root.Properties {
		if !validConfigKey(name) {
			return nil, fmt.Errorf("配置字段名无效: %s", name)
		}
		var node configSchemaNode
		if err := json.Unmarshal(raw, &node); err != nil {
			return nil, fmt.Errorf("配置字段 %s 的 Schema 无效: %w", name, err)
		}
		typ := configSchemaType(node.Type)
		switch typ {
		case "string", "integer", "number", "boolean":
		default:
			return nil, fmt.Errorf("配置字段 %s 类型不受支持: %s", name, typ)
		}
		field := ConfigField{
			Name: name, Title: node.Title, Description: node.Description, Type: typ,
			Required: required[name], Default: append(json.RawMessage(nil), node.Default...),
			Minimum: node.Minimum, Maximum: node.Maximum, MinLength: node.MinLength,
			MaxLength: node.MaxLength, Pattern: node.Pattern, Placeholder: node.Placeholder,
			Secret: node.Secret, Order: node.Order,
		}
		if field.Title == "" {
			field.Title = name
		}
		if field.MaxLength <= 0 || field.MaxLength > MaxConfigString {
			field.MaxLength = MaxConfigString
		}
		if field.MinLength < 0 {
			return nil, fmt.Errorf("配置字段 %s minLength 无效", name)
		}
		if field.MinLength > field.MaxLength {
			return nil, fmt.Errorf("配置字段 %s 长度范围无效", name)
		}
		if field.Minimum != nil && field.Maximum != nil && *field.Minimum > *field.Maximum {
			return nil, fmt.Errorf("配置字段 %s 数值范围无效", name)
		}
		if field.Pattern != "" {
			if _, err := regexp.Compile(field.Pattern); err != nil {
				return nil, fmt.Errorf("配置字段 %s pattern 无效", name)
			}
		}
		for _, option := range node.Enum {
			if typ != "string" {
				return nil, fmt.Errorf("配置字段 %s 仅支持字符串枚举", name)
			}
			var value string
			if err := json.Unmarshal(option, &value); err != nil {
				return nil, fmt.Errorf("配置字段 %s 枚举值无效", name)
			}
			field.Enum = append(field.Enum, value)
		}
		if len(field.Default) > 0 && !bytes.Equal(bytes.TrimSpace(field.Default), []byte("null")) {
			if err := validateConfigValue(field, field.Default); err != nil {
				return nil, fmt.Errorf("配置字段 %s 默认值无效: %w", name, err)
			}
		}
		fields = append(fields, field)
	}
	sort.SliceStable(fields, func(i, j int) bool {
		if fields[i].Order == fields[j].Order {
			return fields[i].Name < fields[j].Name
		}
		return fields[i].Order < fields[j].Order
	})
	return fields, nil
}

// ValidateConfig validates one plugin configuration object against the schema.
func ValidateConfig(schemaRaw, valueRaw []byte) error {
	fields, err := ConfigFields(schemaRaw)
	if err != nil {
		return err
	}
	if len(valueRaw) == 0 {
		valueRaw = []byte(`{}`)
	}
	if len(valueRaw) > MaxConfigBytes || !json.Valid(valueRaw) {
		return &ConfigValidationError{Message: "配置不是合法 JSON 或超过大小上限"}
	}
	if !utf8.Valid(valueRaw) {
		return &ConfigValidationError{Message: "配置包含非法 UTF-8"}
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(valueRaw, &object); err != nil {
		return &ConfigValidationError{Message: "配置必须是 JSON 对象"}
	}
	var decoded any
	if err := json.Unmarshal(valueRaw, &decoded); err != nil {
		return &ConfigValidationError{Message: "配置必须是合法 JSON"}
	}
	if err := checkConfigControls(decoded, 0); err != nil {
		return err
	}
	known := make(map[string]ConfigField, len(fields))
	for _, field := range fields {
		known[field.Name] = field
	}
	for name := range object {
		if _, ok := known[name]; !ok {
			return &ConfigValidationError{Field: name, Message: "未知配置项"}
		}
	}
	for _, field := range fields {
		raw, present := object[field.Name]
		if !present || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			if field.Required {
				return &ConfigValidationError{Field: field.Name, Message: "必填配置项缺失"}
			}
			continue
		}
		if err := validateConfigValue(field, raw); err != nil {
			return err
		}
	}
	return nil
}

func validateConfigValue(field ConfigField, raw json.RawMessage) error {
	fail := func(msg string) error { return &ConfigValidationError{Field: field.Name, Message: msg} }
	switch field.Type {
	case "string":
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return fail("必须是字符串")
		}
		if !utf8.ValidString(value) {
			return fail("字符串不是合法 UTF-8")
		}
		length := utf8.RuneCountInString(value)
		if length < field.MinLength || length > field.MaxLength {
			return fail(fmt.Sprintf("长度必须在 %d 到 %d 之间", field.MinLength, field.MaxLength))
		}
		if field.Pattern != "" {
			re, _ := regexp.Compile(field.Pattern)
			if !re.MatchString(value) {
				return fail("格式不符合要求")
			}
		}
		if len(field.Enum) > 0 {
			found := false
			for _, option := range field.Enum {
				if option == value {
					found = true
					break
				}
			}
			if !found {
				return fail("取值不在允许选项内")
			}
		}
	case "boolean":
		var value bool
		if err := json.Unmarshal(raw, &value); err != nil {
			return fail("必须是布尔值")
		}
	case "integer":
		value, err := decodeNumber(raw)
		if err != nil || math.Trunc(value) != value {
			return fail("必须是整数")
		}
		if err := validateNumberRange(field, value); err != nil {
			return err
		}
	case "number":
		value, err := decodeNumber(raw)
		if err != nil {
			return fail("必须是数字")
		}
		if err := validateNumberRange(field, value); err != nil {
			return err
		}
	default:
		return fail("类型不受支持")
	}
	return nil
}

func validateNumberRange(field ConfigField, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return &ConfigValidationError{Field: field.Name, Message: "数值无效"}
	}
	if field.Minimum != nil && value < *field.Minimum {
		return &ConfigValidationError{Field: field.Name, Message: fmt.Sprintf("不能小于 %s", strconv.FormatFloat(*field.Minimum, 'f', -1, 64))}
	}
	if field.Maximum != nil && value > *field.Maximum {
		return &ConfigValidationError{Field: field.Name, Message: fmt.Sprintf("不能大于 %s", strconv.FormatFloat(*field.Maximum, 'f', -1, 64))}
	}
	return nil
}

func decodeNumber(raw json.RawMessage) (float64, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return 0, err
	}
	num, ok := value.(json.Number)
	if !ok {
		return 0, errors.New("not number")
	}
	return num.Float64()
}

func checkConfigControls(value any, depth int) error {
	if depth > MaxConfigDepth {
		return &ConfigValidationError{Message: "配置层级过深"}
	}
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if !validConfigKey(key) || strings.ContainsAny(key, "\x00\r\n\t") {
				return &ConfigValidationError{Field: key, Message: "配置键包含非法字符"}
			}
			if err := checkConfigControls(item, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := checkConfigControls(item, depth+1); err != nil {
				return err
			}
		}
	case string:
		if len(v) > MaxConfigString {
			return &ConfigValidationError{Message: "配置字符串超过上限"}
		}
		for _, r := range v {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if r < 0x20 || r == 0x7f {
				return &ConfigValidationError{Message: "配置包含控制字符"}
			}
		}
	}
	return nil
}

func configSchemaType(v any) string {
	switch value := v.(type) {
	case string:
		return value
	case []any:
		for _, item := range value {
			if text, ok := item.(string); ok && text != "null" {
				return text
			}
		}
	}
	return ""
}

func validConfigKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for i, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (r >= '0' && r <= '9' && i > 0) {
			continue
		}
		return false
	}
	return true
}

// ConfigDefaults returns the JSON object formed by schema defaults.
func ConfigDefaults(schemaRaw []byte) (json.RawMessage, error) {
	fields, err := ConfigFields(schemaRaw)
	if err != nil {
		return nil, err
	}
	values := map[string]json.RawMessage{}
	for _, field := range fields {
		if len(field.Default) > 0 && !bytes.Equal(bytes.TrimSpace(field.Default), []byte("null")) {
			values[field.Name] = append(json.RawMessage(nil), field.Default...)
		}
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	return raw, nil
}
