package credential

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateEd25519AndCheck(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	priv, pub, pubKey, err := GenerateEd25519(dir, "id_test", "mterm test")
	if err != nil {
		t.Fatal(err)
	}
	info, err := CheckKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Exists || info.OpenPerm || info.Encrypted || info.PublicKey != pubKey {
		t.Fatalf("info = %+v, key = %q", info, pubKey)
	}
	b, err := os.ReadFile(pub)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), "ssh-ed25519 ") {
		t.Fatalf("public key file = %q", b)
	}
	stat, err := os.Stat(priv)
	if err != nil {
		t.Fatal(err)
	}
	if stat.Mode().Perm() != 0o600 {
		t.Fatalf("private mode = %o", stat.Mode().Perm())
	}
}

func TestGenerateRefusesExisting(t *testing.T) {
	dir := t.TempDir()
	if _, _, _, err := GenerateEd25519(dir, "id_test", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := GenerateEd25519(dir, "id_test", ""); err == nil {
		t.Fatal("overwrote existing key")
	}
	if _, _, _, err := GenerateEd25519(dir, "../x", ""); err == nil {
		t.Fatal("accepted traversal name")
	}
}

func TestScanDirFindsPrivateKeysOnly(t *testing.T) {
	dir := t.TempDir()
	private, _, publicKey, err := GenerateEd25519(dir, "id_test", "scan")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"config":          "Host example\n",
		"known_hosts":     "example ssh-ed25519 AAAA\n",
		"authorized_keys": publicKey + "\n",
		"notes.txt":       "not a key\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := ScanDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].Path != private || keys[0].PublicKey != publicKey {
		t.Fatalf("keys = %#v", keys)
	}
}

func TestCheckKeyWarnsOnOpenPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	priv, _, _, err := GenerateEd25519(dir, "id_open", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(priv, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := CheckKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if !info.OpenPerm {
		t.Fatal("open permissions not reported")
	}
}

func TestCheckKeyRejectsMissingAndBad(t *testing.T) {
	if _, err := CheckKey(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing key accepted")
	}
	path := filepath.Join(t.TempDir(), "bad")
	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckKey(path); err == nil {
		t.Fatal("bad key accepted")
	}
}

func TestCheckKeyNeverReturnsSecretInError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad")
	secret := "-----BEGIN OPENSSH PRIVATE KEY-----\nsecret\n-----END OPENSSH PRIVATE KEY-----"
	if err := os.WriteFile(path, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := CheckKey(path)
	if err == nil {
		t.Fatal("bad key accepted")
	}
	if strings.Contains(err.Error(), "secret") || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error leaked key: %v", err)
	}
}
