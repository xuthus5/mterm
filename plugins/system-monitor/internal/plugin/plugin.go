package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/system-monitor/internal/collector"
)

const (
	defaultIntervalSeconds = 1
	defaultProcessLimit    = 100
	defaultSort            = "cpu"
)

type Config struct {
	IntervalSeconds int  `json:"intervalSeconds"`
	ProcessLimit    int  `json:"processLimit"`
	HideHostname    bool `json:"hideHostname"`
}

func DefaultConfig() Config {
	return Config{IntervalSeconds: defaultIntervalSeconds, ProcessLimit: defaultProcessLimit}
}

func (c Config) Normalize() Config {
	switch {
	case c.IntervalSeconds <= 1:
		c.IntervalSeconds = 1
	case c.IntervalSeconds <= 2:
		c.IntervalSeconds = 2
	case c.IntervalSeconds <= 5:
		c.IntervalSeconds = 5
	case c.IntervalSeconds <= 10:
		c.IntervalSeconds = 10
	default:
		c.IntervalSeconds = 10
	}
	if c.ProcessLimit < 10 {
		c.ProcessLimit = 10
	}
	if c.ProcessLimit > 100 {
		c.ProcessLimit = 100
	}
	return c
}

func ParseConfig(raw json.RawMessage) (Config, error) {
	cfg := DefaultConfig()
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" || strings.TrimSpace(string(raw)) == "{}" {
		return cfg, nil
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, fmt.Errorf("invalid system monitor config: %w", err)
	}
	return cfg.Normalize(), nil
}

type Service struct {
	mu sync.Mutex

	collector  collector.Collector
	cfg        Config
	snapshot   collector.Snapshot
	hasSample  bool
	paused     bool
	sampling   bool
	filter     string
	sortBy     string
	history    History
	revision   int64
	lastError  string
	lastSample time.Time
	now        func() time.Time
}

func NewService(c collector.Collector) *Service {
	return &Service{collector: c, cfg: DefaultConfig(), sortBy: defaultSort, now: time.Now}
}

