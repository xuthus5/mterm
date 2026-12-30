package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/system-monitor/internal/collector"
)

type fakeCollector struct {
	mu        sync.Mutex
	snapshots []collector.Snapshot
	err       error
	calls     atomic.Int64
	started   chan struct{}
	release   chan struct{}
	closed    bool
}

func (f *fakeCollector) Snapshot(ctx context.Context) (collector.Snapshot, error) {
	f.calls.Add(1)
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return collector.Snapshot{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return collector.Snapshot{}, f.err
	}
	if len(f.snapshots) == 0 {
		return collector.Snapshot{CollectedAt: time.Now()}, nil
	}
	if len(f.snapshots) == 1 {
		return f.snapshots[0], nil
	}
	snap := f.snapshots[0]
	f.snapshots = f.snapshots[1:]
	return snap, nil
}

func (f *fakeCollector) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func baseSnapshot() collector.Snapshot {
	return collector.Snapshot{
		CollectedAt: time.Now(), Hostname: "prod-host-1", OS: "linux", Platform: "test-platform 1.0",
		UptimeSeconds: 90061, LoadAvg: []float64{0.5, 0.25, 0.1},
		CPU: collector.CPUStats{TotalPercent: 25, PerCore: []float64{25, 25}, LogicalCores: 2},
		Memory: collector.MemoryStats{
			TotalBytes: 8 << 30, UsedBytes: 2 << 30, AvailableBytes: 6 << 30,
			SwapTotalBytes: 1 << 30, SwapUsedBytes: 512 << 20,
		},
		Disks:    []collector.DiskStats{{Mountpoint: "/", FSType: "ext4", TotalBytes: 100 << 30, UsedBytes: 50 << 30, UsedPercent: 50}},
		Networks: []collector.NetStats{{Name: "eth0", BytesRecv: 10 << 20, BytesSent: 5 << 20, RecvRate: 2048, SendRate: 1024, RatesAvailable: true}},
		Processes: []collector.ProcessStats{
			{PID: 1, Name: "init", User: "root", Status: "S", CPUPercent: 50, MemoryPercent: 10, ResidentBytes: 100 << 20},
			{PID: 2, Name: "worker", User: "app", Status: "R", CPUPercent: 25, MemoryPercent: 40, ResidentBytes: 400 << 20},
		},
	}
}

func viewTexts(view pluginapi.View) []string {
	out := []string{view.Text, view.Label, view.Description, view.Hint, view.Placeholder}
	for _, item := range view.Items {
		out = append(out, item.Title, item.Subtitle, item.Description, item.Badge)
		for _, field := range item.Fields {
			out = append(out, field.Label, field.Value)
		}
	}
	for _, row := range view.Rows {
		out = append(out, row...)
	}
	for _, child := range view.Children {
		out = append(out, viewTexts(child)...)
	}
	return out
}

