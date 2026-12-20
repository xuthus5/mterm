package sessionimport

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mterm/internal/domain/model"
	. "mterm/internal/domain/sessionimport"
)

func writeCSV(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDetectProvider(t *testing.T) {
	tests := []struct {
		name    string
		headers []string
		want    Provider
	}{
		{"mssh", []string{"name", "host", "port", "username", "auth_method", "password", "key_name", "key_public_key", "folder_path", "environment", "project", "tags", "notes", "keep_alive", "term_type"}, ProviderMSSH},
		{"putty", []string{"SessionName", "HostName", "PortNumber", "AutoLoginUsername"}, ProviderPuTTY},
		{"securecrt", []string{"Session", "Hostname", "Session Path", "Terminal Emulation"}, ProviderSecureCRT},
		{"mobaxterm", []string{"Bookmark", "Remote Host", "Port", "Username", "Bookmark Group"}, ProviderMobaXterm},
		{"mterm", []string{"name", "addr", "port", "user", "auth", "group"}, ProviderMterm},
		{"custom", []string{"label", "destination"}, ProviderCustom},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectProvider(tc.headers); got != tc.want {
				t.Fatalf("DetectProvider(%v) = %q, want %q", tc.headers, got, tc.want)
			}
		})
	}
}

func TestBuildMappingProviders(t *testing.T) {
	tests := []struct {
		provider Provider
		headers  []string
		want     map[Field]string
	}{
		{
			ProviderMSSH,
			[]string{"name", "host", "port", "username", "auth_method", "folder_path", "keep_alive", "term_type"},
			map[Field]string{FieldName: "name", FieldHost: "host", FieldPort: "port", FieldUsername: "username", FieldAuthMethod: "auth_method", FieldFolderPath: "folder_path", FieldKeepAlive: "keep_alive", FieldTermType: "term_type"},
		},
		{
			ProviderPuTTY,
			[]string{"Saved Session", "HostName", "PortNumber", "Auto Login Username", "Password"},
			map[Field]string{FieldName: "Saved Session", FieldHost: "HostName", FieldPort: "PortNumber", FieldUsername: "Auto Login Username", FieldPassword: "Password"},
		},
		{
			ProviderSecureCRT,
			[]string{"Session", "Hostname", "Username", "Session Path", "Terminal Emulation"},
			map[Field]string{FieldName: "Session", FieldHost: "Hostname", FieldUsername: "Username", FieldFolderPath: "Session Path", FieldTermType: "Terminal Emulation"},
		},
		{
			ProviderMobaXterm,
			[]string{"Bookmark", "Remote Host", "Port", "Username", "Bookmark Group", "Tags"},
			map[Field]string{FieldName: "Bookmark", FieldHost: "Remote Host", FieldPort: "Port", FieldUsername: "Username", FieldFolderPath: "Bookmark Group", FieldTags: "Tags"},
		},
		{
			ProviderMterm,
			[]string{"name", "addr", "port", "user", "auth", "group", "proxyJump", "keyPath"},
			map[Field]string{FieldName: "name", FieldHost: "addr", FieldPort: "port", FieldUsername: "user", FieldAuthMethod: "auth", FieldFolderPath: "group", FieldProxyJump: "proxyJump", FieldKeyName: "keyPath"},
		},
	}
	for _, tc := range tests {
		t.Run(string(tc.provider), func(t *testing.T) {
			got := BuildMapping(tc.provider, tc.headers)
			for field, want := range tc.want {
				if got[field] != want {
					t.Errorf("mapping[%s] = %q, want %q", field, got[field], want)
				}
			}
		})
	}
}

func TestNormalizeHeaderAndBOM(t *testing.T) {
	if got := NormalizeHeader("\ufeff  User_Name "); got != "user name" {
		t.Fatalf("NormalizeHeader = %q", got)
	}
	path := writeCSV(t, "bom.csv", "\ufeffname,host,port,username,password\nweb,127.0.0.1,22,deploy,secret\n")
	preview, err := PreviewFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Headers) != 5 || preview.Headers[0] != "name" {
		t.Fatalf("headers = %#v", preview.Headers)
	}
	if preview.SampleRows[0][4] != "******" {
		t.Fatalf("password preview = %q, want masked", preview.SampleRows[0][4])
	}
}

