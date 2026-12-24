package app

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/presentation/components"
	"mterm/internal/presentation/theme"
)

func TestParseSSHConfig(t *testing.T) {
	config := []byte(`
# Comments and blanks do not start hosts.
Host prod web
  HostName 10.0.0.10
  User deploy
  Port 2222
  IdentityFile "~/.ssh/id_prod"

Host staging
  HostName staging.example.com

Host jump-only
  HostName inner.example.com
  ProxyJump bastion

Host wildcard-*
  HostName ignored.example.com

Host *
  User ignored
`)
	got := parseSSHConfig(config, "fallback")
	want := []importedHost{
		{Name: "prod", Addr: "10.0.0.10", Port: 2222, User: "deploy", KeyPath: "~/.ssh/id_prod"},
		{Name: "web", Addr: "10.0.0.10", Port: 2222, User: "deploy", KeyPath: "~/.ssh/id_prod"},
		{Name: "staging", Addr: "staging.example.com", Port: 22, User: "fallback"},
		{Name: "jump-only", Addr: "inner.example.com", Port: 22, User: "fallback", ProxyJump: "bastion"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hosts = %#v, want %#v", got, want)
	}
}

func TestCertificateForFollowsOpenSSHConvention(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id_ed25519")
	certPath := keyPath + "-cert.pub"
	if err := os.WriteFile(certPath, []byte("certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := newHarnessApp(t)
	got, err := a.certificateFor(model.Host{KeyPath: keyPath})
	if err != nil || got != "certificate" {
		t.Fatalf("certificate = %q, %v", got, err)
	}
	if got, err := a.certificateFor(model.Host{KeyPath: filepath.Join(dir, "other")}); err != nil || got != "" {
		t.Fatalf("missing conventional certificate = %q, %v; want no error", got, err)
	}
}

func TestExplicitCertificateMustBeReadable(t *testing.T) {
	a, _ := newHarnessApp(t)
	if _, err := a.certificateFor(model.Host{KeyPath: "~/.ssh/id_ed25519", CertPath: filepath.Join(t.TempDir(), "missing-cert.pub")}); err == nil {
		t.Fatal("explicit missing certificate was silently ignored")
	}
}

func TestCertificateForConnectIgnoresNonKeyAuth(t *testing.T) {
	a, _ := newHarnessApp(t)
	missing := filepath.Join(t.TempDir(), "missing-cert.pub")
	for _, auth := range []model.AuthMode{model.AuthAgent, model.AuthPassword, model.AuthKeyboardExec} {
		got, err := a.certificateForConnect(model.Host{Auth: auth, CertPath: missing})
		if err != nil || got != "" {
			t.Fatalf("auth %q loaded certificate: %q, %v", auth, got, err)
		}
	}
}

func TestHostFormRejectsUnreadableExplicitCertificate(t *testing.T) {
	a := uiAppFixture(t)
	a.openHostForm(nil)
	a.form.addr.Set("127.0.0.1")
	a.form.user.Set("deploy")
	a.form.auth.Set(string(model.AuthKey))
	a.form.keyPath.Set("~/.ssh/id_ed25519")
	a.form.certPath.Set(filepath.Join(t.TempDir(), "missing-cert.pub"))
	a.saveHostForm()
	if !a.form.open.Peek() {
		t.Fatal("host form closed after a certificate read error")
	}
	if !strings.Contains(a.form.err.Peek(), "证书") {
		t.Fatalf("form error = %q", a.form.err.Peek())
	}
}

func TestNewHostFormDefaultsToPasswordWithClearPrompts(t *testing.T) {
	a := uiAppFixture(t)
	a.openHostForm(nil)
	if got := a.form.auth.Peek(); got != string(model.AuthPassword) {
		t.Fatalf("new host form auth = %q, want %q", got, model.AuthPassword)
	}

	tt := ui.NewTester(func() { a.hostFormDialog() }, 900, 760)
	tt.Frame()
	if !tt.HasExactText(uiT134) {
		t.Fatalf("password label is missing: %v", tt.Texts())
	}
	placeholders := make(map[string]bool)
	for _, info := range tt.AccessAll() {
		if info.Placeholder != "" {
			placeholders[info.Placeholder] = true
		}
	}
	for _, want := range []string{uiT1235, uiT013, "root", uiT377, uiT325} {
		if !placeholders[want] {
			t.Errorf("placeholder %q is missing from the new host form", want)
		}
	}
}

func TestHostFormStartupCommandSupportsMultilineAndDragResize(t *testing.T) {
	a := uiAppFixture(t)
	a.openHostForm(nil)
	a.form.addr.Set("127.0.0.9")
	a.form.user.Set("root")

	tt := ui.NewTester(func() { a.hostFormDialog() }, 900, 760)
	tt.Frame()
	defer tt.Close()

	area, ok := tt.AccessByRole(ui.RoleTextField, uiT279)
	if !ok {
		t.Fatal("startup command text area is missing")
	}
	tt.ClickAt(area.Bounds.Center())
	tt.Type("echo first")
	tt.Key(0, ui.KeyEnter)
	tt.Type("echo second")
	if got := a.form.startup.Peek(); got != "echo first\necho second" {
		t.Fatalf("startup command after Enter = %q", got)
	}

	grip, ok := tt.AccessByRole(ui.RoleSplitter, uiT1236)
	if !ok {
		t.Fatal("startup command resize grip is missing")
	}
	before := a.form.startupHeight.Peek()
	point := grip.Bounds.Center()
	tt.Drag(point, ui.Point{X: point.X, Y: point.Y + 40})
	if got, want := a.form.startupHeight.Peek(), before+40; got != want {
		t.Fatalf("startup height after drag = %.0f, want %.0f", got, want)
	}
	area, ok = tt.AccessByRole(ui.RoleTextField, uiT279)
	if !ok || area.Bounds.H < before+39 {
		t.Fatalf("startup text area bounds did not grow: %+v", area.Bounds)
	}

	if err := tt.Focus(uiT1236); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	if got, want := a.form.startupHeight.Peek(), before+40+components.ResizableTextAreaKeyboardStep; got != want {
		t.Fatalf("startup height after keyboard resize = %.0f, want %.0f", got, want)
	}
	tt.Key(0, ui.KeyEnd)
	if got := a.form.startupHeight.Peek(); got != components.ResizableTextAreaMaxHeight {
		t.Fatalf("startup height after End = %.0f, want max", got)
	}
	tt.Key(0, ui.KeyHome)
	if got := a.form.startupHeight.Peek(); got != components.ResizableTextAreaMinHeight {
		t.Fatalf("startup height after Home = %.0f, want min", got)
	}

	a.saveHostForm()
	hosts, err := a.services.Hosts.List()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, host := range hosts {
		if host.Addr != "127.0.0.9" {
			continue
		}
		found = true
		if host.Startup != "echo first\necho second" {
			t.Fatalf("saved startup command = %q", host.Startup)
		}
	}
	if !found {
		t.Fatal("host with multiline startup command was not saved")
	}
}

func TestHostFormRoundTripsCertificatePath(t *testing.T) {
	a := uiAppFixture(t)
	h := model.Host{ID: "h-cert", Name: "cert", Addr: "127.0.0.1", Port: 22, User: "deploy",
		Auth: model.AuthKey, KeyPath: "~/.ssh/id_ed25519", CertPath: "~/.ssh/id_ed25519-cert.pub"}
	if _, err := a.services.Hosts.Save(h); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	a.openHostForm(&h)
	if got := a.form.certPath.Peek(); got != h.CertPath {
		t.Fatalf("form certificate path = %q, want %q", got, h.CertPath)
	}
}

func TestCertificateAuthIsOfferedByTheHostForm(t *testing.T) {
	a := uiAppFixture(t)
	a.openHostForm(nil)
	a.form.auth.Set(string(model.AuthKey))
	tt := ui.NewTester(func() { a.hostFormDialog() }, 900, 760)
	if !tt.HasExactText(uiT023) {
		t.Fatalf("certificate field is missing from the host form: %v", tt.Texts())
	}
}

func TestParseSSHConfigFirstValueWins(t *testing.T) {
	// OpenSSH takes the first value of an option within a Host block.
	config := []byte("Host a\n  HostName first\n  User deploy\n  User root\n")
	got := parseSSHConfig(config, "fallback")
	if len(got) != 1 || got[0].Addr != "first" || got[0].User != "deploy" {
		t.Fatalf("hosts = %#v", got)
	}
}

func TestSanitizeTerminalTitle(t *testing.T) {
	if got := sanitizeTerminalTitle("  build\x1b]0;alert\x07  "); got != "build]0;alert" {
		t.Fatalf("control chars: %q", got)
	}
	long := strings.Repeat("界", 81)
	if got := sanitizeTerminalTitle(long); len([]rune(got)) != 80 {
		t.Fatalf("long title runes = %d, want 80", len([]rune(got)))
	}
	if got := sanitizeTerminalTitle("  \n\t  "); got != "" {
		t.Fatalf("empty title = %q", got)
	}
}

func TestRecentHostsPrefersLastConnection(t *testing.T) {
	now := time.Now()
	hosts := []model.Host{
		{ID: "never"},
		{ID: "old", LastConnectedAt: now.Add(-time.Hour)},
		{ID: "new", LastConnectedAt: now},
	}
	got := recentHosts(hosts, 2)
	if len(got) != 2 || got[0].ID != "new" || got[1].ID != "old" {
		t.Fatalf("recent hosts = %#v", got)
	}
	if got := recentHosts(hosts, 1); len(got) != 1 || got[0].ID != "new" {
		t.Fatalf("limited recent hosts = %#v", got)
	}
}

func TestErrorCategory(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "timeout"},
		{context.Canceled, "canceled"},
		{errors.New("unable to authenticate"), "auth"},
		{errors.New("host key mismatch"), "hostkey"},
		{errors.New("connection refused"), "refused"},
		{errors.New("no such host"), "dns"},
		{errors.New("network is unreachable"), "network"},
	}
	for _, tc := range cases {
		if got := errorCategory(tc.err); got != tc.want {
			t.Fatalf("errorCategory(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestThemeContrastAA(t *testing.T) {
	for _, preset := range theme.AppThemePresets() {
		for _, dark := range []bool{false, true} {
			name := preset.ID
			if dark {
				name += "-dark"
			} else {
				name += "-light"
			}
			t.Run(name, func(t *testing.T) {
				a := newApp()
				a.appTheme.Set(preset.ID)
				a.dark.Set(dark)
				resolved := a.appThemeResolution()
				th := resolved.Theme
				for _, check := range []struct {
					name string
					fg   style.Color
					bg   style.Color
					min  float64
				}{
					{"body", th.Text, th.Background, 4.5},
					{"muted", th.TextMuted, th.Background, 4.5},
					{"control-border", th.BorderStrong, th.Background, 3},
					{"primary-text", th.AccentText, th.Accent, 4.5},
					{"danger-text", resolved.Tokens.OnDanger, th.Danger, 4.5},
				} {
					if got := contrastRatio(check.fg, check.bg); got < check.min {
						t.Errorf("%s contrast %.2f, want >= %.1f", check.name, got, check.min)
					}
				}
			})
		}
	}
}

func TestNewYorkDefaultsToLight(t *testing.T) {
	if model.DefaultSettings().Dark {
		t.Fatal("new installs must default to the light appearance")
	}
	a := newApp()
	if a.dark.Peek() {
		t.Fatal("newApp must start in the light appearance")
	}
	light := a.theme()
	if light.Dark || light.Background != style.Hex("#F6F5F1") || light.Accent != style.Hex("#1D5AA6") {
		t.Fatalf("unexpected default theme: %+v", light)
	}
	dark := theme.NewYork(true)
	if !dark.Dark || dark.Background != style.Hex("#101113") || dark.Accent != style.Hex("#7EA6E8") {
		t.Fatalf("unexpected dark theme: %+v", dark)
	}
}

func contrastRatio(a, b style.Color) float64 {
	l1, l2 := relativeLuminance(a), relativeLuminance(b)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func relativeLuminance(c style.Color) float64 {
	channel := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
}
