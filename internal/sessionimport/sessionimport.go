// Package sessionimport parses and maps SSH session CSV files without
// touching the mterm store. The caller decides how duplicate rows and
// imported secrets are persisted.
package sessionimport

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"mterm/internal/model"
)

const (
	// MaxBytes bounds an imported CSV before parsing.
	MaxBytes = 10 << 20
	// MaxRows bounds data rows read from one CSV file.
	MaxRows = 10_000
	// PreviewRows bounds the rows returned for display.
	PreviewRows = 20
)

// Provider is the detected CSV dialect.
type Provider string

const (
	ProviderMSSH      Provider = "mssh"
	ProviderPuTTY     Provider = "putty"
	ProviderSecureCRT Provider = "securecrt"
	ProviderMobaXterm Provider = "mobaxterm"
	ProviderMterm     Provider = "mterm"
	ProviderCustom    Provider = "custom"
)

// Providers are the templates shown in the import dialog.
var Providers = []Provider{
	ProviderMSSH,
	ProviderPuTTY,
	ProviderSecureCRT,
	ProviderMobaXterm,
	ProviderMterm,
	ProviderCustom,
}

// Field identifies one importable session property.
type Field string

const (
	FieldName         Field = "name"
	FieldHost         Field = "host"
	FieldPort         Field = "port"
	FieldUsername     Field = "username"
	FieldAuthMethod   Field = "auth_method"
	FieldPassword     Field = "password"
	FieldKeyName      Field = "key_name"
	FieldKeyPublicKey Field = "key_public_key"
	FieldFolderPath   Field = "folder_path"
	FieldEnvironment  Field = "environment"
	FieldProject      Field = "project"
	FieldTags         Field = "tags"
	FieldNotes        Field = "notes"
	FieldKeepAlive    Field = "keep_alive"
	FieldTermType     Field = "term_type"
	FieldProxyJump    Field = "proxy_jump"
)

// FieldSpec describes one target field in the mapping UI.
type FieldSpec struct {
	Key      Field
	Required bool
}

// Fields is the stable order used by the mapping UI.
var Fields = []FieldSpec{
	{Key: FieldName, Required: true},
	{Key: FieldHost, Required: true},
	{Key: FieldPort},
	{Key: FieldUsername, Required: true},
	{Key: FieldAuthMethod},
	{Key: FieldPassword},
	{Key: FieldKeyName},
	{Key: FieldKeyPublicKey},
	{Key: FieldFolderPath},
	{Key: FieldEnvironment},
	{Key: FieldProject},
	{Key: FieldTags},
	{Key: FieldNotes},
	{Key: FieldKeepAlive},
	{Key: FieldTermType},
	{Key: FieldProxyJump},
}

// Preview is a masked, read-only view of a CSV file.
type Preview struct {
	Headers    []string
	SampleRows [][]string
	TotalRows  int
	Provider   Provider
}

// ParsedRow is one data row, with Error set when that row cannot import.
type ParsedRow struct {
	Row    int
	Record Record
	Error  string
}

// Record contains the normalized values of one CSV row.
type Record struct {
	Name         string
	Host         string
	Port         int
	Username     string
	AuthMethod   model.AuthMode
	Password     string
	KeyName      string
	KeyPublicKey string
	FolderPath   []string
	Environment  string
	Project      string
	Tags         []string
	Notes        string
	KeepAlive    int
	TermType     string
	ProxyJump    string
}

// Result is the outcome of importing one row.
type Result struct {
	Row    int
	Name   string
	Host   string
	Status string
	Error  string
}

const (
	StatusImported = "imported"
	StatusUpdated  = "updated"
	StatusSkipped  = "skipped"
	StatusFailed   = "failed"
)

// Summary is the aggregate result of an import.
type Summary struct {
	Total    int
	Imported int
	Updated  int
	Skipped  int
	Failed   int
	Results  []Result
}

// Add records one row outcome.
func (s *Summary) Add(result Result) {
	s.Results = append(s.Results, result)
	switch result.Status {
	case StatusImported:
		s.Imported++
	case StatusUpdated:
		s.Updated++
	case StatusSkipped:
		s.Skipped++
	default:
		s.Failed++
	}
}