func (s *Service) Configure(raw json.RawMessage) error {
	cfg, err := ParseConfig(raw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	return nil
}

func (s *Service) Close() error {
	if s == nil || s.collector == nil {
		return nil
	}
	s.mu.Lock()
	s.history.Reset()
	s.mu.Unlock()
	return s.collector.Close()
}

func (s *Service) sample(ctx context.Context) {
	if s == nil || s.collector == nil {
		return
	}
	s.mu.Lock()
	if s.sampling {
		s.mu.Unlock()
		return
	}
	s.sampling = true
	s.mu.Unlock()

	snap, err := s.collector.Snapshot(ctx)

	s.mu.Lock()
	s.sampling = false
	if err != nil {
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.lastError = "N/A"
		s.revision++
		s.mu.Unlock()
		return
	}
	if ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.snapshot = snap
	s.hasSample = true
	s.lastSample = s.now().UTC()
	s.lastError = ""
	if !snap.CPU.Collecting && snap.CPU.Unavailable == "" {
		s.history.CPU = appendBounded(s.history.CPU, clampPercent(snap.CPU.TotalPercent))
	}
	if snap.Memory.Unavailable == "" && snap.Memory.TotalBytes > 0 {
		pct := clampPercent(float64(snap.Memory.UsedBytes) / float64(snap.Memory.TotalBytes) * 100)
		s.history.Memory = appendBounded(s.history.Memory, pct)
	}
	var rxRate, txRate float64
	for _, item := range snap.Networks {
		if item.RatesAvailable {
			rxRate += item.RecvRate
			txRate += item.SendRate
		}
	}
	if len(snap.Networks) > 0 && snap.NetworkUnavailable == "" {
		s.history.NetRX = appendBounded(s.history.NetRX, rxRate)
		s.history.NetTX = appendBounded(s.history.NetTX, txRate)
	}
	s.mu.Unlock()
}

// HandleUI is the complete declarative UI handler. It never starts timers or
// background goroutines: sampling happens only for explicit open, refresh,
// resume and settings-action RPCs, so a hidden panel performs no collection.
func (s *Service) HandleUI(ctx context.Context, req pluginapi.UIRequest) (pluginapi.UIResponse, error) {
	if s == nil {
		return pluginapi.UIResponse{}, fmt.Errorf("system monitor service unavailable")
	}
	switch req.Action {
	case "config":
		if err := s.Configure(req.Value); err != nil {
			return pluginapi.UIResponse{}, err
		}
		s.mu.Lock()
		paused := s.paused
		s.mu.Unlock()
		if !paused {
			s.sample(ctx)
		}
	case "open":
		s.mu.Lock()
		paused := s.paused
		s.mu.Unlock()
		if !paused {
			s.sample(ctx)
		}
	case "event":
		var event pluginapi.UIEvent
		if len(req.Value) > 0 {
			_ = json.Unmarshal(req.Value, &event)
		}
		switch event.Kind {
		case "refresh":
			s.mu.Lock()
			paused := s.paused
			s.mu.Unlock()
			if !paused {
				s.sample(ctx)
			}
		case "action":
			s.handleAction(ctx, event)
		}
	}
	return s.view(), nil
}

func (s *Service) handleAction(ctx context.Context, event pluginapi.UIEvent) {
	action := event.Action
	if action == "" {
		var payload struct {
			ActionID string `json:"actionId"`
		}
		_ = json.Unmarshal(event.Value, &payload)
		action = payload.ActionID
	}
	switch action {
	case "toggle-pause":
		s.mu.Lock()
		s.paused = !s.paused
		paused := s.paused
		s.mu.Unlock()
		if !paused {
			s.sample(ctx)
		}
	case "refresh":
		s.mu.Lock()
		paused := s.paused
		s.mu.Unlock()
		if !paused {
			s.sample(ctx)
		}
	case "apply-settings", "apply-filter", "sort-cpu", "sort-memory", "interval-1", "interval-2", "interval-5", "interval-10":
		s.applySettingsEvent(action, event.Value)
		s.mu.Lock()
		hasSample := s.hasSample
		paused := s.paused
		s.mu.Unlock()
		if !hasSample && !paused {
			s.sample(ctx)
		}
	}
}

func (s *Service) applySettingsEvent(action string, value json.RawMessage) {
	switch action {
	case "sort-cpu":
		s.mu.Lock()
		s.sortBy = "cpu"
		s.mu.Unlock()
		return
	case "sort-memory":
		s.mu.Lock()
		s.sortBy = "memory"
		s.mu.Unlock()
		return
	case "interval-1", "interval-2", "interval-5", "interval-10":
		seconds, _ := strconv.Atoi(strings.TrimPrefix(action, "interval-"))
		s.mu.Lock()
		s.cfg.IntervalSeconds = seconds
		s.cfg = s.cfg.Normalize()
		s.mu.Unlock()
		return
	}
	var payload struct {
		Values map[string]any `json:"values"`
	}
	_ = json.Unmarshal(value, &payload)
	if payload.Values == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if raw, ok := payload.Values["filter"]; ok {
		s.filter = cleanText(fmt.Sprint(raw), 80)
	}
	if raw, ok := payload.Values["sort"]; ok {
		value := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
		if value == "memory" {
			s.sortBy = "memory"
		} else {
			s.sortBy = "cpu"
		}
	}
	if raw, ok := payload.Values["interval"]; ok {
		if seconds, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(raw))); err == nil {
			s.cfg.IntervalSeconds = seconds
			s.cfg = s.cfg.Normalize()
		}
	}
}

func (s *Service) view() pluginapi.UIResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	typ := viewTypography{}
	view := s.buildViewLocked(typ)
	refreshMs := 0
	if !s.paused {
		refreshMs = s.cfg.IntervalSeconds * 1000
	}
	view.RefreshMs = refreshMs
	return pluginapi.UIResponse{Revision: s.revision, Title: "System Monitor", View: view}
}

