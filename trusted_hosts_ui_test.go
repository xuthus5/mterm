package main

import (
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"mterm/internal/hostkey"
	"mterm/internal/model"
)

func testPublicKey(t *testing.T, seed byte) ssh.PublicKey {
	t.Helper()
	raw := make([]byte, ed25519.SeedSize)
	for i := range raw {
		raw[i] = seed + byte(i)
	}
	privateKey := ed25519.NewKeyFromSeed(raw)
	publicKey, err := ssh.NewPublicKey(privateKey.Public())
	if err != nil {
		t.Fatal(err)
	}
	return publicKey
}

func writeTrustedHostsFixture(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTrustedHostsNavigationOpensManagementPage(t *testing.T) {
	key := testPublicKey(t, 1)
	a := uiAppFixture(t)
	a.knownPath = writeTrustedHostsFixture(t, knownhosts.Line([]string{"127.0.0.1"}, key))
	a.nav.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	if err := tt.Click(uiT159); err != nil {
		t.Fatal(err)
	}
	if a.overview.Peek() != 3 {
		t.Fatalf("overview page = %d, want trusted hosts", a.overview.Peek())
	}
	if _, ok := tt.Find(uiT251); !ok {
		t.Fatal("trusted hosts management page did not render")
	}
	if _, ok := tt.Find(uiT094); !ok {
		t.Fatal("trusted hosts management page is missing refresh")
	}
	if !tt.HasExactText("127.0.0.1") {
		t.Fatalf("trusted hosts management page is missing the trusted host: %v", tt.Texts())
	}
}

func TestTrustedHostsPageShowsEmptyState(t *testing.T) {
	a := uiAppFixture(t)
	a.knownPath = filepath.Join(t.TempDir(), "known_hosts")
	a.nav.Set(0)
	a.openTrustedHosts()
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	if !tt.HasExactText(uiT361) || !tt.HasExactText(uiT775) {
		t.Fatalf("trusted hosts empty state is incomplete: %v", tt.Texts())
	}
}

func TestTrustedHostsPageGroupsMatchesSearchesAndDeletes(t *testing.T) {
	firstKey := testPublicKey(t, 1)
	secondKey := testPublicKey(t, 2)
	firstLine := knownhosts.Line([]string{"127.0.0.1"}, firstKey)
	secondLine := knownhosts.Line([]string{"127.0.0.1"}, secondKey)
	remoteLine := knownhosts.Line([]string{"[127.0.0.2]:1"}, firstKey)
	a := uiAppFixture(t)
	a.knownPath = writeTrustedHostsFixture(t, firstLine, secondLine, remoteLine)
	a.nav.Set(0)
	a.openTrustedHosts()

	rows := groupTrustedHostRows(a.trustedEntries.Peek())
	if len(rows) != 2 {
		t.Fatalf("grouped trusted hosts = %d, want 2", len(rows))
	}
	var local trustedHostRow
	for _, row := range rows {
		if row.Host == "127.0.0.1" {
			local = row
		}
	}
	if local.EntryCount != 2 || len(local.Fingerprints) != 2 {
		t.Fatalf("grouped host row = %+v, want two fingerprints", local)
	}

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if !tt.HasExactText(fmt.Sprintf(uiT777, 3)) {
		t.Fatalf("trusted hosts count is missing: %v", tt.Texts())
	}
	if !tt.HasExactText("web-1") || !tt.HasExactText("db-1") {
		t.Fatalf("matched sessions are missing from trusted hosts page: %v", tt.Texts())
	}

	a.trustedQuery.Set("db-1")
	tt.Frame()
	if tt.HasExactText("127.0.0.1") {
		t.Fatal("search by session name kept the non-matching host visible")
	}
	if !tt.HasExactText("[127.0.0.2]:1") || !tt.HasExactText("db-1") {
		t.Fatalf("search by session name hid the matching trusted host: %v", tt.Texts())
	}
	if !tt.HasExactText(fmt.Sprintf(uiT777, 1)) {
		t.Fatal("filtered trusted hosts count did not update")
	}

	a.trustedQuery.Set("")
	tt.Frame()
	if err := tt.Click(fmt.Sprintf("%s %s", uiT088, "127.0.0.1")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.trustedDeleteOpen.Peek() {
		t.Fatal("trusted host delete confirmation did not open")
	}
	if !tt.HasExactText(fmt.Sprintf(uiT779, "127.0.0.1")) {
		t.Fatalf("delete confirmation is missing the host: %v", tt.Texts())
	}
	if err := tt.Click(uiT422); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	entries, err := hostkey.List(a.knownPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Host != "[127.0.0.2]:1" {
		t.Fatalf("entries after delete = %+v, want only the remote host", entries)
	}
	if tt.HasExactText("127.0.0.1") {
		t.Fatal("deleted trusted host is still visible")
	}
	if !tt.HasExactText("[127.0.0.2]:1") {
		t.Fatal("unrelated trusted host disappeared after delete")
	}
}

func TestTrustedHostsColumnsUseRightPaneWithoutOverlap(t *testing.T) {
	firstKey := testPublicKey(t, 3)
	secondKey := testPublicKey(t, 4)
	knownPath := writeTrustedHostsFixture(t,
		knownhosts.Line([]string{"127.0.0.1"}, firstKey),
		knownhosts.Line([]string{"[127.0.0.2]:1"}, secondKey),
	)
	for _, tc := range []struct {
		name      string
		width     float32
		fullTable bool
	}{
		{name: "wide", width: 1280, fullTable: true},
		{name: "compact", width: 900, fullTable: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := uiAppFixture(t)
			a.knownPath = knownPath
			a.nav.Set(0)
			a.winW.Set(tc.width)
			a.openTrustedHosts()
			tt := ui.NewTester(func() { a.view(nil) }, tc.width, 800)
			tt.Frame()
			defer tt.Close()

			host := textAccessInfo(t, tt, "127.0.0.1")
			fingerprint := textAccessInfo(t, tt, ssh.FingerprintSHA256(firstKey))
			action := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT088, "127.0.0.1"))
			if host.Bounds.X <= a.sideW.Peek() {
				t.Fatalf("trusted host table starts at %.1f, inside sidebar width %.1f", host.Bounds.X, a.sideW.Peek())
			}
			assertColumnsOrdered(t, "host", host.Bounds, "fingerprint", fingerprint.Bounds)
			assertColumnsOrdered(t, "fingerprint", fingerprint.Bounds, "action", action.Bounds)
			if tc.fullTable {
				session := textAccessInfo(t, tt, "web-1")
				assertColumnsOrdered(t, "host", host.Bounds, "session", session.Bounds)
				assertColumnsOrdered(t, "session", session.Bounds, "fingerprint", fingerprint.Bounds)
				if !tt.HasExactText(uiT771) || !tt.HasExactText(uiT772) {
					t.Fatal("wide trusted host table is missing secondary columns")
				}
			} else if tt.HasExactText(uiT771) || tt.HasExactText(uiT772) {
				t.Fatal("compact trusted host table did not hide secondary columns")
			}
		})
	}
}