// DefaultValues returns the defaults used when a mapped cell is empty.
func DefaultValues() map[Field]string {
	return map[Field]string{
		FieldPort:       "22",
		FieldAuthMethod: string(model.AuthPassword),
		FieldFolderPath: "[]",
		FieldTags:       "[]",
		FieldKeepAlive:  "60",
		FieldTermType:   "xterm-256color",
	}
}

var commonAliases = map[Field][]string{
	FieldName:         {"name", "session name", "session", "profile", "profile name", "sessionname"},
	FieldHost:         {"host", "hostname", "host name", "server", "address", "addr", "remote host", "remotehost"},
	FieldPort:         {"port", "port number", "ssh port", "portnumber"},
	FieldUsername:     {"username", "user", "user name", "login", "login name", "auto login username", "autologinusername"},
	FieldAuthMethod:   {"auth method", "auth", "authentication", "authentication method"},
	FieldPassword:     {"password", "pass", "login password"},
	FieldKeyName:      {"key name", "key_name", "identity name", "identity file", "private key", "key path"},
	FieldKeyPublicKey: {"public key", "key public key"},
	FieldFolderPath:   {"folder path", "folder", "group", "category", "path", "session path", "session folder", "bookmark group"},
	FieldEnvironment:  {"environment", "env"},
	FieldProject:      {"project", "project name"},
	FieldTags:         {"tags", "tag", "labels"},
	FieldNotes:        {"notes", "description", "comment"},
	FieldKeepAlive:    {"keep alive", "keepalive", "heartbeat"},
	FieldTermType:     {"terminal type", "terminal", "emulation", "terminal emulation"},
	FieldProxyJump:    {"proxy jump", "proxyjump"},
}

func providerAliases(provider Provider) map[Field][]string {
	result := make(map[Field][]string, len(commonAliases))
	for field, aliases := range commonAliases {
		result[field] = append([]string(nil), aliases...)
	}
	prepend := func(field Field, aliases ...string) {
		result[field] = append(aliases, result[field]...)
	}
	switch provider {
	case ProviderMSSH:
		result = make(map[Field][]string, len(Fields))
		for _, spec := range Fields {
			result[spec.Key] = []string{string(spec.Key)}
		}
	case ProviderPuTTY:
		prepend(FieldName, "saved session", "sessionname")
		prepend(FieldHost, "hostname")
		prepend(FieldPort, "portnumber")
		prepend(FieldUsername, "auto login username", "autologinusername")
	case ProviderSecureCRT:
		prepend(FieldName, "session")
		prepend(FieldFolderPath, "session path", "session folder")
		prepend(FieldTermType, "terminal emulation")
	case ProviderMobaXterm:
		prepend(FieldName, "bookmark", "bookmark name")
		prepend(FieldHost, "remote host", "remotehost")
		prepend(FieldFolderPath, "bookmark group")
	case ProviderMterm:
		result = map[Field][]string{
			FieldName:         {"name"},
			FieldHost:         {"addr", "host"},
			FieldPort:         {"port"},
			FieldUsername:     {"user", "username"},
			FieldAuthMethod:   {"auth", "auth_method"},
			FieldPassword:     {"password"},
			FieldKeyName:      {"key_name", "keyPath", "key_path"},
			FieldKeyPublicKey: {"key_public_key", "publicKey"},
			FieldFolderPath:   {"group", "folder_path"},
			FieldEnvironment:  {"environment"},
			FieldProject:      {"project"},
			FieldTags:         {"tags"},
			FieldNotes:        {"notes"},
			FieldKeepAlive:    {"keep_alive", "keepAlive"},
			FieldTermType:     {"term_type", "termType"},
			FieldProxyJump:    {"proxyJump", "proxy_jump"},
		}
	}
	return result
}

// NormalizeHeader returns the comparison key used for header aliases.
func NormalizeHeader(value string) string {
	value = strings.TrimSpace(strings.TrimPrefix(value, "\ufeff"))
	value = strings.ToLower(value)
	var b strings.Builder
	space := false
	for _, r := range value {
		if unicode.IsSpace(r) || r == '_' || r == '.' || r == '-' {
			if !space && b.Len() > 0 {
				b.WriteByte(' ')
				space = true
			}
			continue
		}
		b.WriteRune(r)
		space = false
	}
	return strings.TrimSpace(b.String())
}

