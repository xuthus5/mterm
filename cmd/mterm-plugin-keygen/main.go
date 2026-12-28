// Command mterm-plugin-keygen creates an Ed25519 key pair for signing official
// plugin packages. The private key is written with owner-only permissions; the
// public key is printed for embedding in the host.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	dir := flag.String("o", ".", "directory for key files")
	base := flag.String("name", "mterm-official-plugin", "file name prefix")
	flag.Parse()
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		fmt.Fprintln(os.Stderr, "generate key:", err)
		os.Exit(1)
	}
	key := ed25519.NewKeyFromSeed(seed)
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "create key directory:", err)
		os.Exit(1)
	}
	if err := os.Chmod(*dir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "protect key directory:", err)
		os.Exit(1)
	}
	privatePath := filepath.Join(*dir, *base+".key")
	publicPath := filepath.Join(*dir, *base+".pub")
	privateText := base64.StdEncoding.EncodeToString(seed) + "\n"
	publicText := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) + "\n"
	if err := writeNewKeyFile(privatePath, []byte(privateText), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "write private key:", err)
		os.Exit(1)
	}
	if err := os.Chmod(privatePath, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "protect private key:", err)
		os.Exit(1)
	}
	if err := writeNewKeyFile(publicPath, []byte(publicText), 0o644); err != nil {
		_ = os.Remove(privatePath)
		fmt.Fprintln(os.Stderr, "write public key:", err)
		os.Exit(1)
	}
	if err := os.Chmod(publicPath, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write public key permissions:", err)
		os.Exit(1)
	}
	fmt.Printf("private key: %s\npublic key: %s\npublic key: %s", privatePath, publicPath, publicText)
}

func writeNewKeyFile(path string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		_ = os.Remove(path)
		return writeErr
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return closeErr
	}
	return nil
}
