package fakes

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

// SSH records dial requests and delegates to optional callbacks.
type SSH struct {
	mu             sync.Mutex
	DialCalls      []application.SSHRequest
	ClientCalls    []application.SSHRequest
	DialFunc       func(context.Context, application.SSHRequest) (application.SSHConn, error)
	DialClientFunc func(context.Context, application.SSHRequest) (application.SSHClient, error)
}

func (s *SSH) Dial(ctx context.Context, req application.SSHRequest) (application.SSHConn, error) {
	s.mu.Lock()
	s.DialCalls = append(s.DialCalls, req)
	fn := s.DialFunc
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return nil, errors.New("fake SSH dial is not configured")
}

func (s *SSH) DialClient(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
	s.mu.Lock()
	s.ClientCalls = append(s.ClientCalls, req)
	fn := s.DialClientFunc
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return nil, errors.New("fake SSH client dial is not configured")
}

// Transport is a no-op SSHTransport.
type Transport struct {
	mu     sync.Mutex
	Closed bool
}

func (t *Transport) Close() error {
	t.mu.Lock()
	t.Closed = true
	t.mu.Unlock()
	return nil
}

// SSHConn is an in-memory shell connection.
type SSHConn struct {
	TransportRef *Transport
	Input        []byte
	Output       []byte
	mu           sync.Mutex
	closed       bool
}

func (c *SSHConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.Output) == 0 {
		if c.closed {
			return 0, io.EOF
		}
		return 0, io.EOF
	}
	n := copy(p, c.Output)
	c.Output = c.Output[n:]
	return n, nil
}

func (c *SSHConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, io.ErrClosedPipe
	}
	c.Input = append(c.Input, p...)
	return len(p), nil
}

func (c *SSHConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return nil
}

func (c *SSHConn) Transport() application.SSHTransport {
	if c.TransportRef == nil {
		c.TransportRef = &Transport{}
	}
	return c.TransportRef
}

// KeyFiles implements application.KeyFilePort using the real filesystem.
type KeyFiles struct{}

func NewKeyFiles() *KeyFiles { return &KeyFiles{} }

func (KeyFiles) ExpandPath(path string) (string, error) {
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

func (k KeyFiles) CheckKey(path string) (model.KeyFileInfo, error) {
	expanded, err := k.ExpandPath(path)
	if err != nil {
		return model.KeyFileInfo{}, err
	}
	info, err := os.Lstat(expanded)
	if err != nil {
		return model.KeyFileInfo{}, err
	}
	out := model.KeyFileInfo{Exists: true, OpenPerm: info.Mode().Perm()&0o077 != 0}
	b, err := os.ReadFile(expanded)
	if err != nil {
		return out, err
	}
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			out.Encrypted = true
			return out, nil
		}
		return out, err
	}
	out.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	return out, nil
}

func (k KeyFiles) ScanDir(dir string) ([]model.LocalKeyInfo, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []model.LocalKeyInfo
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".pub") ||
			name == "authorized_keys" || name == "config" || strings.HasPrefix(name, "known_hosts") {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := k.CheckKey(path)
		if err != nil || !info.Exists || (!info.Encrypted && info.PublicKey == "") {
			continue
		}
		out = append(out, model.LocalKeyInfo{Name: name, Path: path, PublicKey: info.PublicKey, Encrypted: info.Encrypted, OpenPerm: info.OpenPerm})
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (k KeyFiles) GenerateEd25519(dir, name, comment string) (string, string, string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", "", err
	}
	privatePath := filepath.Join(dir, name)
	publicPath := privatePath + ".pub"
	if _, err := os.Lstat(privatePath); err == nil {
		return "", "", "", errors.New("私钥文件已存在")
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", "", err
	}
	if err := os.WriteFile(privatePath, pem.EncodeToMemory(block), 0o600); err != nil {
		return "", "", "", err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		_ = os.Remove(privatePath)
		return "", "", "", err
	}
	publicKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if err := os.WriteFile(publicPath, []byte(publicKey+"\n"), 0o644); err != nil {
		_ = os.Remove(privatePath)
		return "", "", "", err
	}
	return privatePath, publicPath, publicKey, nil
}

func (KeyFiles) ReadFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	return string(b), err
}

// Keyring is an in-memory Keyring.
type Keyring struct {
	mu            sync.Mutex
	AvailableFlag bool
	Values        map[string]string
	SetErr        error
	GetErr        error
	DeleteErr     error
}

func NewKeyring() *Keyring { return &Keyring{AvailableFlag: true, Values: map[string]string{}} }

func (k *Keyring) Available() bool { return k != nil && k.AvailableFlag }

func (k *Keyring) Get(service, account string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.GetErr != nil {
		return "", k.GetErr
	}
	return k.Values[service+"/"+account], nil
}

func (k *Keyring) Set(service, account, secret string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.SetErr != nil {
		return k.SetErr
	}
	k.Values[service+"/"+account] = secret
	return nil
}

func (k *Keyring) Delete(service, account string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.DeleteErr != nil {
		return k.DeleteErr
	}
	delete(k.Values, service+"/"+account)
	return nil
}

// HostKeyStore is an in-memory known_hosts adapter.
type HostKeyStore struct {
	mu         sync.Mutex
	Entries    []model.TrustedHostEntry
	Status     model.HostKeyStatus
	VerifyFunc func(hostname string, key model.HostKeyMaterial) (model.HostKeyStatus, error)
	Err        error
}