// DetectProvider infers the CSV source dialect from its headers.
func DetectProvider(headers []string) Provider {
	values := make(map[string]bool, len(headers))
	for _, header := range headers {
		values[NormalizeHeader(header)] = true
	}
	containsAll := func(names ...string) bool {
		for _, name := range names {
			if !values[NormalizeHeader(name)] {
				return false
			}
		}
		return true
	}
	hasAny := func(names ...string) bool {
		for _, name := range names {
			if values[NormalizeHeader(name)] {
				return true
			}
		}
		return false
	}
	if containsAll("name", "host", "port", "username", "auth_method", "password", "key_name", "key_public_key", "folder_path", "environment", "project", "tags", "notes", "keep_alive", "term_type") {
		return ProviderMSSH
	}
	if hasAny("saved session", "sessionname", "autologinusername") {
		return ProviderPuTTY
	}
	if hasAny("session path", "session folder", "terminal emulation") {
		return ProviderSecureCRT
	}
	if hasAny("remote host", "remotehost", "bookmark", "bookmark group") {
		return ProviderMobaXterm
	}
	if containsAll("name", "addr", "port", "user", "auth") || (containsAll("name", "addr", "user") && hasAny("group", "proxyjump")) {
		return ProviderMterm
	}
	return ProviderCustom
}

// BuildMapping maps each target field to the first matching unused header.
func BuildMapping(provider Provider, headers []string) map[Field]string {
	available := make(map[string]string, len(headers))
	for _, header := range headers {
		normalized := NormalizeHeader(header)
		if normalized != "" {
			if _, exists := available[normalized]; !exists {
				available[normalized] = header
			}
		}
	}
	used := make(map[string]bool, len(headers))
	mapping := make(map[Field]string, len(Fields))
	aliasesByField := providerAliases(provider)
	for _, spec := range Fields {
		for _, alias := range aliasesByField[spec.Key] {
			header, ok := available[NormalizeHeader(alias)]
			if ok && !used[header] {
				mapping[spec.Key] = header
				used[header] = true
				break
			}
		}
	}
	return mapping
}

// MissingRequired lists required fields with neither a source nor a default.
func MissingRequired(mapping, defaults map[Field]string) []Field {
	var missing []Field
	for _, spec := range Fields {
		if !spec.Required {
			continue
		}
		if strings.TrimSpace(mapping[spec.Key]) == "" && strings.TrimSpace(defaults[spec.Key]) == "" {
			missing = append(missing, spec.Key)
		}
	}
	return missing
}

// PreviewFile reads a bounded CSV and returns masked sample rows.
func PreviewFile(path string) (Preview, error) {
	records, err := readRecords(path)
	if err != nil {
		return Preview{}, err
	}
	headers := append([]string(nil), records[0]...)
	preview := Preview{Headers: headers, TotalRows: len(records) - 1, Provider: DetectProvider(headers)}
	limit := len(records) - 1
	if limit > PreviewRows {
		limit = PreviewRows
	}
	preview.SampleRows = make([][]string, 0, limit)
	for _, source := range records[1 : limit+1] {
		row := append([]string(nil), source...)
		for i, header := range headers {
			if i < len(row) && sensitiveHeader(header) {
				row[i] = "******"
			}
		}
		preview.SampleRows = append(preview.SampleRows, row)
	}
	return preview, nil
}

