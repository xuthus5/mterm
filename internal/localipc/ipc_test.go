package localipc_test

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"mterm/internal/localipc"
)

func TestIPCConfigWriteReadAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")
	path := filepath.Join(dir, localipc.DefaultFileName)
	token, err := localipc.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < 32 {
		t.Fatalf("IPC token entropy = %d bytes, %v", len(raw), err)
	}
	cfg := localipc.Config{
		Version: localipc.Version, Endpoint: "http://127.0.0.1:8765/ipc", Token: token,
		PID: os.Getpid(), UpdatedAt: time.Now().UTC(),
	}
	if err := localipc.WriteFile(path, cfg); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("IPC descriptor mode = %o, want 600", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("IPC directory mode = %o, want 700", dirInfo.Mode().Perm())
		}
	}
	got, err := localipc.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != cfg.Version || got.Endpoint != cfg.Endpoint || got.Token != token || got.PID != cfg.PID {
		t.Fatalf("IPC roundtrip = %+v, want %+v", got, cfg)
	}

	// Replacing an existing descriptor must leave a valid, private file.
	cfg.Endpoint = "http://[::1]:8766/ipc"
	if err := localipc.WriteFile(path, cfg); err != nil {
		t.Fatal(err)
	}
	if got, err = localipc.ReadFile(path); err != nil || got.Endpoint != cfg.Endpoint {
		t.Fatalf("replaced IPC descriptor = %+v, %v", got, err)
	}
}

func TestIPCRejectsUnsafeEndpointsAndFiles(t *testing.T) {
	token, err := localipc.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{
		"", "https://127.0.0.1:8765/ipc", "http://192.168.1.10:8765/ipc",
		"http://0.0.0.0:8765/ipc", "http://user:pass@127.0.0.1:8765/ipc",
		"http://127.0.0.1:8765/mcp", "http://127.0.0.1:8765/ipc?token=x",
		"http://127.0.0.1:8765/ipc#fragment", "http://127.0.0.1/ipc",
	} {
		cfg := localipc.Config{Version: localipc.Version, Endpoint: endpoint, Token: token}
		if err := localipc.Validate(cfg); err == nil {
			t.Fatalf("Validate accepted unsafe IPC endpoint %q", endpoint)
		}
	}

	path := filepath.Join(t.TempDir(), localipc.DefaultFileName)
	if _, err := localipc.ReadFile(path); !errors.Is(err, localipc.ErrStale) {
		t.Fatalf("missing descriptor error = %v, want ErrStale", err)
	}
	if err := localipc.WriteFile(path, localipc.Config{
		Version: localipc.Version, Endpoint: "http://127.0.0.1:8765/ipc", Token: token,
	}); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := localipc.ReadFile(path); !errors.Is(err, localipc.ErrInvalidConfig) {
			t.Fatalf("insecure descriptor error = %v, want ErrInvalidConfig", err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	link := filepath.Join(t.TempDir(), localipc.DefaultFileName)
	if err := os.Symlink(path, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if _, err := localipc.ReadFile(link); !errors.Is(err, localipc.ErrInvalidConfig) {
		t.Fatalf("symlink descriptor error = %v, want ErrInvalidConfig", err)
	}
}