func (s *Service) buildViewLocked(typ viewTypography) pluginapi.View {
	page := pluginapi.View{Type: "page", ID: "system-monitor"}
	statusTone, statusText := "success", "Live"
	if s.paused {
		statusTone, statusText = "warning", "Paused"
	} else if s.lastError != "" {
		statusTone, statusText = "danger", "Unavailable"
	}
	toggleLabel := "Pause"
	if s.paused {
		toggleLabel = "Resume"
	}
	page.Children = append(page.Children, pluginapi.View{Type: "toolbar", Children: []pluginapi.View{
		{Type: "badge", Text: statusText, Tone: statusTone},
		{Type: "button", ID: "toggle-pause", Label: toggleLabel, ActionID: "toggle-pause", Tone: "secondary"},
		{Type: "button", ID: "refresh", Label: "Refresh", ActionID: "refresh", Tone: "primary", Disabled: s.paused},
	}})
	if s.lastError != "" {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "danger", Text: "Metrics temporarily unavailable; last snapshot retained."})
	}

	hostname := "N/A"
	if s.cfg.HideHostname {
		hostname = "hidden"
	} else if s.snapshot.Hostname != "" {
		hostname = s.snapshot.Hostname
	}
	uptime := "N/A"
	if s.hasSample {
		uptime = formatDuration(s.snapshot.UptimeSeconds)
	}
	platform := "N/A"
	if s.hasSample {
		platform = strings.TrimSpace(s.snapshot.OS + " · " + s.snapshot.Platform)
		if platform == "·" {
			platform = "N/A"
		}
	}
	page.Children = append(page.Children, pluginapi.View{Type: "card", Children: []pluginapi.View{
		{Type: "text", Label: "Host", Text: hostname},
		{Type: "text", Label: "Platform", Text: platform},
		{Type: "text", Label: "Uptime", Text: uptime},
		{Type: "text", Label: "Last sample", Text: lastSampleText(s.lastSample, s.hasSample)},
	}})

	page.Children = append(page.Children, pluginapi.View{Type: "row", Children: []pluginapi.View{
		s.cpuCardLocked(), s.memoryCardLocked(),
	}})
	page.Children = append(page.Children, s.diskCardLocked(), s.networkCardLocked(), s.processCardLocked())
	return page
}

func (s *Service) cpuCardLocked() pluginapi.View {
	card := pluginapi.View{Type: "card", ID: "cpu", Children: []pluginapi.View{{Type: "text", Label: "CPU"}}}
	if !s.hasSample {
		if s.lastError != "" {
			card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "Total: N/A"})
			return card
		}
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "Collecting…"})
		return card
	}
	cpu := s.snapshot.CPU
	if cpu.Unavailable != "" {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "Total: N/A"})
		return card
	}
	if cpu.Collecting {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "Collecting…"})
	} else {
		card.Children = append(card.Children, pluginapi.View{Type: "text",
			Text: fmt.Sprintf("Total: %s · %d logical cores", formatPercent(cpu.TotalPercent), cpu.LogicalCores)})
		card.Children = append(card.Children, pluginapi.View{Type: "progress", Label: "CPU utilization",
			Progress: clampPercent(cpu.TotalPercent), Total: 100, Values: append([]float64(nil), s.history.CPU...)})
	}
	load := "Load: N/A"
	if len(s.snapshot.LoadAvg) == 3 {
		load = fmt.Sprintf("Load: %.2f / %.2f / %.2f", s.snapshot.LoadAvg[0], s.snapshot.LoadAvg[1], s.snapshot.LoadAvg[2])
	}
	card.Children = append(card.Children, pluginapi.View{Type: "text", Text: load, Hint: formatPerCore(cpu.PerCore)})
	return card
}

