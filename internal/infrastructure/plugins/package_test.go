package plugins

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mterm/internal/domain/plugin"
)

type testPluginPackage struct {
	Dir         string
	Manifest    plugin.Manifest
	ManifestRaw []byte
	Output      string
	PublicKey   string
	PrivateKey  string
	Parsed      ParsedPackage
}

func testTarget() string { return runtime.GOOS + "-" + runtime.GOARCH }

func writeTestPluginDir(t *testing.T, dir string, manifest plugin.Manifest, extra map[string][]byte) []byte {
	t.Helper()
	if manifest.SchemaVersion == 0 {
		manifest.SchemaVersion = plugin.SchemaVersion
	}
	if manifest.APIVersion == "" {
		manifest.APIVersion = plugin.APIVersion
	}
	if manifest.ID == "" {
		manifest.ID = "com.example.fake"
	}
	if manifest.Name == "" {
		manifest.Name = "Fake Plugin"
	}
	if manifest.Version == "" {
		manifest.Version = "1.0.0"
	}
	if manifest.Publisher == "" {
		manifest.Publisher = "Fake Publisher"
	}
	if manifest.Target == "" {
		manifest.Target = testTarget()
	}
	if manifest.Runtime.Binary == "" {
		manifest.Runtime.Binary = "bin/fake-plugin"
	}
	if manifest.Runtime.Activation == "" {
		manifest.Runtime.Activation = plugin.ActivationLazy
	}
	if manifest.Update.APIVersion == "" {
		manifest.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "local-directory", URL: dir, Channel: "stable"}
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"manifest.json": raw}
	for name, data := range extra {
		files[name] = data
	}
	if _, ok := files[manifest.Runtime.Binary]; !ok {
		files[manifest.Runtime.Binary] = []byte("#!/bin/sh\nexit 0\n")
	}
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if name == manifest.Runtime.Binary {
			mode = 0o755
		}
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	return raw
}

func buildTestPackage(t *testing.T, manifest plugin.Manifest, extra map[string][]byte, keys ...string) testPluginPackage {
	t.Helper()
	dir := t.TempDir()
	raw := writeTestPluginDir(t, dir, manifest, extra)
	var pub, priv string
	if len(keys) == 0 {
		var err error
		pub, priv, err = GenerateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		keys = []string{priv}
	} else {
		priv = keys[0]
		decoded, err := decodePrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		pub = base64.StdEncoding.EncodeToString(decoded.Public().(ed25519.PublicKey))
	}
	out := filepath.Join(t.TempDir(), manifest.ID+".mterm-plugin")
	if err := SignPackageDirectory(dir, out, keys...); err != nil {
		t.Fatalf("sign package: %v", err)
	}
	parsed, err := ReadPackage(out, testTarget(), "")
	if err != nil {
		t.Fatalf("read signed package: %v", err)
	}
	return testPluginPackage{Dir: dir, Manifest: manifest, ManifestRaw: raw, Output: out, PublicKey: pub, PrivateKey: priv, Parsed: parsed}
}

func TestPluginSignatureRejectsTamperedPackage(t *testing.T) {
	pkg := buildTestPackage(t, plugin.Manifest{}, nil)
	if pkg.Parsed.PublisherKey != pkg.PublicKey {
		t.Fatalf("publisher key = %s, want %s", pkg.Parsed.PublisherKey, pkg.PublicKey)
	}
	wrongTarget := "linux-arm64"
	if testTarget() == wrongTarget {
		wrongTarget = "windows-amd64"
	}
	if _, err := ReadPackage(pkg.Output, wrongTarget, ""); err == nil {
		t.Fatal("package accepted for wrong target")
	}
	if _, err := ReadPackage(pkg.Output, testTarget(), "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="); err == nil {
		t.Fatal("package accepted for wrong pinned key")
	}

	tampered := filepath.Join(t.TempDir(), "tampered.mterm-plugin")
	writeRawPackage(t, tampered, func(files map[string][]byte) {
		files["bin/fake-plugin"] = []byte("#!/bin/sh\necho tampered\n")
	})
	if _, err := ReadPackage(tampered, testTarget(), pkg.PublicKey); err == nil {
		t.Fatal("tampered content signature accepted")
	}
	manifestTampered := filepath.Join(t.TempDir(), "manifest-tampered.mterm-plugin")
	writeRawPackage(t, manifestTampered, func(files map[string][]byte) {
		var m plugin.Manifest
		_ = json.Unmarshal(files["manifest.json"], &m)
		m.Description = "tampered"
		files["manifest.json"], _ = json.Marshal(m)
	})
	if _, err := ReadPackage(manifestTampered, testTarget(), pkg.PublicKey); err == nil {
		t.Fatal("tampered manifest accepted")
	}
	if err := VerifyPackageFile(pkg.Output, 0, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong package SHA-256 accepted")
	}
	if err := VerifyPackageFile(pkg.Output, fileSize(pkg.Output)+1, ""); err == nil {
		t.Fatal("wrong package size accepted")
	}
}