// ParseFile applies field mapping and defaults, reporting malformed rows
// individually so valid rows can still be imported.
func ParseFile(path string, mapping, defaults map[Field]string) ([]ParsedRow, error) {
	records, err := readRecords(path)
	if err != nil {
		return nil, err
	}
	columns, err := validateMapping(records[0], mapping, defaults)
	if err != nil {
		return nil, err
	}
	resolvedDefaults := DefaultValues()
	for field, value := range defaults {
		resolvedDefaults[field] = value
	}
	rows := make([]ParsedRow, 0, len(records)-1)
	for index, values := range records[1:] {
		record, parseErr := parseRecord(index+2, values, columns, mapping, resolvedDefaults)
		row := ParsedRow{Row: index + 2, Record: record}
		if parseErr != nil {
			row.Error = parseErr.Error()
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func readRecords(path string) ([][]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.New("CSV 不是普通文件")
	}
	if info.Size() > MaxBytes {
		_ = file.Close()
		return nil, fmt.Errorf("CSV 超过 %d 字节限制", MaxBytes)
	}
	content, readErr := io.ReadAll(io.LimitReader(file, MaxBytes+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}
	if len(content) > MaxBytes {
		return nil, fmt.Errorf("CSV 超过 %d 字节限制", MaxBytes)
	}
	if !utf8.Valid(content) {
		return nil, errors.New("CSV 不是有效的 UTF-8 文件")
	}
	reader := csv.NewReader(bufio.NewReader(strings.NewReader(strings.TrimPrefix(string(content), "\ufeff"))))
	reader.ReuseRecord = false
	var records [][]string
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("解析 CSV：%w", err)
		}
		records = append(records, record)
		if len(records) > MaxRows+1 {
			return nil, fmt.Errorf("CSV 超过 %d 条数据行限制", MaxRows)
		}
	}
	if len(records) == 0 {
		return nil, errors.New("CSV 为空")
	}
	seen := make(map[string]bool, len(records[0]))
	for i, header := range records[0] {
		records[0][i] = strings.TrimSpace(strings.TrimPrefix(header, "\ufeff"))
		if records[0][i] == "" {
			return nil, fmt.Errorf("CSV 第 %d 列表头为空", i+1)
		}
		normalized := NormalizeHeader(records[0][i])
		if seen[normalized] {
			return nil, fmt.Errorf("CSV 表头重复：%s", records[0][i])
		}
		seen[normalized] = true
	}
	return records, nil
}

func validateMapping(headers []string, mapping, defaults map[Field]string) (map[string]int, error) {
	columns := make(map[string]int, len(headers))
	normalized := make(map[string]string, len(headers))
	for i, header := range headers {
		columns[header] = i
		normalized[NormalizeHeader(header)] = header
	}
	validFields := make(map[Field]bool, len(Fields))
	for _, spec := range Fields {
		validFields[spec.Key] = true
	}
	usedSources := make(map[string]Field, len(mapping))
	for _, spec := range Fields {
		field := spec.Key
		source, mapped := mapping[field]
		if !validFields[field] {
			return nil, fmt.Errorf("未知目标字段：%s", field)
		}
		if !mapped {
			continue
		}
		source = strings.TrimSpace(source)
		if source == "" {
			continue
		}
		key := NormalizeHeader(source)
		header, ok := normalized[key]
		if !ok {
			return nil, fmt.Errorf("CSV 中找不到表头：%s", source)
		}
		if previous, exists := usedSources[key]; exists {
			return nil, fmt.Errorf("外部表头 %q 同时映射到 %s 和 %s", header, previous, field)
		}
		usedSources[key] = field
		columns[source] = columns[header]
	}
	for field := range mapping {
		if !validFields[field] {
			return nil, fmt.Errorf("未知目标字段：%s", field)
		}
	}
	for field := range defaults {
		if !validFields[field] {
			return nil, fmt.Errorf("未知默认字段：%s", field)
		}
	}
	return columns, nil
}

func parseRecord(row int, values []string, columns map[string]int, mapping, defaults map[Field]string) (Record, error) {
	value := func(field Field) string {
		if source := strings.TrimSpace(mapping[field]); source != "" {
			if index, ok := columns[source]; ok && index < len(values) {
				if current := restoreCell(values[index]); strings.TrimSpace(current) != "" {
					return current
				}
			}
		}
		return restoreCell(defaults[field])
	}
	record := Record{
		Name:         strings.TrimSpace(value(FieldName)),
		Host:         normalizeHost(value(FieldHost)),
		Username:     strings.TrimSpace(value(FieldUsername)),
		AuthMethod:   normalizeAuthMethod(value(FieldAuthMethod)),
		Password:     value(FieldPassword),
		KeyName:      strings.TrimSpace(value(FieldKeyName)),
		KeyPublicKey: strings.TrimSpace(value(FieldKeyPublicKey)),
		Environment:  strings.TrimSpace(value(FieldEnvironment)),
		Project:      strings.TrimSpace(value(FieldProject)),
		Notes:        value(FieldNotes),
		TermType:     strings.TrimSpace(value(FieldTermType)),
		ProxyJump:    strings.TrimSpace(value(FieldProxyJump)),
	}
	if err := validateText("name", record.Name, 1, 128); err != nil {
		return record, err
	}
	if err := validateText("host", record.Host, 1, 255); err != nil {
		return record, err
	}
	if err := validateText("username", record.Username, 1, 128); err != nil {
		return record, err
	}
	port, err := parseInt("port", value(FieldPort), 1, 65535)
	if err != nil {
		return record, err
	}
	record.Port = port
	if record.KeepAlive, err = parseInt("keep_alive", value(FieldKeepAlive), 0, 86400); err != nil {
		return record, err
	}
	if record.FolderPath, err = parseList(value(FieldFolderPath), "/\\"); err != nil {
		return record, fmt.Errorf("folder_path 无效：%w", err)
	}
	if record.Tags, err = parseList(value(FieldTags), ",;|"); err != nil {
		return record, fmt.Errorf("tags 无效：%w", err)
	}
	if len(record.FolderPath) > 32 {
		return record, errors.New("folder_path 最多包含 32 项")
	}
	for _, folder := range record.FolderPath {
		if err := validateText("folder name", strings.TrimSpace(folder), 1, 128); err != nil {
			return record, err
		}
	}
	if len(record.Tags) > 64 {
		return record, errors.New("tags 最多包含 64 项")
	}
	for _, tag := range record.Tags {
		if err := validateText("tag", strings.TrimSpace(tag), 1, 32); err != nil {
			return record, err
		}
	}
	record.Tags = uniqueTags(record.Tags)
	if err := validateText("environment", record.Environment, 0, 64); err != nil {
		return record, err
	}
	if err := validateText("project", record.Project, 0, 64); err != nil {
		return record, err
	}
	if err := validateText("term_type", record.TermType, 1, 64); err != nil {
		return record, err
	}
	if utf8.RuneCountInString(record.Notes) > 2000 {
		return record, errors.New("notes 最多包含 2000 个字符")
	}
	if !validAuth(record.AuthMethod) {
		return record, fmt.Errorf("不支持的认证方式 %q", record.AuthMethod)
	}
	if row < 2 {
		return record, errors.New("无效的数据行号")
	}
	return record, nil
}

func normalizeHost(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "ssh://")
	if index := strings.LastIndex(value, "@"); index >= 0 {
		value = value[index+1:]
	}
	return strings.TrimSpace(value)
}