func (s *Service) memoryCardLocked() pluginapi.View {
	card := pluginapi.View{Type: "card", ID: "memory", Children: []pluginapi.View{{Type: "text", Label: "Memory"}}}
	if !s.hasSample || s.snapshot.Memory.Unavailable != "" || s.snapshot.Memory.TotalBytes == 0 {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "Used: N/A"})
	} else {
		mem := s.snapshot.Memory
		pct := clampPercent(float64(mem.UsedBytes) / float64(mem.TotalBytes) * 100)
		card.Children = append(card.Children, pluginapi.View{Type: "text",
			Text: fmt.Sprintf("Used %s / %s (%s) · Available %s", formatBytes(mem.UsedBytes), formatBytes(mem.TotalBytes), formatPercent(pct), formatBytes(mem.AvailableBytes))})
		card.Children = append(card.Children, pluginapi.View{Type: "progress", Label: "Memory usage", Progress: pct, Total: 100, Values: append([]float64(nil), s.history.Memory...)})
	}
	swap := "Swap: N/A"
	if s.hasSample && s.snapshot.Memory.SwapUnavailable == "" && s.snapshot.Memory.SwapTotalBytes > 0 {
		swapPct := clampPercent(float64(s.snapshot.Memory.SwapUsedBytes) / float64(s.snapshot.Memory.SwapTotalBytes) * 100)
		swap = fmt.Sprintf("Swap %s / %s (%s)", formatBytes(s.snapshot.Memory.SwapUsedBytes), formatBytes(s.snapshot.Memory.SwapTotalBytes), formatPercent(swapPct))
	}
	card.Children = append(card.Children, pluginapi.View{Type: "text", Text: swap})
	return card
}

func (s *Service) diskCardLocked() pluginapi.View {
	card := pluginapi.View{Type: "card", ID: "disks", Children: []pluginapi.View{{Type: "text", Label: "Disks"}}}
	if !s.hasSample || s.snapshot.DisksUnavailable != "" || len(s.snapshot.Disks) == 0 {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "N/A"})
		return card
	}
	limit := min(len(s.snapshot.Disks), 8)
	for _, disk := range s.snapshot.Disks[:limit] {
		if disk.Unavailable != "" {
			card.Children = append(card.Children, pluginapi.View{Type: "text", Text: disk.Mountpoint + " · N/A"})
			continue
		}
		card.Children = append(card.Children, pluginapi.View{Type: "text",
			Text: fmt.Sprintf("%s (%s) · %s / %s (%s)", disk.Mountpoint, disk.FSType, formatBytes(disk.UsedBytes), formatBytes(disk.TotalBytes), formatPercent(disk.UsedPercent))})
		card.Children = append(card.Children, pluginapi.View{Type: "progress", Label: disk.Mountpoint, Progress: clampPercent(disk.UsedPercent), Total: 100})
	}
	if len(s.snapshot.Disks) > limit {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: fmt.Sprintf("+%d more mounts", len(s.snapshot.Disks)-limit)})
	}
	return card
}

func (s *Service) networkCardLocked() pluginapi.View {
	card := pluginapi.View{Type: "card", ID: "network", Children: []pluginapi.View{{Type: "text", Label: "Network"}}}
	if !s.hasSample || s.snapshot.NetworkUnavailable != "" || len(s.snapshot.Networks) == 0 {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "N/A"})
		return card
	}
	limit := min(len(s.snapshot.Networks), 8)
	for _, iface := range s.snapshot.Networks[:limit] {
		rate := "RX/TX Collecting…"
		if iface.RatesAvailable {
			rate = fmt.Sprintf("RX %s · TX %s", formatRate(iface.RecvRate), formatRate(iface.SendRate))
		}
		text := fmt.Sprintf("%s · %s · total RX %s / TX %s", iface.Name, rate, formatBytes(iface.BytesRecv), formatBytes(iface.BytesSent))
		hint := ""
		if iface.ErrorsIn+iface.ErrorsOut+iface.DropIn+iface.DropOut > 0 {
			hint = fmt.Sprintf("errors in/out %d/%d · drops in/out %d/%d", iface.ErrorsIn, iface.ErrorsOut, iface.DropIn, iface.DropOut)
		}
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: text, Hint: hint})
	}
	if len(s.snapshot.Networks) > limit {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: fmt.Sprintf("+%d more interfaces", len(s.snapshot.Networks)-limit)})
	}
	return card
}