func TestPluginKeyRotationPolicy(t *testing.T) {
	_, oldPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	oldDecoded, _ := decodePrivateKey(oldPriv)
	oldPub := base64.StdEncoding.EncodeToString(oldDecoded.Public().(ed25519.PublicKey))
	newPub, newPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	rotated := buildTestPackage(t, plugin.Manifest{Version: "1.1.0"}, nil, newPriv, oldPriv)
	parsed, err := ReadPackage(rotated.Output, testTarget(), oldPub)
	if err != nil {
		t.Fatalf("old key countersigned rotation rejected: %v", err)
	}
	if parsed.PublisherKey != oldPub || parsed.RotatedKey != newPub {
		t.Fatalf("rotation keys = publisher %q rotated %q", parsed.PublisherKey, parsed.RotatedKey)
	}
	newOnly := buildTestPackage(t, plugin.Manifest{Version: "1.1.0"}, nil, newPriv)
	if _, err := ReadPackage(newOnly.Output, testTarget(), oldPub); err == nil {
		t.Fatal("new-key-only package accepted under pinned old key")
	}
}

func TestOfficialPluginEmbeddedKeyVerification(t *testing.T) {
	pub, err := decodePublicKey(OfficialPublisherKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		t.Fatalf("embedded official publisher key invalid: %v", err)
	}
	market, err := decodePublicKey(OfficialMarketKey)
	if err != nil || bytes.Equal(pub, market) {
		t.Fatal("official plugin and market keys must be separate valid Ed25519 keys")
	}
	pkg := buildTestPackage(t, plugin.Manifest{}, nil)
	// A non-official package signed by an ephemeral key must never verify as
	// official when checked against the embedded publisher key.
	if _, err := ReadPackage(pkg.Output, testTarget(), OfficialPublisherKey); err == nil {
		t.Fatal("third-party package accepted as official")
	}
}

func TestPluginArchivePathTraversalAndLimits(t *testing.T) {
	// Unsafe names are rejected even if the zip is otherwise well-formed.
	for _, name := range []string{"../evil", "/absolute", "C:/evil", `\\server\share\evil`, "assets/../../evil", "a//b", "bad\x00name"} {
		if _, ok := cleanArchiveName(name, false); ok {
			t.Fatalf("unsafe archive name accepted: %q", name)
		}
	}
	if _, ok := cleanArchiveName("assets/icon.svg", false); !ok {
		t.Fatal("normal archive name rejected")
	}
	base := func() map[string][]byte {
		return map[string][]byte{
			"manifest.json": []byte(`{"schemaVersion":1,"apiVersion":"mterm.plugin/v1","id":"com.example.demo","name":"Demo","version":"1.0.0","target":"` + testTarget() + `","runtime":{"binary":"bin/demo","activation":"lazy"},"update":{"apiVersion":"mterm.plugin-update/v1","provider":"local-directory","url":"/tmp","channel":"stable"}}`),
			"bin/demo":      []byte("#!/bin/sh\n"),
		}
	}
	cases := []struct {
		name   string
		mutate func(*zip.Writer)
	}{
		{"traversal", func(zw *zip.Writer) { writeZipEntry(t, zw, "../evil", []byte("x"), 0o644) }},
		{"symlink", func(zw *zip.Writer) { writeZipEntry(t, zw, "bin/link", []byte("target"), os.ModeSymlink|0o777) }},
		{"device", func(zw *zip.Writer) { writeZipEntry(t, zw, "bin/dev", []byte("x"), os.ModeDevice|0o600) }},
		{"duplicate", func(zw *zip.Writer) { writeZipEntry(t, zw, "bin/demo", []byte("other"), 0o755) }},
		{"directory-too-deep", func(zw *zip.Writer) { writeZipEntry(t, zw, strings.Repeat("a/", 18)+"file", []byte("x"), 0o644) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bad.mterm-plugin")
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			zw := zip.NewWriter(f)
			for name, data := range base() {
				writeZipEntry(t, zw, name, data, 0o644)
			}
			tc.mutate(zw)
			_ = zw.Close()
			_ = f.Close()
			if _, err := ReadPackage(path, testTarget(), ""); err == nil {
				t.Fatalf("unsafe archive %s accepted", tc.name)
			}
		})
	}
	// Oversized package file is rejected without allocating its contents.
	large := filepath.Join(t.TempDir(), "large.mterm-plugin")
	f, err := os.Create(large)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxPackageBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := ReadPackage(large, testTarget(), ""); err == nil {
		t.Fatal("oversized package accepted")
	}
	// Compression-ratio bomb.
	bomb := filepath.Join(t.TempDir(), "bomb.mterm-plugin")
	f, _ = os.Create(bomb)
	zw := zip.NewWriter(f)
	for name, data := range base() {
		writeZipEntry(t, zw, name, data, 0o644)
	}
	writeZipEntry(t, zw, "README.md", bytes.Repeat([]byte("0"), 2<<20), 0o644)
	_ = zw.Close()
	_ = f.Close()
	if _, err := ReadPackage(bomb, testTarget(), ""); err == nil {
		t.Fatal("compression bomb accepted")
	}
}