func (s *HostKeyStore) List() ([]model.TrustedHostEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.TrustedHostEntry(nil), s.Entries...), s.Err
}

func (s *HostKeyStore) RemoveHost(host string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.Entries[:0]
	removed := 0
	for _, entry := range s.Entries {
		if entry.Host == host {
			removed++
			continue
		}
		kept = append(kept, entry)
	}
	s.Entries = kept
	return removed, s.Err
}

func (s *HostKeyStore) Verify(hostname string, key model.HostKeyMaterial) (model.HostKeyStatus, error) {
	s.mu.Lock()
	fn := s.VerifyFunc
	status := s.Status
	err := s.Err
	s.mu.Unlock()
	if fn != nil {
		return fn(hostname, key)
	}
	if err != nil {
		return "", err
	}
	if status == "" {
		return model.HostKeyMatch, nil
	}
	return status, nil
}

func (s *HostKeyStore) Add(hostname string, key model.HostKeyMaterial) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Entries = append(s.Entries, model.TrustedHostEntry{Host: hostname, Type: key.Type, Fingerprint: key.Fingerprint})
	return nil
}

// HostKeyConfirmerFunc adapts a function to HostKeyConfirmer.
type HostKeyConfirmerFunc func(context.Context, application.HostKeyPrompt) (bool, error)

func (f HostKeyConfirmerFunc) ConfirmHostKey(ctx context.Context, prompt application.HostKeyPrompt) (bool, error) {
	return f(ctx, prompt)
}

// SecretPrompterFunc adapts a function to SecretPrompter.
type SecretPrompterFunc func(context.Context, string, string, string) (string, error)

func (f SecretPrompterFunc) PromptSecret(ctx context.Context, sessionKey, kind, message string) (string, error) {
	return f(ctx, sessionKey, kind, message)
}

// Shell implements ShellPort.
type Shell struct {
	Path       string
	Candidates []application.LocalShellCandidate
}

func (s Shell) DefaultShell() string {
	if s.Path != "" {
		return s.Path
	}
	return "/bin/sh"
}

func (s Shell) DetectShells() []application.LocalShellCandidate {
	return append([]application.LocalShellCandidate(nil), s.Candidates...)
}

// Terminal is a deterministic application.Terminal fake.
type Terminal struct {
	mu             sync.Mutex
	done           chan struct{}
	closed         bool
	exitCode       int
	Input          []byte
	Focused        bool
	Cleared        bool
	SnapshotValue  []byte
	Fed            []byte
	FeedCalls      int
	Copied         bool
	Selection      string
	SelectionCalls int
	Pasted         string
	Searched       string
	DirValue       string
	CloseCount     int
}

func NewTerminal() *Terminal { return &Terminal{done: make(chan struct{})} }

func (t *Terminal) Close() error {
	t.mu.Lock()
	if !t.closed {
		t.closed = true
		close(t.done)
	}
	t.CloseCount++
	t.mu.Unlock()
	return nil
}

func (t *Terminal) Done() <-chan struct{} { return t.done }
func (t *Terminal) ExitCode() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exitCode
}
func (t *Terminal) SetExitCode(code int) {
	t.mu.Lock()
	t.exitCode = code
	t.mu.Unlock()
}
func (t *Terminal) Focus() {
	t.mu.Lock()
	t.Focused = true
	t.mu.Unlock()
}
func (t *Terminal) Send(data []byte) {
	t.mu.Lock()
	t.Input = append(t.Input, data...)
	t.mu.Unlock()
}
func (t *Terminal) Dir() string { return t.DirValue }
func (t *Terminal) ClearScreen() bool {
	t.mu.Lock()
	t.Cleared = true
	t.mu.Unlock()
	return true
}
func (t *Terminal) Snapshot() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte(nil), t.SnapshotValue...)
}
func (t *Terminal) Feed(data []byte) {
	t.mu.Lock()
	t.Fed = append(t.Fed, data...)
	t.FeedCalls++
	t.mu.Unlock()
}
func (t *Terminal) FeedResult() (int, []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.FeedCalls, append([]byte(nil), t.Fed...)
}
func (t *Terminal) CopySelection() bool {
	t.mu.Lock()
	t.Copied = true
	t.mu.Unlock()
	return true
}
func (t *Terminal) SelectionText() (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.SelectionCalls++
	text := t.Selection
	return text, text != ""
}
func (t *Terminal) Paste(text string) {
	t.mu.Lock()
	t.Pasted = text
	t.mu.Unlock()
}
func (t *Terminal) Search(text string) { t.Searched = text }
func (t *Terminal) SearchNext()        {}
func (t *Terminal) SearchPrevious()    {}
func (t *Terminal) EndSearch()         { t.Searched = "" }

// TerminalPort records terminal creation.
type TerminalPort struct {
	mu         sync.Mutex
	Created    []application.TerminalSpec
	Result     *Terminal
	Err        error
	CreateFunc func(application.TerminalSpec) (application.Terminal, error)
}

func (p *TerminalPort) Create(spec application.TerminalSpec) (application.Terminal, error) {
	p.mu.Lock()
	p.Created = append(p.Created, spec)
	fn := p.CreateFunc
	result := p.Result
	err := p.Err
	p.mu.Unlock()
	if fn != nil {
		return fn(spec)
	}
	if err != nil {
		return nil, err
	}
	if result == nil {
		result = NewTerminal()
	}
	return result, nil
}