func hasText(view pluginapi.View, needle string) bool {
	for _, text := range viewTexts(view) {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func countViewType(view pluginapi.View, typ string) int {
	count := 0
	if view.Type == typ {
		count++
	}
	for _, child := range view.Children {
		count += countViewType(child, typ)
	}
	return count
}

func findViewByID(view pluginapi.View, id string) pluginapi.View {
	if view.ID == id {
		return view
	}
	for _, child := range view.Children {
		if found := findViewByID(child, id); found.Type != "" {
			return found
		}
	}
	return pluginapi.View{}
}

func openView(t *testing.T, service *Service) pluginapi.UIResponse {
	t.Helper()
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open"})
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func sendAction(t *testing.T, service *Service, action string, value any) pluginapi.UIResponse {
	t.Helper()
	raw, _ := json.Marshal(value)
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: action, Value: raw})
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: eventRaw})
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func TestSystemMonitorMetricsAndUnits(t *testing.T) {
	fake := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}}
	service := NewService(fake)
	response := openView(t, service)
	if response.View.RefreshMs != 1000 || response.View.Type != "page" {
		t.Fatalf("refresh/view = %d %q", response.View.RefreshMs, response.View.Type)
	}
	for _, want := range []string{
		"prod-host-1", "linux · test-platform 1.0", "1d 1h 1m", "25.0%", "2 logical cores",
		"Used 2.0 GiB / 8.0 GiB", "Swap 512.0 MiB / 1.0 GiB", "/", "ext4", "2.0 KiB/s", "1.0 KiB/s", "eth0",
		"100.0 MiB", "400.0 MiB", "worker", "init",
	} {
		if !hasText(response.View, want) {
			t.Fatalf("system monitor view missing %q: %v", want, viewTexts(response.View))
		}
	}
	if got := countViewType(response.View, "stat"); got != 4 {
		t.Fatalf("golden signal stat tiles = %d, want 4", got)
	}
	if got := countViewType(response.View, "chart"); got < 3 {
		t.Fatalf("dashboard charts = %d, want at least 3", got)
	}
	if got := countViewType(response.View, "grid"); got < 2 {
		t.Fatalf("dashboard grids = %d, want at least 2", got)
	}
	networkChart := findViewByID(response.View, "network-chart")
	if len(networkChart.Series) != 2 || len(networkChart.Series[0].Values) != 1 || len(networkChart.Series[1].Values) != 1 {
		t.Fatalf("network chart series = %+v", networkChart.Series)
	}
	if got := formatBytes(1536); got != "1.5 KiB" {
		t.Fatalf("formatBytes(1536) = %q", got)
	}
	if got := formatBytes(3 << 30); got != "3.0 GiB" {
		t.Fatalf("formatBytes(3GiB) = %q", got)
	}
	if got := formatRate(2 << 20); got != "2.0 MiB/s" {
		t.Fatalf("formatRate = %q", got)
	}
	if got := formatDuration(90061); got != "1d 1h 1m" {
		t.Fatalf("formatDuration = %q", got)
	}
}

func TestSystemMonitorProcessPrivacyAndReadOnly(t *testing.T) {
	snapshot := baseSnapshot()
	snapshot.Processes = append(snapshot.Processes, collector.ProcessStats{PID: 3, Name: "worker-extra", Status: "S", CPUPercent: 5, MemoryPercent: 80, ResidentBytes: 600 << 20})
	service := NewService(&fakeCollector{snapshots: []collector.Snapshot{snapshot}})
	openView(t, service)
	response := sendAction(t, service, "apply-settings", map[string]any{
		"actionId": "apply-settings",
		"values":   map[string]any{"filter": "WORKER", "sort": "memory", "interval": "5"},
	})
	if response.View.RefreshMs != 5000 {
		t.Fatalf("interval change RefreshMs = %d", response.View.RefreshMs)
	}
	texts := strings.Join(viewTexts(response.View), "\n")
	if strings.Contains(texts, "init") || strings.Contains(texts, "worker-alpha") || !strings.Contains(texts, "worker-extra") || !strings.Contains(texts, "worker") {
		t.Fatalf("filter did not keep only matching worker rows: %s", texts)
	}
	// Memory sort puts worker-extra (80% / 600 MiB) before worker (40%).
	idxExtra := strings.Index(texts, "worker-extra")
	idxWorker := strings.Index(texts, "worker\n")
	if idxExtra < 0 || idxWorker < 0 || idxExtra > idxWorker {
		t.Fatalf("memory sort order wrong: extra=%d worker=%d", idxExtra, idxWorker)
	}
	// Only read-only controls exist; no process kill, priority or service actions.
	actions := strings.Join(AllActionIDs(response.View), ",")
	for _, forbidden := range []string{"kill", "terminate", "priority", "service", "restart", "stop"} {
		if strings.Contains(actions, forbidden) {
			t.Fatalf("read-only system monitor exposed %q control: %s", forbidden, actions)
		}
	}
	// Privacy: no command line, environment, cwd or open-files fields exist.
	jsonView, _ := json.Marshal(response.View)
	for _, forbidden := range []string{"commandline", "cmdline", "environment", "openFiles", "cwd", "/proc/"} {
		if strings.Contains(strings.ToLower(string(jsonView)), strings.ToLower(forbidden)) {
			t.Fatalf("system monitor exposed private process field %q", forbidden)
		}
	}
}