func (s *Service) processCardLocked() pluginapi.View {
	card := pluginapi.View{Type: "card", ID: "processes", Children: []pluginapi.View{{Type: "text", Label: "Processes"}}}
	if !s.hasSample || s.snapshot.ProcessesUnavailable != "" {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "N/A"})
		return card
	}
	intervalOptions := []pluginapi.Option{{Value: "1", Label: "1 s"}, {Value: "2", Label: "2 s"}, {Value: "5", Label: "5 s"}, {Value: "10", Label: "10 s"}}
	card.Children = append(card.Children, pluginapi.View{Type: "form", ID: "process-controls", Children: []pluginapi.View{
		{Type: "text_input", ID: "filter", Label: "Process filter", Value: s.filter, Placeholder: "name filter"},
		{Type: "select", ID: "sort", Label: "Sort", Value: s.sortBy, Options: []pluginapi.Option{{Value: "cpu", Label: "CPU"}, {Value: "memory", Label: "Memory"}}},
		{Type: "select", ID: "interval", Label: "Interval", Value: strconv.Itoa(s.cfg.IntervalSeconds), Options: intervalOptions},
		{Type: "button", ID: "apply", Label: "Apply", ActionID: "apply-settings", Tone: "primary"},
	}})
	processes := collector.SortAndFilterProcesses(s.snapshot.Processes, s.filter, s.sortBy, s.cfg.ProcessLimit)
	if len(processes) == 0 {
		card.Children = append(card.Children, pluginapi.View{Type: "empty", Text: "No matching processes"})
		return card
	}
	rows := make([][]string, 0, len(processes))
	for _, item := range processes {
		status := item.Status
		if status == "" {
			status = "N/A"
		}
		rows = append(rows, []string{
			strconv.Itoa(int(item.PID)), item.Name, status,
			formatPercent(item.CPUPercent), formatPercent(item.MemoryPercent), formatBytes(item.ResidentBytes),
		})
	}
	card.Children = append(card.Children, pluginapi.View{Type: "table", ID: "process-table", Columns: []pluginapi.Column{
		{Label: "PID", Width: 58}, {Label: "Name", Grow: 1}, {Label: "State", Width: 64},
		{Label: "CPU %", Width: 56, Align: "right"}, {Label: "Mem %", Width: 56, Align: "right"}, {Label: "RSS", Width: 76, Align: "right"},
	}, Rows: rows})
	return card
}

func formatBytes(value uint64) string {
	if value == 0 {
		return "0.0 KiB"
	}
	const kib = 1024
	const mib = 1024 * kib
	const gib = 1024 * mib
	switch {
	case value < mib:
		return fmt.Sprintf("%.1f KiB", float64(value)/kib)
	case value < gib:
		return fmt.Sprintf("%.1f MiB", float64(value)/mib)
	default:
		return fmt.Sprintf("%.1f GiB", float64(value)/gib)
	}
}

func formatRate(bytesPerSecond float64) string {
	if bytesPerSecond < 0 || math.IsNaN(bytesPerSecond) || math.IsInf(bytesPerSecond, 0) {
		return "N/A"
	}
	return formatBytes(uint64(bytesPerSecond)) + "/s"
}

func formatPercent(value float64) string {
	return fmt.Sprintf("%.1f%%", clampPercent(value))
}

func clampPercent(value float64) float64 {
	if math.IsNaN(value) || value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func formatDuration(seconds uint64) string {
	days := seconds / 86400
	seconds %= 86400
	hours := seconds / 3600
	seconds %= 3600
	minutes := seconds / 60
	seconds %= 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh %dm", days, hours, minutes)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	}
	return fmt.Sprintf("%ds", seconds)
}

func formatPerCore(values []float64) string {
	if len(values) == 0 {
		return ""
	}
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, formatPercent(value))
	}
	return "Per core: " + strings.Join(parts, " · ")
}

func lastSampleText(at time.Time, has bool) string {
	if !has || at.IsZero() {
		return "N/A"
	}
	return at.Local().Format("15:04:05")
}

func cleanText(value string, maxBytes int) string {
	value = strings.TrimSpace(value)
	value = strings.ToValidUTF8(value, "?")
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, value)
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

type viewTypography struct{}

// AllActionIDs returns every action ID reachable from a view (used by tests
// and the P0 read-only guard).
func AllActionIDs(view pluginapi.View) []string {
	set := map[string]bool{}
	var walk func(pluginapi.View)
	walk = func(v pluginapi.View) {
		if v.ActionID != "" {
			set[v.ActionID] = true
		}
		for _, item := range v.Items {
			if item.ActionID != "" {
				set[item.ActionID] = true
			}
		}
		for _, child := range v.Children {
			walk(child)
		}
	}
	walk(view)
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
