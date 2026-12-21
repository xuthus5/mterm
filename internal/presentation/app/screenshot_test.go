package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/pem"
	"flag"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/model"
)

var updateBaselines = flag.Bool("update-baselines", false, "rewrite docs/baselines screenshots")

func TestCaptureLayoutBaselines(t *testing.T) {
	if os.Getenv("CI") != "" && os.Getenv("MTERM_SCREENSHOT_BASELINES") == "" {
		t.Skip("layout screenshot baselines depend on host font rendering; run locally or set MTERM_SCREENSHOT_BASELINES=1")
	}
	baselineDir := filepath.Join("..", "..", "..", "docs", "baselines")
	if err := os.MkdirAll(baselineDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name        string
		tabs        int
		collapsed   bool
		dark        bool
		settings    bool
		hostForm    bool
		selected    bool
		keys        bool
		trusted     bool
		sessions    bool
		settingsTab int
	}{
		{name: "empty-dark", dark: true},
		{name: "empty-light", dark: false},
		{name: "single-dark", tabs: 1, dark: true},
		{name: "single-light", tabs: 1, dark: false},
		{name: "multi-dark", tabs: 2, dark: true},
		{name: "multi-light", tabs: 2, dark: false},
		{name: "collapsed-dark", tabs: 2, collapsed: true, dark: true},
		{name: "collapsed-light", tabs: 2, collapsed: true, dark: false},
		{name: "settings-light", dark: false, settings: true},
		{name: "settings-dark", dark: true, settings: true},
		{name: "about-light", dark: false, settings: true, settingsTab: settingsAboutTab},
		{name: "about-dark", dark: true, settings: true, settingsTab: settingsAboutTab},
		{name: "host-form-light", dark: false, hostForm: true},
		{name: "host-form-dark", dark: true, hostForm: true},
		{name: "selected-light", dark: false, selected: true},
		{name: "selected-dark", dark: true, selected: true},
		{name: "keys-light", dark: false, keys: true},
		{name: "keys-dark", dark: true, keys: true},
		{name: "trusted-light", dark: false, trusted: true},
		{name: "trusted-dark", dark: true, trusted: true},
		{name: "sessions-light", dark: false, sessions: true},
		{name: "sessions-dark", dark: true, sessions: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, harness := uiAppHarnessFixture(t)
			a.dark.Set(tc.dark)
			a.collapsed.Set(tc.collapsed)
			if tc.settings {
				a.openSettings()
				if tc.settingsTab != 0 {
					a.settingsTab.Set(tc.settingsTab)
				}
				if tc.settingsTab == settingsAboutTab {
					a.buildInfo = aboutTestInfo()
				}
			}
			if tc.hostForm {
				a.openHostForm(nil)
			}
			if tc.selected {
				a.expanded.Add("f:__loose")
				a.selected.Set("h1")
				a.nav.Set(1)
			}
			if tc.keys {
				a.nav.Set(0)
				dir := filepath.Join(t.TempDir(), ".ssh")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				seed := make([]byte, ed25519.SeedSize)
				for i := range seed {
					seed[i] = byte(i + 1)
				}
				privateKey := ed25519.NewKeyFromSeed(seed)
				block, err := ssh.MarshalPrivateKey(privateKey, "mterm")
				if err != nil {
					t.Fatal(err)
				}
				keyPath := filepath.Join(dir, "id_ed25519")
				if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
					t.Fatal(err)
				}
				signer, err := ssh.NewSignerFromKey(privateKey)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(keyPath+".pub", ssh.MarshalAuthorizedKey(signer.PublicKey()), 0o600); err != nil {
					t.Fatal(err)
				}
				a.keyVault.dir = dir
				a.openKeyManagement()
			}
			hosts := []model.Host{
				{ID: "h1", Name: "web-1", Addr: "10.0.0.10", User: "deploy"},
				{ID: "h2", Name: "db-1", Addr: "10.0.0.20", User: "deploy"},
			}
			if tc.trusted {
				hosts = []model.Host{
					{ID: "h1", Name: "web-1", Addr: "10.0.0.10", User: "deploy"},
					{ID: "h2", Name: "production-bastion-with-a-very-long-session-name", Addr: "2408:8256:3384:848:980d:5110:f950:4", Port: 30022, User: "root"},
				}
			}
			a.hosts.Set(hosts)
			if tc.trusted {
				a.nav.Set(0)
				makeSigner := func(offset byte) ssh.Signer {
					seed := make([]byte, ed25519.SeedSize)
					for i := range seed {
						seed[i] = offset + byte(i)
					}
					signer, err := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(seed))
					if err != nil {
						t.Fatal(err)
					}
					return signer
				}
				firstSigner := makeSigner(11)
				secondSigner := makeSigner(53)
				longHost := "[2408:8256:3384:848:980d:5110:f950:4]:30022"
				harness.hostKeys.Entries = []model.TrustedHostEntry{
					{Host: "10.0.0.10", Type: firstSigner.PublicKey().Type(), Fingerprint: ssh.FingerprintSHA256(firstSigner.PublicKey())},
					{Host: longHost, Type: firstSigner.PublicKey().Type(), Fingerprint: ssh.FingerprintSHA256(firstSigner.PublicKey())},
					{Host: longHost, Type: secondSigner.PublicKey().Type(), Fingerprint: ssh.FingerprintSHA256(secondSigner.PublicKey()), Marker: "@cert-authority"},
				}
				a.openTrustedHosts()
			}
			if tc.sessions {
				a.nav.Set(0)
				a.overview.Set(0)
			}
			switch tc.tabs {
			case 0:
				a.tabs.Set(nil)
			case 1:
				a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "disconnected", err: "演示：等待重试"}})
			default:
				a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "disconnected", err: "演示：等待重试"},
					{key: "h2", title: "db-1", status: "disconnected", err: "演示：等待重试"}})
			}
			if tc.tabs <= 1 {
				a.tabIdx.Set(0)
			} else {
				a.tabIdx.Set(1)
			}
			view := func() { a.view(nil) }
			width, height := float32(1280), float32(800)
			if tc.settings {
				view = a.settingsWindowView
				width, height = 980, 720
			}
			tt := ui.NewTesterWith(view, width, height, ui.TesterOptions{Dark: tc.dark})
			got := tt.Image()
			path := filepath.Join(baselineDir, tc.name+".png")
			if *updateBaselines {
				if err := writePNG(path, got); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := readPNG(path)
			if err != nil {
				t.Fatalf("read baseline %s (run go test -run TestCaptureLayoutBaselines -update-baselines .): %v", path, err)
			}
			if diff := imageDiff(want, got); diff != 0 {
				t.Fatalf("baseline %s differs in %d pixels", path, diff)
			}
		})
	}
}