func TestSystemMonitorGoldenSignalsDashboard(t *testing.T) {
	snapshot := baseSnapshot()
	snapshot.CPU.TotalPercent = 92
	snapshot.CPU.PerCore = []float64{10, 95, 50, 80}
	snapshot.Memory.UsedBytes = 7 << 30
	snapshot.Disks = append(snapshot.Disks, collector.DiskStats{Mountpoint: "/data", FSType: "xfs", TotalBytes: 1 << 30, UsedBytes: 990 << 20, FreeBytes: 34 << 20, UsedPercent: 96.7})
	snapshot.Networks[0].ErrorsIn = 2
	snapshot.LoadAvg = []float64{3.5, 2, 1}
	service := NewService(&fakeCollector{snapshots: []collector.Snapshot{snapshot}})
	response := openView(t, service)

	banners := collectViewType(response.View, "banner")
	if len(banners) != 1 || banners[0].Tone != "danger" || !strings.Contains(banners[0].Text, "Resource pressure") ||
		!strings.Contains(banners[0].Text, "CPU 92.0%") || !strings.Contains(banners[0].Text, "/data 96.7%") {
		t.Fatalf("pressure banner = %+v", banners)
	}

	stats := collectViewType(response.View, "stat")
	tones := map[string]string{}
	for _, stat := range stats {
		tones[stat.Label] = stat.Tone
	}
	if tones["CPU"] != "danger" || tones["Memory"] != "warning" || tones["Disk"] != "danger" || tones["Network"] != "warning" {
		t.Fatalf("golden signal tones = %+v", tones)
	}
	for _, stat := range stats {
		if stat.Total > 0 && len(stat.Values) == 0 {
			t.Fatalf("stat %q has progress but no trend values", stat.Label)
		}
	}
	if charts := collectViewType(response.View, "chart"); len(charts) < 4 {
		t.Fatalf("dashboard charts = %d, want CPU, load, memory and network", len(charts))
	}
	if cores := collectViewType(response.View, "progress"); len(cores) < 6 {
		t.Fatalf("per-core + memory/swap progress bars = %d, want at least 6", len(cores))
	}
	diskList := findViewByID(response.View, "disk-list")
	if len(diskList.Items) != 2 || diskList.Items[1].Badge != "96.7%" || diskList.Items[1].Tone != "danger" {
		t.Fatalf("disk list = %+v", diskList.Items)
	}
	networkList := findViewByID(response.View, "network-list")
	if len(networkList.Items) != 1 || networkList.Items[0].Tone != "warning" || !strings.Contains(networkList.Items[0].Badge, "issues") {
		t.Fatalf("network list = %+v", networkList.Items)
	}
	if utilizationTone(69) != "success" || utilizationTone(70) != "warning" || utilizationTone(90) != "danger" {
		t.Fatal("CPU utilization thresholds are not stable")
	}
	if memoryTone(75) != "warning" || memoryTone(90) != "danger" || diskTone(80) != "warning" || swapTone(60) != "warning" {
		t.Fatal("memory/disk/swap thresholds are not stable")
	}
	if loadPressureTone(1.9, 2) != "success" || loadPressureTone(2.0, 2) != "warning" || loadPressureTone(3.0, 2) != "danger" {
		t.Fatal("load pressure thresholds are not stable")
	}
}

func collectViewType(view pluginapi.View, typ string) []pluginapi.View {
	var out []pluginapi.View
	if view.Type == typ {
		out = append(out, view)
	}
	for _, child := range view.Children {
		out = append(out, collectViewType(child, typ)...)
	}
	return out
}

