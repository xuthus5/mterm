package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"mterm/internal/model"
	"mterm/internal/store"
)

func TestKeyManagementNavigationOpensManagementPage(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if err := tt.Click(uiT139); err != nil {
		t.Fatal(err)
	}
	if got := a.overview.Peek(); got != 1 {
		t.Fatalf("overview page = %d, want key management", got)
	}
	if a.keyOpen.Peek() {
		t.Fatal("key management navigation opened the key generator")
	}
}

func TestKeyManagementOffersExplicitKeyGeneration(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.openKeyManagement()
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if err := tt.Click(uiT272); err != nil {
		t.Fatal(err)
	}
	if !a.keyOpen.Peek() {
		t.Fatal("generate key action did not open the generator")
	}
}

func TestKeyManagementScansRegistersAndDeletesSSHKeys(t *testing.T) {
	a := uiAppFixture(t)
	dir := filepath.Join(t.TempDir(), ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	a.keyVault.dir = dir
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "scan")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "id_scan")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath+".pub", ssh.MarshalAuthorizedKey(signer.PublicKey()), 0o644); err != nil {
		t.Fatal(err)
	}

	a.nav.Set(0)
	a.openKeyManagement()
	items := a.keyVault.items.Peek()
	if len(items) != 1 || !items[0].Local {
		t.Fatalf("scanned items = %#v", items)
	}
	if items[0].Fingerprint == "" {
		t.Fatal("scanned key has no fingerprint")
	}
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if err := tt.Click(uiT422); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT422); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("private key still exists: %v", err)
	}
	if _, err := os.Stat(keyPath + ".pub"); !os.IsNotExist(err) {
		t.Fatalf("public key still exists: %v", err)
	}
}

func TestKeyInventoryDeduplicatesExplicitAndHostKeys(t *testing.T) {
	f := model.File{
		Keys: []model.Identity{
			{ID: "k1", Name: "主密钥", Path: "/home/u/.ssh/id_ed25519"},
			{ID: "k2", Name: "部署密钥", Path: "/home/u/.ssh/id_deploy"},
		},
		Hosts: []model.Host{
			{ID: "h1", Name: "web", Auth: model.AuthKey, KeyPath: "/home/u/.ssh/id_ed25519"},
			{ID: "h2", Name: "db", Auth: model.AuthKey, KeyPath: "/home/u/.ssh/id_db"},
			{ID: "h3", Name: "agent", Auth: model.AuthAgent, KeyPath: "/home/u/.ssh/ignored"},
		},
	}
	items := keyInventory(f)
	if len(items) != 3 {
		t.Fatalf("inventory = %#v, want 3 unique paths", items)
	}
	if got := keyCount(f); got != 3 {
		t.Fatalf("keyCount = %d, want 3", got)
	}
	seen := map[string]bool{}
	for _, item := range items {
		seen[item.Path] = true
	}
	for _, path := range []string{"/home/u/.ssh/id_ed25519", "/home/u/.ssh/id_deploy", "/home/u/.ssh/id_db"} {
		if !seen[path] {
			t.Fatalf("inventory missing %s: %#v", path, items)
		}
	}
	if seen["/home/u/.ssh/ignored"] {
		t.Fatal("agent host key path must not count as an identity")
	}
}

func TestKeyVaultRevealIsExplicitAndClearsOnHide(t *testing.T) {
	a, keyPath, secret := keyVaultFixture(t)
	a.keyVault.selected.Set(keyPath)

	if a.keyVault.revealed.Peek() || a.keyVault.content.Peek() != "" {
		t.Fatal("private key content must be masked by default")
	}
	a.toggleKeyVaultReveal()
	if !a.keyVault.revealed.Peek() || a.keyVault.content.Peek() != secret {
		t.Fatalf("revealed = %v content = %q", a.keyVault.revealed.Peek(), a.keyVault.content.Peek())
	}

	a.toggleKeyVaultReveal()
	if a.keyVault.revealed.Peek() || a.keyVault.content.Peek() != "" {
		t.Fatal("hide must clear revealed content")
	}
}

func TestReadBoundedFileRejectsNonRegularAndOversize(t *testing.T) {
	dir := t.TempDir()
	if _, err := readBoundedFile(dir, 1024); err == nil {
		t.Fatal("directory accepted as a private key")
	}
	path := filepath.Join(dir, "large")
	if err := os.WriteFile(path, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readBoundedFile(path, 4); err == nil {
		t.Fatal("oversize private key accepted")
	}
}

func keyVaultFixture(t *testing.T) (*app, string, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "id_test")
	secret := "-----BEGIN OPENSSH PRIVATE KEY-----\nsecret-material\n-----END OPENSSH PRIVATE KEY-----\n"
	if err := os.WriteFile(keyPath, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutIdentity(model.Identity{Name: "test", Path: keyPath}); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.store = st
	return a, keyPath, secret
}
