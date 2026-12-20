// Package credential checks and creates local SSH identities. It never
// logs key material.
package credential

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/security"
	"mterm/internal/infrastructure/fileperm"
)

// KeyInfo is what the host form needs to warn about a private key.
type KeyInfo struct {
	Exists    bool
	Encrypted bool
	OpenPerm  bool
	PublicKey string
}

// LocalKey is a private key file found in a local SSH directory.
type LocalKey struct {
	Name      string
	Path      string
	PublicKey string
	Encrypted bool
	OpenPerm  bool
}

// ScanDir lists the private key files directly inside dir, skipping the
// public files and configuration files OpenSSH keeps beside them. A
// private key that is encrypted is listed without reading its secret.
func ScanDir(dir string) ([]LocalKey, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	keys := make([]LocalKey, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".pub") ||
			name == "authorized_keys" || name == "config" || strings.HasPrefix(name, "known_hosts") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			continue
		}
		path := filepath.Join(dir, name)
		key, err := CheckKey(path)
		if err != nil || !key.Exists || (!key.Encrypted && key.PublicKey == "") {
			continue
		}
		keys = append(keys, LocalKey{
			Name: name, Path: path, PublicKey: key.PublicKey, Encrypted: key.Encrypted, OpenPerm: key.OpenPerm,
		})
	}
	sort.SliceStable(keys, func(i, j int) bool { return strings.ToLower(keys[i].Name) < strings.ToLower(keys[j].Name) })
	return keys, nil
}

// CheckKey reads path and reports whether it is a usable private key. A
// too-open mode is a warning, not a hard error, because saving a host must
// remain possible while still telling the user.
func CheckKey(path string) (KeyInfo, error) {
	info := KeyInfo{}
	if strings.TrimSpace(path) == "" {
		return info, errors.New("私钥路径为空")
	}
	expanded, err := ExpandPath(path)
	if err != nil {
		return info, err
	}
	stat, err := os.Lstat(expanded)
	if err != nil {
		return info, fmt.Errorf("读取私钥: %w", err)
	}
	info.Exists = true
	if stat.Mode()&os.ModeSymlink != 0 || !stat.Mode().IsRegular() {
		return info, fmt.Errorf("%w: 私钥不是普通文件", security.ErrUnsafePermission)
	}
	info.OpenPerm = stat.Mode().Perm()&0o077 != 0
	b, err := os.ReadFile(expanded)
	if err != nil {
		return info, err
	}
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			info.Encrypted = true
			return info, nil
		}
		return info, fmt.Errorf("私钥格式无效: %w", err)
	}
	info.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	return info, nil
}

// GenerateEd25519 writes a new private key and its public key without
// overwriting an existing file. The private key is 0600.
func GenerateEd25519(dir, name, comment string) (privatePath, publicPath, publicKey string, err error) {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", "", "", errors.New("密钥名无效")
	}
	if err := fileperm.PrivateDir(dir); err != nil {
		return "", "", "", err
	}
	privatePath = filepath.Join(dir, name)
	publicPath = privatePath + ".pub"
	if _, err := os.Lstat(privatePath); err == nil {
		return "", "", "", errors.New("私钥文件已存在")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", "", err
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", "", err
	}
	pemBytes := pem.EncodeToMemory(block)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return "", "", "", err
	}
	publicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if err := writeNew(privatePath, pemBytes, 0o600); err != nil {
		return "", "", "", err
	}
	if err := writeNew(publicPath, []byte(publicKey+"\n"), 0o644); err != nil {
		_ = os.Remove(privatePath)
		return "", "", "", err
	}
	return privatePath, publicPath, publicKey, nil
}

func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Chmod(mode)
}

// ExpandPath expands ~ for the current user.
func ExpandPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "~/") && path != "~" {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}