func TestSystemMonitorSamplingPauseAndNoReentry(t *testing.T) {
	fake := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}}
	service := NewService(fake)
	first := openView(t, service)
	if first.View.RefreshMs != 1000 || fake.calls.Load() != 1 {
		t.Fatalf("open sampling calls=%d refresh=%d", fake.calls.Load(), first.View.RefreshMs)
	}
	refreshEvent, _ := json.Marshal(pluginapi.UIEvent{Kind: "refresh"})
	if _, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: refreshEvent}); err != nil {
		t.Fatal(err)
	}
	if fake.calls.Load() != 2 {
		t.Fatalf("refresh did not sample once: %d", fake.calls.Load())
	}
	paused := sendAction(t, service, "toggle-pause", nil)
	if paused.View.RefreshMs != 0 || !hasText(paused.View, "Paused") || fake.calls.Load() != 2 {
		t.Fatalf("pause = refresh %d calls %d texts %v", paused.View.RefreshMs, fake.calls.Load(), viewTexts(paused.View))
	}
	if _, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: refreshEvent}); err != nil {
		t.Fatal(err)
	}
	if fake.calls.Load() != 2 {
		t.Fatal("paused panel still sampled on refresh")
	}
	resumed := sendAction(t, service, "toggle-pause", nil)
	if resumed.View.RefreshMs != 1000 || fake.calls.Load() != 3 {
		t.Fatalf("resume calls=%d refresh=%d", fake.calls.Load(), resumed.View.RefreshMs)
	}

	// A slow sample cannot be entered twice.
	blocking := &fakeCollector{started: make(chan struct{}, 1), release: make(chan struct{})}
	guarded := NewService(blocking)
	guardedState := guarded.stateFor(nil)
	done := make(chan struct{})
	go func() {
		guarded.sample(context.Background(), guardedState)
		close(done)
	}()
	<-blocking.started
	guarded.sample(context.Background(), guardedState)
	if blocking.calls.Load() != 1 {
		t.Fatalf("reentrant sampling calls = %d", blocking.calls.Load())
	}
	close(blocking.release)
	<-done
}

func TestSystemMonitorUnavailableAndNoElevation(t *testing.T) {
	snapshot := collector.Snapshot{CPU: collector.CPUStats{Unavailable: "N/A"}, Memory: collector.MemoryStats{Unavailable: "N/A"}, DisksUnavailable: "N/A", NetworkUnavailable: "N/A", ProcessesUnavailable: "N/A"}
	service := NewService(&fakeCollector{snapshots: []collector.Snapshot{snapshot}})
	response := openView(t, service)
	texts := strings.Join(viewTexts(response.View), "\n")
	for _, section := range []string{"CPU", "Memory", "Disks", "Network", "Processes"} {
		if !strings.Contains(texts, section) {
			t.Fatalf("unavailable section %q disappeared", section)
		}
	}
	if strings.Count(texts, "N/A") < 5 {
		t.Fatalf("unavailable metrics not marked N/A: %s", texts)
	}
	// Collector failure retains a structured view and never panics.
	failing := NewService(&fakeCollector{err: errors.New("permission denied")})
	failed := openView(t, failing)
	if failed.View.Type != "page" || !hasText(failed.View, "N/A") || !hasText(failed.View, "Metrics temporarily unavailable") {
		t.Fatalf("failed collector view = %v", viewTexts(failed.View))
	}
}

func TestSystemMonitorBoundedHistoryNoTelemetry(t *testing.T) {
	var history History
	for i := 0; i < 120; i++ {
		history.Add(float64(i), float64(i+1), float64(i+2), float64(i+3))
	}
	if len(history.CPU) != MaxHistoryPoints || len(history.Memory) != MaxHistoryPoints || len(history.NetRX) != MaxHistoryPoints || len(history.NetTX) != MaxHistoryPoints || len(history.NetTotal) != MaxHistoryPoints {
		t.Fatalf("history lengths = %d %d %d %d %d", len(history.CPU), len(history.Memory), len(history.NetRX), len(history.NetTX), len(history.NetTotal))
	}
	if history.CPU[0] != 60 || history.CPU[59] != 119 {
		t.Fatalf("history window = %v ... %v", history.CPU[0], history.CPU[len(history.CPU)-1])
	}
	if history.NetTotal[0] != 125 || history.NetTotal[59] != 243 {
		t.Fatalf("network total history = %v ... %v", history.NetTotal[0], history.NetTotal[len(history.NetTotal)-1])
	}
	fake := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}}
	service := NewService(fake)
	for i := 0; i < 70; i++ {
		openView(t, service)
	}
	service.mu.Lock()
	state := service.states["local"]
	historyLengths := []int{len(state.history.CPU), len(state.history.Memory), len(state.history.NetRX), len(state.history.NetTX)}
	service.mu.Unlock()
	for _, length := range historyLengths {
		if length > MaxHistoryPoints {
			t.Fatalf("live history exceeded bound: %v", historyLengths)
		}
	}
	service.mu.Lock()
	state = service.states["local"]
	extended := []int{len(state.history.Load), len(state.history.Swap), len(state.history.Disk), len(state.history.NetTotal)}
	service.mu.Unlock()
	for _, length := range extended {
		if length > MaxHistoryPoints {
			t.Fatalf("extended live history exceeded bound: %v", extended)
		}
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if !fake.closed {
		t.Fatal("Service.Close did not close collector")
	}
}