func TestPluginIconFallbackAndResourceLimits(t *testing.T) {
	m := plugin.Manifest{Entries: []plugin.Entry{{ID: "main", Location: plugin.EntrySessionToolbar, Label: "Main", Icon: "assets/icon.svg", Surface: plugin.SurfaceSessionDock, Scope: plugin.ScopeApplication}}}
	badSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, err := buildPackageRaw(t, m, map[string][]byte{"assets/icon.svg": badSVG}); err == nil {
		t.Fatal("unsafe SVG accepted")
	}
	for _, raw := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><image href="//evil.example/icon.svg"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><image href="../../secret.svg"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(https://evil.example/a)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(https://evil.example/a)}</style><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><iframe/></svg>`,
	} {
		if err := validateSVG([]byte(raw)); err == nil {
			t.Fatalf("unsafe SVG reference accepted: %s", raw)
		}
	}
	goodSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="g"/></defs><rect fill="url(#g)" href="#g"/></svg>`)
	if err := validateSVG(goodSVG); err != nil {
		t.Fatalf("internal SVG fragment reference rejected: %v", err)
	}
	dir := t.TempDir()
	writeTestPluginDir(t, dir, m, map[string][]byte{"assets/icon.svg": []byte("<svg")})
	if err := SignPackageDirectory(dir, filepath.Join(t.TempDir(), "bad.mterm-plugin"), testPrivateKey(t)); err == nil {
		t.Fatal("malformed SVG accepted")
	}
	tooLarge := append([]byte(`<svg xmlns="http://www.w3.org/2000/svg">`), bytes.Repeat([]byte(" "), maxPackageIcon)...)
	if _, err := buildPackageRaw(t, m, map[string][]byte{"assets/icon.svg": tooLarge}); err == nil {
		t.Fatal("oversized icon accepted")
	}
	readme := bytes.Repeat([]byte("a\x00b"), 10)
	dir = t.TempDir()
	writeTestPluginDir(t, dir, m, map[string][]byte{"README.md": readme})
	if err := SignPackageDirectory(dir, filepath.Join(t.TempDir(), "bad.mterm-plugin"), testPrivateKey(t)); err == nil {
		t.Fatal("control-character README accepted")
	}
}

func TestPluginPackageDeterministicSigning(t *testing.T) {
	dir := t.TempDir()
	writeTestPluginDir(t, dir, plugin.Manifest{ID: "com.example.deterministic"}, nil)
	_, priv, _ := GenerateKeyPair()
	first := filepath.Join(t.TempDir(), "first.mterm-plugin")
	second := filepath.Join(t.TempDir(), "second.mterm-plugin")
	if err := SignPackageDirectory(dir, first, priv); err != nil {
		t.Fatal(err)
	}
	if err := SignPackageDirectory(dir, second, priv); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(first)
	b, _ := os.ReadFile(second)
	if !bytes.Equal(a, b) {
		t.Fatal("signed package output is not deterministic")
	}
}

func buildPackageRaw(t *testing.T, manifest plugin.Manifest, extra map[string][]byte) (string, error) {
	t.Helper()
	dir := t.TempDir()
	writeTestPluginDir(t, dir, manifest, extra)
	_, priv, _ := GenerateKeyPair()
	out := filepath.Join(t.TempDir(), "test.mterm-plugin")
	err := SignPackageDirectory(dir, out, priv)
	return out, err
}

func testPrivateKey(t *testing.T) string {
	t.Helper()
	_, priv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

func writeRawPackage(t *testing.T, path string, mutate func(map[string][]byte)) {
	t.Helper()
	pkg := buildTestPackage(t, plugin.Manifest{}, nil)
	files := map[string][]byte{}
	for name, data := range pkg.Parsed.Files {
		files[name] = append([]byte(nil), data...)
	}
	mutate(files)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range files {
		mode := os.FileMode(0o644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		writeZipEntry(t, zw, name, data, mode)
	}
	_ = zw.Close()
	_ = f.Close()
}

func writeZipEntry(t *testing.T, zw *zip.Writer, name string, data []byte, mode os.FileMode) {
	t.Helper()
	header := &zip.FileHeader{Name: name, Method: zip.Deflate}
	header.SetMode(mode)
	w, err := zw.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
}
