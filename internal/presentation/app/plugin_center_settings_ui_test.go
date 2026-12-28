package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/plugin"
)

func imageRGBAt(t *testing.T, img *image.RGBA, x, y int) (uint8, uint8, uint8) {
	t.Helper()
	if x < img.Rect.Min.X || x >= img.Rect.Max.X || y < img.Rect.Min.Y || y >= img.Rect.Max.Y {
		t.Fatalf("pixel (%d,%d) outside rendered image %v", x, y, img.Rect)
	}
	r, g, b, _ := img.At(x, y).RGBA()
	return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)
}

func assertPixelColor(t *testing.T, label string, gotR, gotG, gotB uint8, want s.Color) {
	t.Helper()
	if gotR != want.R || gotG != want.G || gotB != want.B {
		t.Fatalf("%s pixel = rgb(%d,%d,%d), want rgb(%d,%d,%d)", label, gotR, gotG, gotB, want.R, want.G, want.B)
	}
}

func TestPluginMarketInstallButtonHoverUsesAccentHover(t *testing.T) {
	target := runtime.GOOS + "-" + runtime.GOARCH
	entry := plugin.CatalogEntry{
		ID: "com.example.hover", Name: "Hover Plugin", Version: "1.0.0", Source: "community",
		Publisher: "Hover Publisher", PublisherKey: "hover-key", Trust: plugin.TrustThirdParty,
		Targets: []string{target}, Size: 2048, SHA256: strings.Repeat("a", 64), Description: "hover style test",
	}
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.CatalogData = application.PluginCatalog{
			Entries: []plugin.CatalogEntry{entry},
			Sources: []application.PluginSource{{ID: "community", Name: "Community", URL: "https://example.com/index.json", Enabled: true}},
		}
	})
	a.plugins.selected.Set(entry.ID)
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()

	button := accessInfo(t, tt, uiPluginInstall)
	if button.Bounds.W <= 10 || button.Bounds.H <= 10 {
		t.Fatalf("install button bounds = %+v", button.Bounds)
	}
	x := int(button.Bounds.X) + 5
	y := int(button.Bounds.Y + button.Bounds.H/2)
	beforeR, beforeG, beforeB := imageRGBAt(t, tt.Image(), x, y)
	assertPixelColor(t, "resting install button", beforeR, beforeG, beforeB, a.theme().Accent)

	tt.MoveTo(ui.Point{X: button.Bounds.X + button.Bounds.W/2, Y: button.Bounds.Y + button.Bounds.H/2})
	tt.Frame()
	button = accessInfo(t, tt, uiPluginInstall)
	x = int(button.Bounds.X) + 5
	y = int(button.Bounds.Y + button.Bounds.H/2)
	afterR, afterG, afterB := imageRGBAt(t, tt.Image(), x, y)
	assertPixelColor(t, "hovered install button", afterR, afterG, afterB, a.theme().AccentHover)
	if afterR == beforeR && afterG == beforeG && afterB == beforeB {
		t.Fatal("install button did not visually react to hover")
	}
	if afterR == a.theme().SurfaceHover.R && afterG == a.theme().SurfaceHover.G && afterB == a.theme().SurfaceHover.B {
		t.Fatal("install button hover fell back to the neutral surface hover color")
	}
}