func TestSystemMonitorConfigHostnameAndViewLimits(t *testing.T) {
	service := NewService(&fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}})
	if err := service.Configure(json.RawMessage(`{"intervalSeconds":5,"processLimit":25,"hideHostname":true}`)); err != nil {
		t.Fatal(err)
	}
	response := openView(t, service)
	if response.View.RefreshMs != 5000 || hasText(response.View, "prod-host-1") || !hasText(response.View, "hidden") {
		t.Fatalf("hidden hostname/interval view = %v", viewTexts(response.View))
	}
	nodes, depth, textBytes := 0, 0, 0
	var walk func(pluginapi.View, int)
	walk = func(v pluginapi.View, d int) {
		nodes++
		if d > depth {
			depth = d
		}
		textBytes += len(v.Text) + len(v.Label) + len(v.Description) + len(v.Hint) + len(v.Placeholder)
		for _, row := range v.Rows {
			for _, cell := range row {
				textBytes += len(cell)
			}
		}
		for _, child := range v.Children {
			walk(child, d+1)
		}
	}
	walk(response.View, 0)
	if nodes > pluginapi.MaxUIViewNodes || depth > pluginapi.MaxUIViewDepth || textBytes > pluginapi.MaxUITextBytes {
		t.Fatalf("system monitor view exceeds protocol limits: nodes=%d depth=%d text=%d", nodes, depth, textBytes)
	}
}

func TestSystemMonitorMutationsRequireApproval(t *testing.T) {
	service := NewService(&fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}})
	response := openView(t, service)
	allowed := map[string]bool{"toggle-pause": true, "refresh": true, "apply-settings": true}
	for _, action := range AllActionIDs(response.View) {
		if !allowed[action] {
			t.Fatalf("unexpected mutation or action in read-only P0 view: %q", action)
		}
	}
	// Any future mutation surface must submit an approval request and must not
	// retry after failure; P0 intentionally exposes no such entry.
}

