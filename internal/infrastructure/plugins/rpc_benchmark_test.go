package plugins

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"
)

func BenchmarkPluginRPCHealth(b *testing.B) {
	if fakePluginExecutable == "" {
		b.Fatal("fake plugin executable unavailable")
	}
	dataDir := b.TempDir()
	raw, _ := json.Marshal(fakeBehavior{})
	if err := os.WriteFile(filepath.Join(dataDir, "behavior.json"), raw, 0o600); err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p, err := StartProcess(ctx, ProcessConfig{
		ID: "com.example.bench", Version: "1.0.0", Target: testTarget(), HostVersion: "0.0.1",
		Executable: fakePluginExecutable, DataDir: dataDir,
		Entries:       []pluginapi.Entry{{ID: "main", Location: "session.toolbar", Label: "Bench", Surface: "session.dock", Scope: "application"}},
		HealthTimeout: 2 * time.Second, RequestTimeout: 2 * time.Second,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer p.Stop(context.Background())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		healthy, _, callErr := p.Health(context.Background())
		if callErr != nil || !healthy {
			b.Fatalf("health round trip = %t, %v", healthy, callErr)
		}
	}
}