func TestTrustedHostsLongHostDoesNotOverlapSessionColumn(t *testing.T) {
	longHost := "very-long-production-bastion-with-many-segments.internal.example.com"
	a := uiAppFixture(t)
	a.hosts.Set([]model.Host{{ID: "long", Name: "production-bastion", Addr: longHost, Port: 22, User: "deploy"}})
	key := testPublicKey(t, 9)
	a.knownPath = writeTrustedHostsFixture(t,
		knownhosts.Line([]string{longHost}, key),
		knownhosts.Line([]string{"[2001:db8:1234:5678:9abc:def0:1234:5678]:2222"}, key),
	)
	a.nav.Set(0)
	a.openTrustedHosts()
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	host := textAccessInfo(t, tt, longHost)
	session := textAccessInfo(t, tt, "production-bastion")
	fingerprint := textAccessInfo(t, tt, ssh.FingerprintSHA256(key))
	assertColumnsOrdered(t, "host", host.Bounds, "session", session.Bounds)
	assertColumnsOrdered(t, "session", session.Bounds, "fingerprint", fingerprint.Bounds)
	if host.Bounds.W > trustedHostMaxWidth+0.01 {
		t.Fatalf("host column width = %.1f, want at most %.1f", host.Bounds.W, float32(trustedHostMaxWidth))
	}
}

func TestTrustedHostEndpointMatching(t *testing.T) {
	session := model.Host{Name: "web", Addr: "127.0.0.1", Port: 2222}
	cases := []struct {
		hostField string
		session   model.Host
		want      bool
	}{
		{hostField: "127.0.0.1", session: session, want: true},
		{hostField: "[127.0.0.1]:2222", session: session, want: true},
		{hostField: "[127.0.0.1]:22", session: session, want: false},
		{hostField: "*.example.com", session: model.Host{Addr: "api.example.com", Port: 22}, want: true},
		{hostField: "*.example.com,!bad.example.com", session: model.Host{Addr: "bad.example.com", Port: 22}, want: false},
		{hostField: "host-a,host-b", session: model.Host{Addr: "HOST-B", Port: 22}, want: true},
		{hostField: "|1|hashed|value", session: session, want: false},
		{hostField: "[::1]:2222", session: model.Host{Addr: "::1", Port: 2222}, want: true},
	}
	for _, tc := range cases {
		if got := trustedHostFieldMatchesSession(tc.hostField, tc.session); got != tc.want {
			t.Errorf("trustedHostFieldMatchesSession(%q, %+v) = %v, want %v", tc.hostField, tc.session, got, tc.want)
		}
	}
}

func TestTrustedHostRowsFilterBySessionGroupAndFingerprint(t *testing.T) {
	key := testPublicKey(t, 7)
	fingerprint := ssh.FingerprintSHA256(key)
	rows := groupTrustedHostRows([]hostkey.Entry{
		{Host: "api.example.com", Type: "ssh-ed25519", Fingerprint: fingerprint},
		{Host: "api.example.com", Type: "ssh-rsa", Fingerprint: "SHA256:other", Marker: "@cert-authority"},
	})
	if len(rows) != 1 || rows[0].EntryCount != 2 || len(rows[0].Fingerprints) != 2 {
		t.Fatalf("grouped entries = %+v", rows)
	}
	if len(rows[0].Algorithms) != 2 || len(rows[0].Markers) != 1 {
		t.Fatalf("grouped metadata = %+v", rows[0])
	}
	rows[0].Sessions = []model.Host{{Name: "production-api", Addr: "api.example.com", Port: 22, User: "deploy", GroupID: "g1"}}
	groups := map[string]string{"g1": "production"}

	for _, query := range []string{"production", "deploy", "ssh-rsa", "other"} {
		if got := filterTrustedHostRows(rows, groups, query); len(got) != 1 {
			t.Errorf("query %q returned %d rows, want 1", query, len(got))
		}
	}
	if got := filterTrustedHostRows(rows, groups, "not-present"); len(got) != 0 {
		t.Errorf("non-matching query returned %d rows", len(got))
	}
}