func TestPreviewLimitsRowsAndMasksSensitiveColumns(t *testing.T) {
	var b strings.Builder
	b.WriteString("name,host,port,username,password,passphrase,private_key,identity_file\n")
	for i := 0; i < PreviewRows+5; i++ {
		fmt.Fprintf(&b, "h%d,127.0.0.%d,22,deploy,secret-%d,pass-%d,key-%d,id-%d\n", i, i+1, i, i, i, i)
	}
	preview, err := PreviewFile(writeCSV(t, "preview.csv", b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if preview.TotalRows != PreviewRows+5 {
		t.Fatalf("TotalRows = %d", preview.TotalRows)
	}
	if len(preview.SampleRows) != PreviewRows {
		t.Fatalf("sample rows = %d, want %d", len(preview.SampleRows), PreviewRows)
	}
	for _, row := range preview.SampleRows {
		for _, index := range []int{4, 5, 6, 7} {
			if row[index] != "******" {
				t.Fatalf("sensitive cell %d = %q, want masked", index, row[index])
			}
		}
	}
}

func TestPreviewRejectsInvalidAndOversizedCSV(t *testing.T) {
	if _, err := PreviewFile(writeCSV(t, "empty.csv", "")); err == nil {
		t.Fatal("empty CSV was accepted")
	}
	if _, err := PreviewFile(writeCSV(t, "header.csv", "name,host,port,username\n")); err != nil {
		t.Fatalf("header-only CSV was rejected: %v", err)
	}
	if _, err := PreviewFile(writeCSV(t, "utf8.csv", "name,host\n\xff,127.0.0.1\n")); err == nil {
		t.Fatal("invalid UTF-8 was accepted")
	}
	big := filepath.Join(t.TempDir(), "large.csv")
	if err := os.WriteFile(big, make([]byte, MaxBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewFile(big); err == nil {
		t.Fatal("oversized CSV was accepted")
	}

	var b strings.Builder
	b.WriteString("name,host,port,username\n")
	for i := 0; i < MaxRows+1; i++ {
		fmt.Fprintf(&b, "h%d,127.0.0.1,22,deploy\n", i)
	}
	if _, err := PreviewFile(writeCSV(t, "rows.csv", b.String())); err == nil {
		t.Fatal("too many CSV rows were accepted")
	}
}

func TestMissingRequired(t *testing.T) {
	if got := MissingRequired(map[Field]string{FieldName: "name", FieldHost: "host", FieldPort: "22"}, nil); !reflect.DeepEqual(got, []Field{FieldUsername}) {
		t.Fatalf("missing = %#v, want username", got)
	}
	if got := MissingRequired(map[Field]string{FieldName: "name", FieldHost: "host"}, map[Field]string{FieldUsername: "deploy"}); len(got) != 0 {
		t.Fatalf("missing = %#v, want none", got)
	}
}

func TestValidateMappingRejectsUnknownValues(t *testing.T) {
	headers := []string{"Name", "Host", "Port", "User"}
	defaults := DefaultValues()
	tests := []struct {
		name    string
		mapping map[Field]string
		defs    map[Field]string
	}{
		{"unknown target", map[Field]string{Field("unsupported"): "Name"}, defaults},
		{"unknown header", map[Field]string{FieldName: "Missing"}, defaults},
		{"duplicate normalized header", map[Field]string{FieldName: "Name", FieldHost: "name"}, defaults},
		{"duplicate exact header", map[Field]string{FieldName: "Name", FieldHost: "Name"}, defaults},
		{"unknown default", nil, map[Field]string{Field("unsupported"): "value"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateMapping(headers, tc.mapping, tc.defs); err == nil {
				t.Fatal("invalid mapping was accepted")
			}
		})
	}
	if _, err := ValidateMapping(headers, map[Field]string{FieldName: " name ", FieldHost: "HOST"}, defaults); err != nil {
		t.Fatalf("valid normalized mapping was rejected: %v", err)
	}
}

func TestParseFileMapsFieldsAndPreservesPasswordWhitespace(t *testing.T) {
	path := writeCSV(t, "sessions.csv", "name,host,port,username,auth_method,password,key_name,key_public_key,folder_path,environment,project,tags,notes,keep_alive,term_type,proxy_jump\n"+
		"web,ssh://deploy@127.0.0.1,2222,deploy,key,  secret  ,id_ed25519,ssh-ed25519 AAAA,\"[\"\"Production\"\",\"\"Core\"\"]\",prod,billing,\"[\"\"critical\"\",\"\"web\"\"]\",note,30,xterm-256color,bastion\n")
	mapping := BuildMapping(ProviderMSSH, []string{"name", "host", "port", "username", "auth_method", "password", "key_name", "key_public_key", "folder_path", "environment", "project", "tags", "notes", "keep_alive", "term_type", "proxy_jump"})
	rows, err := ParseFile(path, mapping, DefaultValues())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Error != "" {
		t.Fatalf("rows = %#v", rows)
	}
	record := rows[0].Record
	if record.Name != "web" || record.Host != "127.0.0.1" || record.Port != 2222 || record.Username != "deploy" {
		t.Fatalf("record = %+v", record)
	}
	if record.AuthMethod != model.AuthKey || record.Password != "  secret  " || record.KeyName != "id_ed25519" || record.KeyPublicKey != "ssh-ed25519 AAAA" {
		t.Fatalf("auth record = %+v", record)
	}
	if !reflect.DeepEqual(record.FolderPath, []string{"Production", "Core"}) || !reflect.DeepEqual(record.Tags, []string{"critical", "web"}) {
		t.Fatalf("lists = %#v / %#v", record.FolderPath, record.Tags)
	}
	if record.Environment != "prod" || record.Project != "billing" || record.KeepAlive != 30 || record.TermType != "xterm-256color" || record.ProxyJump != "bastion" {
		t.Fatalf("optional fields = %+v", record)
	}
}

func TestParseFileAcceptsDelimitedListsAndDefaults(t *testing.T) {
	headers := []string{"name", "host", "port", "username", "folder_path", "tags", "auth_method", "keep_alive", "term_type"}
	path := writeCSV(t, "lists.csv", "name,host,port,username,folder_path,tags,auth_method,keep_alive,term_type\n"+
		"web,127.0.0.1,,deploy,Production/Core,\"critical,web\",agent,,\n")
	rows, err := ParseFile(path, BuildMapping(ProviderCustom, headers), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Error != "" {
		t.Fatalf("rows = %#v", rows)
	}
	record := rows[0].Record
	if record.Port != 22 || record.AuthMethod != model.AuthAgent || record.KeepAlive != 60 || record.TermType != "xterm-256color" {
		t.Fatalf("defaults = %+v", record)
	}
	if !reflect.DeepEqual(record.FolderPath, []string{"Production", "Core"}) || !reflect.DeepEqual(record.Tags, []string{"critical", "web"}) {
		t.Fatalf("lists = %#v / %#v", record.FolderPath, record.Tags)
	}
}

func TestParseFileIsolatesInvalidRows(t *testing.T) {
	headers := []string{"name", "host", "port", "username", "auth_method", "folder_path", "tags"}
	path := writeCSV(t, "mixed.csv", "name,host,port,username,auth_method,folder_path,tags\n"+
		"good,127.0.0.1,22,deploy,password,[],\"a,b\"\n"+
		"bad-port,127.0.0.1,nope,deploy,password,[],[]\n"+
		"bad-auth,127.0.0.2,22,deploy,unsupported,[],[]\n"+
		",127.0.0.3,22,deploy,password,[],[]\n"+
		"bad-json,127.0.0.4,22,deploy,password,\"[[\",[]\n")
	rows, err := ParseFile(path, BuildMapping(ProviderCustom, headers), DefaultValues())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want 5", len(rows))
	}
	if rows[0].Error != "" || rows[0].Record.Name != "good" {
		t.Fatalf("valid row = %#v", rows[0])
	}
	for _, index := range []int{1, 2, 3, 4} {
		if rows[index].Error == "" {
			t.Fatalf("row %d was not rejected: %#v", index+2, rows[index])
		}
	}
}