func TestSystemMonitorFakeCollectorSuite(t *testing.T) {
	t.Run("metrics-and-units", func(t *testing.T) {
		service := NewService(&fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}})
		response := openView(t, service)
		for _, want := range []string{"25.0%", "Used 2.0 GiB / 8.0 GiB", "ext4", "eth0", "2.0 KiB/s", "worker"} {
			if !hasText(response.View, want) {
				t.Fatalf("snapshot missing %q: %v", want, viewTexts(response.View))
			}
		}
	})
	t.Run("empty-data", func(t *testing.T) {
		service := NewService(&fakeCollector{snapshots: []collector.Snapshot{{}}})
		response := openView(t, service)
		if response.View.Type != "page" || !hasText(response.View, "N/A") && !hasText(response.View, "Collecting") {
			t.Fatalf("empty snapshot view = %v", viewTexts(response.View))
		}
	})
	t.Run("platform-error", func(t *testing.T) {
		service := NewService(&fakeCollector{err: errors.New("platform metric unavailable")})
		response := openView(t, service)
		if response.View.Type != "page" || !hasText(response.View, "Metrics temporarily unavailable") || !hasText(response.View, "N/A") {
			t.Fatalf("platform error view = %v", viewTexts(response.View))
		}
	})
	t.Run("limits-filter-sort", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.Processes = []collector.ProcessStats{
			{PID: 1, Name: "alpha", CPUPercent: 90, MemoryPercent: 5},
			{PID: 2, Name: "worker-low", CPUPercent: 10, MemoryPercent: 30},
			{PID: 3, Name: "worker-high", CPUPercent: 20, MemoryPercent: 80},
		}
		service := NewService(&fakeCollector{snapshots: []collector.Snapshot{snapshot}})
		if err := service.Configure(json.RawMessage(`{"processLimit":10,"intervalSeconds":2}`)); err != nil {
			t.Fatal(err)
		}
		openView(t, service)
		response := sendAction(t, service, "apply-settings", map[string]any{
			"actionId": "apply-settings", "values": map[string]any{"filter": "worker", "sort": "memory", "interval": "10"},
		})
		texts := strings.Join(viewTexts(response.View), "\n")
		if response.View.RefreshMs != 10000 || strings.Contains(texts, "alpha") || strings.Index(texts, "worker-high") > strings.Index(texts, "worker-low") {
			t.Fatalf("limit/filter/sort view = refresh %d %s", response.View.RefreshMs, texts)
		}
	})
	t.Run("pause-resume", func(t *testing.T) {
		fake := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot(), baseSnapshot()}}
		service := NewService(fake)
		openView(t, service)
		paused := sendAction(t, service, "toggle-pause", nil)
		if paused.View.RefreshMs != 0 || fake.calls.Load() != 1 {
			t.Fatalf("pause = refresh %d calls %d", paused.View.RefreshMs, fake.calls.Load())
		}
		resumed := sendAction(t, service, "toggle-pause", nil)
		if resumed.View.RefreshMs != 1000 || fake.calls.Load() != 2 {
			t.Fatalf("resume = refresh %d calls %d", resumed.View.RefreshMs, fake.calls.Load())
		}
	})
}

func TestSystemMonitorLifecycleAndRace(t *testing.T) {
	fake := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot(), baseSnapshot(), baseSnapshot()}}
	service := NewService(fake)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			raw, _ := json.Marshal(map[string]any{"actionId": "apply-settings", "values": map[string]any{"filter": "worker"}})
			eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: "apply-filter", Value: raw})
			_, _ = service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open"})
			_, _ = service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: eventRaw})
			_, _ = service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: []byte(`{"kind":"refresh"}`)})
		}(i)
	}
	wg.Wait()
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if !fake.closed {
		t.Fatal("Close did not release collector")
	}
	service.mu.Lock()
	history := service.states["local"].history.Clone()
	service.mu.Unlock()
	if len(history.CPU) != 0 || len(history.Memory) != 0 {
		t.Fatalf("Close retained history: %+v", history)
	}

	// Cancelling an in-flight sample releases its goroutine and never reports a
	// stale sample after the panel is hidden.
	blocking := &fakeCollector{started: make(chan struct{}, 1), release: make(chan struct{})}
	cancellable := NewService(blocking)
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		_, _ = cancellable.HandleUI(ctx, pluginapi.UIRequest{Action: "open"})
		close(finished)
	}()
	select {
	case <-blocking.started:
	case <-time.After(time.Second):
		t.Fatal("collector was not invoked")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("cancelled collection did not return")
	}
	cancellable.mu.Lock()
	hasSample := cancellable.states["local"].hasSample
	cancellable.mu.Unlock()
	if hasSample {
		t.Fatal("cancelled collection published a sample")
	}
	_ = cancellable.Close()
}

func TestSystemMonitorFilterKeepsUTF8(t *testing.T) {
	got := cleanText(strings.Repeat("界", 10), 8)
	if len(got) > 8 || !utf8.ValidString(got) || got != "界界" {
		t.Fatalf("cleanText = %q (len=%d, valid=%t)", got, len(got), utf8.ValidString(got))
	}
}