func writePNG(path string, img image.Image) error {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

func readPNG(path string) (*image.RGBA, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	rgba, ok := img.(*image.RGBA)
	if !ok {
		b := img.Bounds()
		rgba = image.NewRGBA(b)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				rgba.Set(x, y, img.At(x, y))
			}
		}
	}
	return rgba, nil
}

func TestSelectedSessionRowUsesBodyText(t *testing.T) {
	for _, tc := range []struct {
		name  string
		dark  bool
		rowBg color.RGBA
	}{
		{name: "light", rowBg: color.RGBA{R: 230, G: 228, B: 221, A: 255}},
		{name: "dark", dark: true, rowBg: color.RGBA{R: 37, G: 41, B: 46, A: 255}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := uiAppFixture(t)
			a.dark.Set(tc.dark)
			a.nav.Set(1)
			a.expanded.Add("f:__loose")
			a.selected.Set("h1")
			tt := ui.NewTesterWith(func() { a.view(nil) }, 1280, 800, ui.TesterOptions{Dark: tc.dark})
			tt.Frame()
			img := tt.Image()
			rowY := -1
			for y := 140; y < 320 && rowY < 0; y++ {
				matches := 0
				for x := 20; x < 210; x++ {
					if img.RGBAAt(x, y) == tc.rowBg {
						matches++
					}
				}
				if matches > 100 {
					rowY = y
				}
			}
			if rowY < 0 {
				t.Fatalf("selected row background %v not found", tc.rowBg)
			}
			best, worst := 0.0, 1.0
			for y := rowY + 4; y < rowY+28; y++ {
				for x := 55; x <= 150; x++ {
					lum := contrastLuminance(img.RGBAAt(x, y))
					if lum > best {
						best = lum
					}
					if lum < worst {
						worst = lum
					}
				}
			}
			if !tc.dark && worst > 0.35 {
				t.Fatalf("selected row text is too light on the light selection, lightness %.2f", worst)
			}
			if tc.dark && best < 0.65 {
				t.Fatalf("selected row text is too dark on the dark selection, lightness %.2f", best)
			}
		})
	}
}

func contrastLuminance(c color.RGBA) float64 {
	channel := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
}
