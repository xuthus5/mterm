package plugins

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"
)

var fakePluginExecutable string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "mterm-fake-plugin-")
	if err == nil {
		name := "fake-plugin"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		target := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", target, "./testdata/fakeplugin")
		if output, buildErr := cmd.CombinedOutput(); buildErr == nil {
			fakePluginExecutable = target
		} else {
			_, _ = os.Stderr.Write(output)
		}
		code := m.Run()
		_ = os.RemoveAll(dir)
		os.Exit(code)
	}
	os.Exit(m.Run())
}

type fakeBehavior struct {
	CrashOnInit          bool            `json:"crashOnInit"`
	ExitAfterInitMs      int             `json:"exitAfterInitMs"`
	InitDelayMs          int             `json:"initDelayMs"`
	MalformedStdout      bool            `json:"malformedStdout"`
	InvalidAPI           bool            `json:"invalidApi"`
	Unhealthy            bool            `json:"unhealthy"`
	ExtraEntry           bool            `json:"extraEntry"`
	OpenText             string          `json:"openText"`
	OpenError            string          `json:"openError"`
	SlowOpenMs           int             `json:"slowOpenMs"`
	BadUI                bool            `json:"badUi"`
	HostCall             string          `json:"hostCall"`
	HostParams           json.RawMessage `json:"hostParams"`
	CrashAfterOpen       bool            `json:"crashAfterOpen"`
	ConfigReject         bool            `json:"configReject"`
	IgnoreShutdown       bool            `json:"ignoreShutdown"`
	UpdatePackageFile    string          `json:"updatePackageFile"`
	UpdateVersion        string          `json:"updateVersion"`
	UpdateChannel        string          `json:"updateChannel"`
	UpdateTarget         string          `json:"updateTarget"`
	UpdateSize           int64           `json:"updateSize"`
	UpdateSHA256         string          `json:"updateSha256"`
	UpdateBadSHA256      bool            `json:"updateBadSha256"`
	UpdateChunkSize      int             `json:"updateChunkSize"`
	UpdateDelayMs        int             `json:"updateDelayMs"`
	UpdateManifestDigest string          `json:"updateManifestDigest"`
	UpdateFetchRecord    string          `json:"updateFetchRecord"`
	UpdateCancelRecord   string          `json:"updateCancelRecord"`
	SpawnChild           bool            `json:"spawnChild"`
	StderrLines          []string        `json:"stderrLines"`
	CrashOnVersion       string          `json:"crashOnVersion"`
}

func fakePluginProcessConfig(t *testing.T, id, version string, behavior fakeBehavior) ProcessConfig {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping process test in short mode")
	}
	if fakePluginExecutable == "" {
		t.Fatal("fake plugin executable unavailable")
	}
	dataDir := t.TempDir()
	raw, err := json.Marshal(behavior)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "behavior.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	entries := []pluginapi.Entry{{ID: "main", Location: "session.toolbar", Label: "Fake", Surface: "session.dock", Scope: "application"}}
	return ProcessConfig{
		ID: id, Version: version, Target: testTarget(), HostVersion: "0.0.1", Locale: "zh-Hans",
		Executable: fakePluginExecutable, DataDir: dataDir, Entries: entries,
		HealthTimeout: 2 * time.Second, RequestTimeout: 2 * time.Second, MaxInflight: 2,
	}
}
