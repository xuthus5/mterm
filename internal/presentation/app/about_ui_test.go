package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/buildinfo"
)

func aboutTestInfo() buildinfo.Info {
	return buildinfo.Info{
		Version:     "0.1.0",
		Channel:     buildinfo.ChannelStable,
		Commit:      "abcdef1234567890abcdef1234567890abcdef12",
		BuildDate:   "2026-12-21T12:34:56Z",
		Dirty:       true,
		GoVersion:   "go1.27.5",
		MyGoVersion: "v1.0.0-beta.11",
		Platform:    "linux",
		Arch:        "amd64",
	}
}

func clickAccessNamed(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	info, ok := tt.AccessNamed(name)
	if !ok {
		t.Fatalf("missing accessible element %q", name)
	}
	if info.Bounds.W <= 0 || info.Bounds.H <= 0 {
		t.Fatalf("accessible element %q is not visible: %+v", name, info.Bounds)
	}
	tt.ClickAt(info.Bounds.Center())
	tt.Frame()
}

func TestAboutPageLayoutAndAccessibility(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	a.buildInfo = aboutTestInfo()
	a.loadSettingsForm()
	a.settingsTab.Set(settingsAboutTab)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()

	shortcuts := accessInfo(t, tt, uiT184)
	about := accessInfo(t, tt, uiT1120)
	if shortcuts.Bounds.X != about.Bounds.X || shortcuts.Bounds.Y >= about.Bounds.Y {
		t.Fatalf("about navigation is not after shortcuts: shortcuts=%+v about=%+v", shortcuts.Bounds, about.Bounds)
	}

	for _, text := range []string{
		uiT1120, uiT1121, "mterm", "v0.1.0", uiT1142, uiT1122,
		uiT1127, uiT1128, uiT1129, uiT1130, uiT1131, uiT1132, aboutLicenseName, uiT1133,
		uiT1134, uiT1135, uiT1136, uiT1137, uiT1138, uiT1139, uiT1140, uiT1141,
		"abcdef1-dirty", "go1.27.5", "MyGo v1.0.0-beta.11", "Linux / amd64",
		uiT1148, uiT1149, uiT1150, uiT1151, uiT1152,
	} {
		if !tt.HasExactText(text) {
			t.Errorf("about page is missing text %q", text)
		}
	}
	buildTime, _ := aboutBuildTime(a.buildInfo.BuildDate)
	if !tt.HasExactText(buildTime) {
		t.Errorf("about page is missing local build time %q", buildTime)
	}
	for _, url := range []string{
		"github.com/xuthus5/mterm",
		"github.com/xuthus5/mterm/issues",
		"github.com/xuthus5/mterm/releases",
		"github.com/xuthus5/mterm/tree/main/docs",
	} {
		if !tt.HasExactText(url) {
			t.Errorf("about page is missing repository URL %q", url)
		}
	}
	for _, label := range []string{uiT1123, uiT1126, uiT1153, uiT1154, uiT1155, uiT1156} {
		info, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || info.Bounds.W <= 0 {
			t.Errorf("about action %q is missing or inaccessible: %+v ok=%t", label, info, ok)
		}
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.TrimSpace(info.Name) == "" {
			t.Errorf("about page has an unnamed button at %+v", info.Bounds)
		}
	}
	if _, ok := tt.Find(uiT050); ok {
		t.Fatal("about page shows the settings save button")
	}
	if _, ok := tt.Find(uiT098); ok {
		t.Fatal("about page shows the settings cancel button")
	}
	if _, ok := tt.Find(uiT1044); !ok {
		t.Fatal("about page is missing the footer close button")
	}
}