func normalizeAuthMethod(value string) model.AuthMode {
	normalized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(value), "_", " "), "-", " "))
	switch normalized {
	case "password", "pass", "pwd":
		return model.AuthPassword
	case "key", "public key", "private key", "publickey", "identity file", "identityfile":
		return model.AuthKey
	case "agent", "ssh agent":
		return model.AuthAgent
	case "keyboard interactive", "keyboardinteractive":
		return model.AuthKeyboardExec
	default:
		return model.AuthMode(strings.TrimSpace(value))
	}
}

func validAuth(method model.AuthMode) bool {
	switch method {
	case model.AuthAgent, model.AuthKey, model.AuthPassword, model.AuthKeyboardExec:
		return true
	default:
		return false
	}
}

func parseList(value, separators string) ([]string, error) {
	value = strings.TrimSpace(value)
	if value == "" || value == "[]" {
		return nil, nil
	}
	var result []string
	if strings.HasPrefix(value, "[") {
		if err := json.Unmarshal([]byte(value), &result); err != nil {
			return nil, err
		}
	} else {
		result = strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(separators, r) })
	}
	out := make([]string, 0, len(result))
	for _, item := range result {
		item = strings.TrimSpace(item)
		out = append(out, item)
	}
	return out, nil
}

func uniqueTags(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}

func validateText(name, value string, minimum, maximum int) error {
	length := utf8.RuneCountInString(value)
	if length < minimum || length > maximum {
		return fmt.Errorf("%s 长度必须在 %d–%d 之间", name, minimum, maximum)
	}
	return nil
}

func parseInt(name, value string, minimum, maximum int) (int, error) {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("%s 必须是整数", name)
	}
	if parsed < minimum || parsed > maximum {
		return 0, fmt.Errorf("%s 必须在 %d–%d 之间", name, minimum, maximum)
	}
	return parsed, nil
}

func restoreCell(value string) string {
	if len(value) >= 2 && value[0] == '\'' && strings.ContainsRune("=+-@", rune(value[1])) {
		return value[1:]
	}
	return value
}

func sensitiveHeader(header string) bool {
	key := strings.ToLower(strings.NewReplacer("_", "", " ", "", "-", "").Replace(header))
	return strings.Contains(key, "password") || strings.Contains(key, "passphrase") ||
		strings.Contains(key, "privatekey") || strings.Contains(key, "identityfile") ||
		key == "secret" || key == "pass" || key == "pwd"
}