func TestPluginCenterSettingsProxyWorkflow(t *testing.T) {
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Center = application.PluginCenterSettings{ProxyURL: "http://alice:secret@127.0.0.1:7890"}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()

	if _, ok := tt.Find(uiPluginSettingsTab); !ok {
		t.Fatalf("plugin settings tab missing: %v", tt.Texts())
	}
	if err := tt.Click(uiPluginSettingsTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.plugins.tab.Peek() != 3 {
		t.Fatalf("plugin settings tab = %d, want 3", a.plugins.tab.Peek())
	}
	for _, label := range []string{uiPluginSettingsTitle, uiPluginProxySectionTitle, uiPluginProxyURLLabel, uiPluginProxyCurrent, uiPluginProxyClear, uiPluginSave} {
		if !tt.HasExactText(label) && !hasAccessName(tt, label) {
			t.Fatalf("plugin settings page missing %q: %v", label, tt.Texts())
		}
	}
	initialStatus := fmt.Sprintf(uiPluginProxyActive, "http://alice:******@127.0.0.1:7890")
	if !tt.HasExactText(initialStatus) && !hasAccessName(tt, initialStatus) {
		t.Fatalf("redacted proxy status missing %q: %v", initialStatus, tt.Texts())
	}

	a.plugins.proxyInput.Set("http://alice:secret@127.0.0.1:7890/path")
	tt.Frame()
	if err := tt.Click(uiPluginSave); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := manager.PluginCenterSettings().ProxyURL; got != "http://alice:secret@127.0.0.1:7890" {
		t.Fatalf("invalid proxy URL changed manager settings: %q", got)
	}
	if !strings.HasPrefix(a.plugins.err.Peek(), uiPluginProxyInvalid) || strings.Contains(a.plugins.err.Peek(), "secret") {
		t.Fatalf("invalid proxy error = %q", a.plugins.err.Peek())
	}
	if !tt.HasExactText(a.plugins.err.Peek()) {
		t.Fatalf("invalid proxy error not rendered: %v", tt.Texts())
	}

	a.plugins.proxyInput.Set(" socks5://bob:new-secret@127.0.0.1:1080/ ")
	tt.Frame()
	if err := tt.Click(uiPluginSave); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		return a.plugins.busy.Peek() == "" && manager.PluginCenterSettings().ProxyURL == "socks5://bob:new-secret@127.0.0.1:1080" && a.plugins.notice.Peek() == uiPluginProxySaved
	})
	tt.Frame()
	if !tt.HasExactText(uiPluginProxySaved) {
		t.Fatalf("proxy saved notice missing: %v", tt.Texts())
	}
	input, ok := tt.AccessByRole(ui.RoleTextField, uiPluginProxyURLLabel)
	if !ok || input.Value != "socks5://bob:new-secret@127.0.0.1:1080" {
		t.Fatalf("proxy input = %+v, ok=%t", input, ok)
	}
	savedStatus := fmt.Sprintf(uiPluginProxyActive, "socks5://bob:******@127.0.0.1:1080")
	if !tt.HasExactText(savedStatus) && !hasAccessName(tt, savedStatus) {
		t.Fatalf("saved proxy status missing %q: %v", savedStatus, tt.Texts())
	}

	if err := tt.Click(uiPluginProxyClear); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		return a.plugins.busy.Peek() == "" && manager.PluginCenterSettings().ProxyURL == "" && a.plugins.notice.Peek() == uiPluginProxyCleared
	})
	tt.Frame()
	if !tt.HasExactText(uiPluginProxyCleared) || !tt.HasExactText(uiPluginProxySystem) {
		t.Fatalf("cleared proxy state missing: %v", tt.Texts())
	}
	input, _ = tt.AccessByRole(ui.RoleTextField, uiPluginProxyURLLabel)
	if input.Value != "" {
		t.Fatalf("proxy input retained cleared value: %q", input.Value)
	}

	// A narrow plugin-center window keeps the long proxy status inside its row.
	a.plugins.centerSettings.Set(application.PluginCenterSettings{ProxyURL: "socks5://bob:long-secret@proxy-with-a-very-long-hostname-for-layout.example.com:1080"})
	tt.Resize(860, 600)
	tt.Frame()
	status := fmt.Sprintf(uiPluginProxyActive, "socks5://bob:******@proxy-with-a-very-long-hostname-for-layout.example.com:1080")
	statusInfo := textAccessInfo(t, tt, status)
	labelInfo := textAccessInfo(t, tt, uiPluginProxyCurrent)
	assertColumnsOrdered(t, "proxy label", labelInfo.Bounds, "proxy status", statusInfo.Bounds)
	if statusInfo.Bounds.X+statusInfo.Bounds.W > 861 {
		t.Fatalf("proxy status escaped narrow plugin center: %+v", statusInfo.Bounds)
	}
}

func TestPluginCenterSettingsProxySaveFailureKeepsDraft(t *testing.T) {
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Center = application.PluginCenterSettings{ProxyURL: "http://127.0.0.1:7890"}
		manager.SetCenterSettingsFn = func(context.Context, application.PluginCenterSettings) error {
			return errors.New("disk unavailable")
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginSettingsTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.plugins.proxyInput.Set("http://127.0.0.1:8888")
	tt.Frame()
	if err := tt.Click(uiPluginSave); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		return a.plugins.busy.Peek() == "" && a.plugins.err.Peek() != ""
	})
	tt.Frame()
	if !strings.Contains(a.plugins.err.Peek(), "disk unavailable") || !strings.HasPrefix(a.plugins.err.Peek(), uiPluginProxySaveFailed) {
		t.Fatalf("proxy save error = %q", a.plugins.err.Peek())
	}
	if !tt.HasExactText(a.plugins.err.Peek()) {
		t.Fatalf("proxy save error not rendered: %v", tt.Texts())
	}
	input, ok := tt.AccessByRole(ui.RoleTextField, uiPluginProxyURLLabel)
	if !ok || input.Value != "http://127.0.0.1:8888" {
		t.Fatalf("failed save overwrote draft input: %+v, ok=%t", input, ok)
	}
	if got := a.plugins.centerSettings.Peek().ProxyURL; got != "http://127.0.0.1:7890" {
		t.Fatalf("failed save changed effective proxy = %q", got)
	}
}