func TestAboutPageLinksAndCopy(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	a.buildInfo = aboutTestInfo()
	var copied string
	a.copyText = func(text string) { copied = text }
	var opened []string
	a.openURL = func(url string) { opened = append(opened, url) }
	var toasts []string
	a.showToast = func(text string) { toasts = append(toasts, text) }
	a.loadSettingsForm()
	a.settingsTab.Set(settingsAboutTab)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(uiT1123); err != nil {
		t.Fatalf("click copy version info: %v", err)
	}
	want := aboutTestInfo().Diagnostics(buildinfo.AppName)
	if copied != want {
		t.Fatalf("copied diagnostics =\n%s\nwant:\n%s", copied, want)
	}
	if len(toasts) != 1 || toasts[0] != uiT1124 {
		t.Fatalf("copy toast = %v", toasts)
	}
	for _, secret := range []string{"MTERM_USER_DATA", "mterm.db", "password", "api_key", "server_token"} {
		if strings.Contains(strings.ToLower(copied), strings.ToLower(secret)) {
			t.Fatalf("diagnostics leaked %q: %s", secret, copied)
		}
	}

	if err := tt.Click(uiT1126); err != nil {
		t.Fatalf("click open repository: %v", err)
	}
	clickAccessNamed(t, tt, uiT1153)
	clickAccessNamed(t, tt, uiT1154)
	clickAccessNamed(t, tt, uiT1155)
	clickAccessNamed(t, tt, uiT1156)
	wantLinks := []string{aboutRepoURL, aboutIssuesURL, aboutReleasesURL, aboutDocsURL, aboutLicenseURL}
	if len(opened) != len(wantLinks) {
		t.Fatalf("opened links = %v, want %v", opened, wantLinks)
	}
	for i := range wantLinks {
		if opened[i] != wantLinks[i] {
			t.Fatalf("opened link %d = %q, want %q", i, opened[i], wantLinks[i])
		}
	}

	opened = nil
	toasts = nil
	a.openAboutURL("javascript:alert(1)")
	a.openAboutURL("http://example.com")
	if len(opened) != 0 {
		t.Fatalf("unsafe about URL was opened: %v", opened)
	}
	if len(toasts) != 2 || toasts[0] != uiT1157 || toasts[1] != uiT1157 {
		t.Fatalf("invalid URL toasts = %v", toasts)
	}
}

func TestAboutPageNarrowLayout(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	a.buildInfo = aboutTestInfo()
	a.loadSettingsForm()
	a.settingsTab.Set(settingsAboutTab)
	tt := ui.NewTesterWith(a.settingsWindowView, 820, 600, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()

	for _, info := range tt.AccessAll() {
		if info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		if info.Bounds.X+info.Bounds.W > 820.01 {
			t.Errorf("about element %q escapes 820px viewport: %+v", info.Name, info.Bounds)
		}
	}
	docsURL := textAccessInfo(t, tt, "github.com/xuthus5/mterm/tree/main/docs")
	if docsURL.Bounds.X+docsURL.Bounds.W > 820.01 {
		t.Fatalf("docs URL escapes narrow viewport: %+v", docsURL.Bounds)
	}
	if docsURL.Description != aboutDocsURL {
		t.Fatalf("docs URL tooltip = %q, want %q", docsURL.Description, aboutDocsURL)
	}
	if _, ok := tt.Find(uiT1044); !ok {
		t.Fatal("about close button is missing at compact height")
	}
	for _, label := range []string{uiT1123, uiT1126, uiT1153, uiT1154, uiT1155, uiT1156} {
		if _, ok := tt.AccessByRole(ui.RoleButton, label); !ok {
			t.Errorf("about action %q is missing at compact width", label)
		}
	}

	scrollAssistantSettings(t, tt, 520)
	for _, info := range tt.AccessAll() {
		if info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		if info.Bounds.X+info.Bounds.W > 820.01 {
			t.Errorf("scrolled about element %q escapes 820px viewport: %+v", info.Name, info.Bounds)
		}
	}
	for _, text := range []string{"abcdef1-dirty", "go1.27.5", "MyGo v1.0.0-beta.11", "Linux / amd64", uiT1152} {
		if !tt.HasExactText(text) {
			t.Errorf("scrolled about page is missing %q", text)
		}
	}
}

func TestAboutBuildInfoFallback(t *testing.T) {
	a := newApp()
	info := a.aboutBuildInfo()
	if info.Version != "dev" || info.Channel != buildinfo.ChannelDev ||
		info.GoVersion == "" || info.Platform == "" || info.Arch == "" {
		t.Fatalf("fallback about build info = %+v", info)
	}
}
