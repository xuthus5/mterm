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

type RemoteSampler interface {
	Snapshot(ctx context.Context, sessionKey string) (pluginapi.SessionSystemSnapshot, error)
}

type serviceTarget struct {
	key               string
	remote            bool
	permissionMissing bool
	sessionKey        string
	hostName          string
	connected         bool
}

type sessionState struct {
	target           serviceTarget
	snapshot         collector.Snapshot
	hasSample        bool
	paused           bool
	sampling         bool
	filter           string
	sortBy           string
	history          History
	lastError        string
	lastSample       time.Time
	cpuDiff          *collector.Difference
	netDiff          *collector.Difference
	permissionDenied bool
}

type Service struct {
	mu sync.Mutex

	collector collector.Collector
	remote    RemoteSampler
	cfg       Config
	states    map[string]*sessionState
	revision  int64
	now       func() time.Time
	closed    bool
}

func NewService(c collector.Collector) *Service {
	return NewServiceWithRemote(c, nil)
}

func NewServiceWithRemote(c collector.Collector, remote RemoteSampler) *Service {
	return &Service{collector: c, remote: remote, cfg: DefaultConfig(), states: map[string]*sessionState{}, now: time.Now}
}

func targetForSession(session *pluginapi.SessionInfo) serviceTarget {
	if session == nil || strings.TrimSpace(session.Key) == "" {
		return serviceTarget{key: "local"}
	}
	key := strings.TrimSpace(session.Key)
	if session.Remote {
		hostID := strings.TrimSpace(session.HostID)
		if hostID == "" {
			return serviceTarget{
				key: "remote-permission:" + key, remote: true, permissionMissing: true, sessionKey: key,
			}
		}
		return serviceTarget{
			key: "remote:" + key + ":" + hostID, remote: true, sessionKey: key,
			hostName: cleanText(session.HostName, 128), connected: session.Connected,
		}
	}
	return serviceTarget{key: "local:" + key, connected: session.Connected}
}

func (s *Service) stateFor(session *pluginapi.SessionInfo) *sessionState {
	if s == nil {
		return nil
	}
	target := targetForSession(session)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.states == nil {
		s.states = map[string]*sessionState{}
	}
	state := s.states[target.key]
	if state == nil {
		state = &sessionState{target: target, sortBy: defaultSort, cpuDiff: &collector.Difference{}, netDiff: &collector.Difference{}}
		s.states[target.key] = state
	} else if state.target.remote == target.remote {
		state.target.hostName = target.hostName
		state.target.connected = target.connected
		state.target.sessionKey = target.sessionKey
		state.target.permissionMissing = target.permissionMissing
	}
	return state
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
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	for _, state := range s.states {
		state.history.Reset()
		if state.cpuDiff != nil {
			state.cpuDiff.Reset()
		}
		if state.netDiff != nil {
			state.netDiff.Reset()
		}
	}
	s.mu.Unlock()
	if s.collector == nil {
		return nil
	}
	return s.collector.Close()
}

func (s *Service) sample(ctx context.Context, state *sessionState) {
	if s == nil || state == nil {
		return
	}
	s.mu.Lock()
	if s.closed || state.sampling {
		s.mu.Unlock()
		return
	}
	state.sampling = true
	remote := s.remote
	localCollector := s.collector
	target := state.target
	s.mu.Unlock()

	var (
		snap collector.Snapshot
		err  error
	)
	switch {
	case target.remote && target.permissionMissing:
		err = fmt.Errorf("remote session access requires Session Context and Remote System Metrics permissions")
	case target.remote && !target.connected:
		err = fmt.Errorf("SSH session is disconnected")
	case target.remote && remote == nil:
		err = fmt.Errorf("remote session sampling is unavailable")
	case target.remote:
		var remoteSnap pluginapi.SessionSystemSnapshot
		remoteSnap, err = remote.Snapshot(ctx, target.sessionKey)
		if err == nil {
			s.mu.Lock()
			snap = snapshotFromRemote(remoteSnap, state, s.now().UTC())
			s.mu.Unlock()
		}
	case localCollector == nil:
		err = fmt.Errorf("local collector unavailable")
	default:
		snap, err = localCollector.Snapshot(ctx)
	}

	s.mu.Lock()
	state.sampling = false
	if err != nil {
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		state.permissionDenied = target.remote && isRemotePermissionDenied(err)
		state.lastError = cleanText(err.Error(), 240)
		if state.lastError == "" {
			state.lastError = "N/A"
		}
		s.revision++
		s.mu.Unlock()
		return
	}
	if ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	state.snapshot = snap
	state.hasSample = true
	state.lastSample = s.now().UTC()
	state.lastError = ""
	state.permissionDenied = false
	if !snap.CPU.Collecting && snap.CPU.Unavailable == "" {
		state.history.CPU = appendBounded(state.history.CPU, clampPercent(snap.CPU.TotalPercent))
	}
	if snap.Memory.Unavailable == "" && snap.Memory.TotalBytes > 0 {
		pct := clampPercent(float64(snap.Memory.UsedBytes) / float64(snap.Memory.TotalBytes) * 100)
		state.history.Memory = appendBounded(state.history.Memory, pct)
		if snap.Memory.SwapUnavailable == "" && snap.Memory.SwapTotalBytes > 0 {
			swapPct := clampPercent(float64(snap.Memory.SwapUsedBytes) / float64(snap.Memory.SwapTotalBytes) * 100)
			state.history.Swap = appendBounded(state.history.Swap, swapPct)
		}
	}
	if len(snap.LoadAvg) > 0 && snap.LoadAvg[0] >= 0 {
		state.history.Load = appendBounded(state.history.Load, snap.LoadAvg[0])
	}
	diskPeak := 0.0
	for _, item := range snap.Disks {
		if item.Unavailable == "" && item.UsedPercent > diskPeak {
			diskPeak = clampPercent(item.UsedPercent)
		}
	}
	if len(snap.Disks) > 0 && snap.DisksUnavailable == "" {
		state.history.Disk = appendBounded(state.history.Disk, diskPeak)
	}
	var rxRate, txRate float64
	for _, item := range snap.Networks {
		if item.RatesAvailable {
			rxRate += item.RecvRate
			txRate += item.SendRate
		}
	}
	if len(snap.Networks) > 0 && snap.NetworkUnavailable == "" {
		state.history.NetRX = appendBounded(state.history.NetRX, rxRate)
		state.history.NetTX = appendBounded(state.history.NetTX, txRate)
		state.history.NetTotal = appendBounded(state.history.NetTotal, rxRate+txRate)
	}
	s.mu.Unlock()
}

func snapshotFromRemote(remote pluginapi.SessionSystemSnapshot, state *sessionState, now time.Time) collector.Snapshot {
	snap := collector.Snapshot{
		CollectedAt: now, Hostname: cleanText(remote.Hostname, 80), OS: cleanText(remote.OS, 32),
		Platform: cleanText(remote.Platform, 120), UptimeSeconds: remote.UptimeSeconds,
		LoadAvg: append([]float64(nil), remote.LoadAvg...),
	}
	if remote.CPU.LogicalCores > 0 || len(remote.CPU.Cores) > 0 {
		cores := remote.CPU.Cores
		if len(cores) == 0 {
			cores = []pluginapi.SessionCPUTime{remote.CPU.Total}
		}
		cpuTimes := make([]collector.CPUTime, 0, len(cores))
		for _, item := range cores {
			cpuTimes = append(cpuTimes, collector.CPUTime{
				User: item.User, System: item.System, Nice: item.Nice, Idle: item.Idle,
				Iowait: item.IOWait, Irq: item.IRQ, Softirq: item.SoftIRQ, Steal: item.Steal,
			})
		}
		if state.cpuDiff == nil {
			state.cpuDiff = &collector.Difference{}
		}
		cpuResult := state.cpuDiff.Apply(now, cpuTimes, nil)
		logical := remote.CPU.LogicalCores
		if logical <= 0 {
			logical = len(cores)
		}
		snap.CPU = collector.CPUStats{
			Collecting: cpuResult.Collecting, TotalPercent: cpuResult.TotalPercent,
			PerCore: cpuResult.PerCore, LogicalCores: logical,
		}
	} else {
		snap.CPU = collector.CPUStats{Unavailable: "N/A"}
	}
	if remote.Memory.TotalBytes > 0 {
		used := uint64(0)
		if remote.Memory.TotalBytes > remote.Memory.AvailableBytes {
			used = remote.Memory.TotalBytes - remote.Memory.AvailableBytes
		}
		swapUsed := uint64(0)
		if remote.Memory.SwapTotalBytes > remote.Memory.SwapFreeBytes {
			swapUsed = remote.Memory.SwapTotalBytes - remote.Memory.SwapFreeBytes
		}
		snap.Memory = collector.MemoryStats{
			TotalBytes: remote.Memory.TotalBytes, UsedBytes: used, AvailableBytes: remote.Memory.AvailableBytes,
			SwapTotalBytes: remote.Memory.SwapTotalBytes, SwapUsedBytes: swapUsed,
		}
	} else {
		snap.Memory = collector.MemoryStats{Unavailable: "N/A"}
	}
	if remote.DisksUnavailable || len(remote.Disks) == 0 {
		snap.DisksUnavailable = "N/A"
	} else {
		for _, disk := range remote.Disks {
			item := collector.DiskStats{
				Mountpoint: cleanText(disk.Mountpoint, 120), TotalBytes: disk.TotalBytes,
				UsedBytes: disk.UsedBytes, FreeBytes: disk.AvailableBytes,
			}
			if item.TotalBytes > 0 {
				item.UsedPercent = clampPercent(float64(item.UsedBytes) / float64(item.TotalBytes) * 100)
			}
			snap.Disks = append(snap.Disks, item)
		}
	}
	if remote.NetworksUnavailable || len(remote.Networks) == 0 {
		snap.NetworkUnavailable = "N/A"
	} else {
		samples := make([]collector.NetSample, 0, len(remote.Networks))
		for _, item := range remote.Networks {
			samples = append(samples, collector.NetSample{
				Name: cleanText(item.Name, 80), BytesSent: item.BytesSent, BytesRecv: item.BytesRecv,
				ErrorsIn: item.ErrorsIn, ErrorsOut: item.ErrorsOut, DropIn: item.DropIn, DropOut: item.DropOut,
			})
		}
		if state.netDiff == nil {
			state.netDiff = &collector.Difference{}
		}
		netResult := state.netDiff.Apply(now, nil, samples)
		for _, sample := range samples {
			snap.Networks = append(snap.Networks, netResult.Network[sample.Name])
		}
	}
	if remote.ProcessesUnavailable || len(remote.Processes) == 0 {
		snap.ProcessesUnavailable = "N/A"
	} else {
		for _, item := range remote.Processes {
			snap.Processes = append(snap.Processes, collector.ProcessStats{
				PID: item.PID, Name: cleanText(item.Name, 80), User: cleanText(item.User, 64),
				Status: cleanText(item.Status, 16), CPUPercent: clampPercent(item.CPUPercent),
				MemoryPercent: clampPercent(item.MemoryPercent), ResidentBytes: item.ResidentBytes,
			})
		}
	}
	return snap
}

// HandleUI is the complete declarative UI handler. It never starts timers or
// background goroutines: sampling happens only for explicit open, refresh,
// resume and settings-action RPCs, so a hidden panel performs no collection.
func (s *Service) HandleUI(ctx context.Context, req pluginapi.UIRequest) (pluginapi.UIResponse, error) {
	if s == nil {
		return pluginapi.UIResponse{}, fmt.Errorf("system monitor service unavailable")
	}
	state := s.stateFor(req.Session)
	if state == nil {
		return pluginapi.UIResponse{}, fmt.Errorf("system monitor service unavailable")
	}
	switch req.Action {
	case "config":
		if err := s.Configure(req.Value); err != nil {
			return pluginapi.UIResponse{}, err
		}
		if req.Session != nil {
			s.mu.Lock()
			paused := state.paused
			s.mu.Unlock()
			if !paused {
				s.sample(ctx, state)
			}
		}
	case "open":
		s.mu.Lock()
		paused := state.paused
		s.mu.Unlock()
		if !paused {
			s.sample(ctx, state)
		}
	case "event":
		var event pluginapi.UIEvent
		if len(req.Value) > 0 {
			_ = json.Unmarshal(req.Value, &event)
		}
		switch event.Kind {
		case "refresh":
			s.mu.Lock()
			paused := state.paused
			s.mu.Unlock()
			if !paused {
				s.sample(ctx, state)
			}
		case "action":
			s.handleAction(ctx, state, event)
		}
	}
	return s.view(state), nil
}

func (s *Service) handleAction(ctx context.Context, state *sessionState, event pluginapi.UIEvent) {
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
		state.paused = !state.paused
		paused := state.paused
		s.mu.Unlock()
		if !paused {
			s.sample(ctx, state)
		}
	case "refresh":
		s.mu.Lock()
		paused := state.paused
		s.mu.Unlock()
		if !paused {
			s.sample(ctx, state)
		}
	case "apply-settings", "apply-filter", "sort-cpu", "sort-memory", "interval-1", "interval-2", "interval-5", "interval-10":
		s.applySettingsEvent(state, action, event.Value)
		s.mu.Lock()
		hasSample := state.hasSample
		paused := state.paused
		s.mu.Unlock()
		if !hasSample && !paused {
			s.sample(ctx, state)
		}
	}
}

func (s *Service) applySettingsEvent(state *sessionState, action string, value json.RawMessage) {
	switch action {
	case "sort-cpu":
		s.mu.Lock()
		state.sortBy = "cpu"
		s.mu.Unlock()
		return
	case "sort-memory":
		s.mu.Lock()
		state.sortBy = "memory"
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
		state.filter = cleanText(fmt.Sprint(raw), 80)
	}
	if raw, ok := payload.Values["sort"]; ok {
		value := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
		if value == "memory" {
			state.sortBy = "memory"
		} else {
			state.sortBy = "cpu"
		}
	}
	if raw, ok := payload.Values["interval"]; ok {
		if seconds, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(raw))); err == nil {
			s.cfg.IntervalSeconds = seconds
			s.cfg = s.cfg.Normalize()
		}
	}
}

func (s *Service) view(state *sessionState) pluginapi.UIResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	typ := viewTypography{}
	view := s.buildViewLocked(state, typ)
	refreshMs := 0
	if !state.paused && !s.closed && !(state.target.remote && (!state.target.connected || state.target.permissionMissing || state.permissionDenied)) {
		refreshMs = s.cfg.IntervalSeconds * 1000
	}
	view.RefreshMs = refreshMs
	return pluginapi.UIResponse{Revision: s.revision, Title: "System Monitor", View: view}
}

func (s *Service) buildViewLocked(state *sessionState, typ viewTypography) pluginapi.View {
	page := pluginapi.View{Type: "page", ID: "system-monitor"}
	statusTone, statusText := "success", "Live"
	permissionRequired := state.target.remote && (state.target.permissionMissing || state.permissionDenied)
	if state.paused {
		statusTone, statusText = "warning", "Paused"
	} else if permissionRequired {
		statusTone, statusText = "warning", "Permission required"
	} else if state.target.remote && !state.target.connected {
		statusTone, statusText = "danger", "Disconnected"
	} else if state.lastError != "" {
		statusTone, statusText = "danger", "Unavailable"
	}
	toggleLabel := "Pause"
	if state.paused {
		toggleLabel = "Resume"
	}
	page.Children = append(page.Children, pluginapi.View{Type: "toolbar", Children: []pluginapi.View{
		{Type: "badge", Text: statusText, Tone: statusTone},
		{Type: "button", ID: "toggle-pause", Label: toggleLabel, ActionID: "toggle-pause", Tone: "secondary"},
		{Type: "button", ID: "refresh", Label: "Refresh", ActionID: "refresh", Tone: "primary", Disabled: state.paused},
	}})
	if permissionRequired {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "warning", Text: "Grant Session Context and Remote System Metrics permissions to inspect the SSH session; local metrics are not substituted."})
	} else if state.target.remote && !state.target.connected {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "danger", Text: "Remote SSH session is disconnected; no local metrics are shown."})
	} else if state.lastError != "" {
		message := "Metrics temporarily unavailable; last snapshot retained."
		if state.target.remote {
			message = "Remote metrics unavailable: " + state.lastError
		}
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "danger", Text: message})
	}

	if banner := s.pressureBannerLocked(state); banner != nil {
		page.Children = append(page.Children, *banner)
	}
	page.Children = append(page.Children, s.overviewSectionLocked(state))
	page.Children = append(page.Children, s.goldenSignalsSectionLocked(state))
	page.Children = append(page.Children, s.cpuSectionLocked(state))
	page.Children = append(page.Children, s.memorySectionLocked(state))
	page.Children = append(page.Children, s.diskSectionLocked(state))
	page.Children = append(page.Children, s.networkSectionLocked(state))
	page.Children = append(page.Children, s.processCardLocked(state))
	return page
}

func (s *Service) overviewSectionLocked(state *sessionState) pluginapi.View {
	hostname := "N/A"
	if s.cfg.HideHostname {
		hostname = "hidden"
	} else if state.snapshot.Hostname != "" {
		hostname = state.snapshot.Hostname
	}
	uptime := "N/A"
	if state.hasSample {
		uptime = formatDuration(state.snapshot.UptimeSeconds)
	}
	platform := "N/A"
	if state.hasSample {
		platform = strings.TrimSpace(state.snapshot.OS + " · " + state.snapshot.Platform)
		if platform == "·" {
			platform = "N/A"
		}
	}
	target := "Local shell"
	targetTone := "accent"
	if state.target.remote {
		target = "Remote SSH"
		if state.target.hostName != "" {
			target += " · " + state.target.hostName
		}
	}
	if state.paused {
		targetTone = "warning"
	}
	interval := fmt.Sprintf("%d s interval", s.cfg.IntervalSeconds)
	if state.paused {
		interval = "Sampling paused"
	}
	return pluginapi.View{Type: "section", Label: "Overview", Description: "Session target and sampling freshness",
		Children: []pluginapi.View{{Type: "card", ID: "overview", Children: []pluginapi.View{
			{Type: "row", Children: []pluginapi.View{
				{Type: "badge", Text: target, Tone: targetTone},
				{Type: "badge", Text: interval, Tone: "neutral"},
			}},
			{Type: "grid", GridColumns: 2, Children: []pluginapi.View{
				{Type: "text", Label: "Host", Text: hostname},
				{Type: "text", Label: "Uptime", Text: uptime},
				{Type: "text", Label: "Platform", Text: platform},
				{Type: "text", Label: "Last sample", Text: lastSampleText(state.lastSample, state.hasSample)},
			}},
		}}}}
}

func (s *Service) goldenSignalsSectionLocked(state *sessionState) pluginapi.View {
	return pluginapi.View{Type: "section", Label: "Golden Signals",
		Description: "Utilization, saturation, errors and availability at a glance",
		Children: []pluginapi.View{{Type: "grid", ID: "golden-signals", Children: []pluginapi.View{
			s.cpuStatLocked(state), s.memoryStatLocked(state), s.diskStatLocked(state), s.networkStatLocked(state),
		}}}}
}

func statTile(label, value, description, hint, tone string, progress float64, hasProgress bool, values []float64) pluginapi.View {
	view := pluginapi.View{
		Type: "stat", Label: label, Text: value, Description: description, Hint: hint, Tone: tone,
		Values: append([]float64(nil), values...),
	}
	if hasProgress {
		view.Progress = clampPercent(progress)
		view.Total = 100
	}
	return view
}

func (s *Service) cpuStatLocked(state *sessionState) pluginapi.View {
	if !state.hasSample {
		if state.lastError != "" {
			return statTile("CPU", "N/A", "Metrics unavailable", "", "", 0, false, nil)
		}
		return statTile("CPU", "Collecting…", "Waiting for first sample", "", "", 0, false, nil)
	}
	cpu := state.snapshot.CPU
	if cpu.Unavailable != "" {
		return statTile("CPU", "N/A", "CPU metrics unavailable", "", "", 0, false, nil)
	}
	hint := "Load: N/A"
	if len(state.snapshot.LoadAvg) == 3 {
		hint = fmt.Sprintf("Load %.2f / %.2f / %.2f", state.snapshot.LoadAvg[0], state.snapshot.LoadAvg[1], state.snapshot.LoadAvg[2])
	}
	if cpu.Collecting {
		return statTile("CPU", "Collecting…", fmt.Sprintf("%d logical cores", cpu.LogicalCores), hint, "", 0, false, nil)
	}
	pct := clampPercent(cpu.TotalPercent)
	return statTile("CPU", formatPercent(pct), fmt.Sprintf("%d logical cores", cpu.LogicalCores), hint,
		utilizationTone(pct), pct, true, state.history.CPU)
}

func (s *Service) memoryStatLocked(state *sessionState) pluginapi.View {
	if !state.hasSample {
		return statTile("Memory", "N/A", "Waiting for first sample", "", "", 0, false, nil)
	}
	mem := state.snapshot.Memory
	if mem.Unavailable != "" || mem.TotalBytes == 0 {
		return statTile("Memory", "N/A", "Memory metrics unavailable", "", "", 0, false, nil)
	}
	pct := clampPercent(float64(mem.UsedBytes) / float64(mem.TotalBytes) * 100)
	return statTile("Memory", formatPercent(pct),
		fmt.Sprintf("Used %s / %s", formatBytes(mem.UsedBytes), formatBytes(mem.TotalBytes)),
		fmt.Sprintf("Available %s", formatBytes(mem.AvailableBytes)),
		memoryTone(pct), pct, true, state.history.Memory)
}

func (s *Service) diskStatLocked(state *sessionState) pluginapi.View {
	if !state.hasSample || state.snapshot.DisksUnavailable != "" {
		return statTile("Disk", "N/A", "Disk metrics unavailable", "", "", 0, false, nil)
	}
	worst, count := worstDisk(state.snapshot.Disks)
	if count == 0 || worst.TotalBytes == 0 {
		return statTile("Disk", "N/A", "Disk metrics unavailable", "", "", 0, false, nil)
	}
	pct := clampPercent(worst.UsedPercent)
	return statTile("Disk", formatPercent(pct),
		cleanText(worst.Mountpoint, 48),
		fmt.Sprintf("%s / %s", formatBytes(worst.UsedBytes), formatBytes(worst.TotalBytes)),
		diskTone(pct), pct, true, state.history.Disk)
}

func (s *Service) networkStatLocked(state *sessionState) pluginapi.View {
	if !state.hasSample || state.snapshot.NetworkUnavailable != "" || len(state.snapshot.Networks) == 0 {
		return statTile("Network", "N/A", "Network metrics unavailable", "", "", 0, false, nil)
	}
	var rxRate, txRate float64
	var errors, drops uint64
	ratesAvailable := false
	for _, iface := range state.snapshot.Networks {
		if iface.RatesAvailable {
			rxRate += iface.RecvRate
			txRate += iface.SendRate
			ratesAvailable = true
		}
		errors += iface.ErrorsIn + iface.ErrorsOut
		drops += iface.DropIn + iface.DropOut
	}
	if !ratesAvailable {
		return statTile("Network", "Collecting…",
			fmt.Sprintf("%d interface(s)", len(state.snapshot.Networks)),
			fmt.Sprintf("%d error(s) · %d drop(s)", errors, drops), "accent", 0, false, nil)
	}
	tone := "accent"
	if errors+drops > 0 {
		tone = "warning"
	}
	hint := fmt.Sprintf("↑ %s", formatRate(txRate))
	if errors+drops > 0 {
		hint += fmt.Sprintf(" · %d issues", errors+drops)
	}
	return statTile("Network", formatRate(rxRate+txRate),
		fmt.Sprintf("↓ %s", formatRate(rxRate)),
		hint,
		tone, 0, false, state.history.NetTotal)
}

func (s *Service) cpuSectionLocked(state *sessionState) pluginapi.View {
	section := pluginapi.View{Type: "section", Label: "CPU", Description: "Utilization, load pressure and per-core hotspots"}
	if !state.hasSample || state.snapshot.CPU.Unavailable != "" {
		section.Children = append(section.Children, pluginapi.View{Type: "text", Text: "CPU: N/A"})
		return section
	}
	cpu := state.snapshot.CPU
	tone := utilizationTone(cpu.TotalPercent)
	section.Children = append(section.Children, pluginapi.View{
		Type: "chart", ID: "cpu-chart", Label: "CPU utilization", Description: "Rolling 60 sample window",
		Format: "percent", Tone: tone,
		Series: []pluginapi.Series{{Label: "CPU", Tone: tone, Values: append([]float64(nil), state.history.CPU...)}},
	})
	if len(cpu.PerCore) > 0 {
		limit := min(len(cpu.PerCore), 16)
		cores := make([]pluginapi.View, 0, limit)
		for index, value := range cpu.PerCore[:limit] {
			pct := clampPercent(value)
			cores = append(cores, pluginapi.View{
				Type: "progress", Label: fmt.Sprintf("Core %d", index), Description: formatPercent(pct),
				Progress: pct, Total: 100, Tone: utilizationTone(pct),
			})
		}
		card := pluginapi.View{Type: "card", ID: "cpu-cores", Children: []pluginapi.View{
			{Type: "row", Children: []pluginapi.View{
				{Type: "text", Text: "Per-core utilization"},
				{Type: "badge", Text: fmt.Sprintf("%d logical cores", cpu.LogicalCores), Tone: "neutral"},
			}},
			{Type: "grid", Children: cores},
		}}
		section.Children = append(section.Children, card)
		if len(cpu.PerCore) > limit {
			section.Children = append(section.Children, pluginapi.View{
				Type: "text", Text: fmt.Sprintf("+%d more logical cores not shown", len(cpu.PerCore)-limit),
			})
		}
	}
	if len(state.snapshot.LoadAvg) > 0 && len(state.history.Load) > 0 {
		loadTone := loadPressureTone(state.snapshot.LoadAvg[0], cpu.LogicalCores)
		description := "Load average (1m) · rolling 60 sample window"
		if cpu.LogicalCores > 0 {
			description = fmt.Sprintf("Load average (1m) · %.2fx of %d cores", state.snapshot.LoadAvg[0]/float64(cpu.LogicalCores), cpu.LogicalCores)
		}
		section.Children = append(section.Children, pluginapi.View{
			Type: "chart", ID: "load-chart", Label: "Load pressure", Description: description,
			Format: "number", Tone: loadTone,
			Series: []pluginapi.Series{{Label: "Load 1m", Tone: loadTone, Values: append([]float64(nil), state.history.Load...)}},
		})
	}
	return section
}

func (s *Service) memorySectionLocked(state *sessionState) pluginapi.View {
	section := pluginapi.View{Type: "section", Label: "Memory", Description: "RAM and swap pressure"}
	if !state.hasSample || state.snapshot.Memory.Unavailable != "" || state.snapshot.Memory.TotalBytes == 0 {
		section.Children = append(section.Children, pluginapi.View{Type: "text", Text: "Memory: N/A"})
		return section
	}
	mem := state.snapshot.Memory
	pct := clampPercent(float64(mem.UsedBytes) / float64(mem.TotalBytes) * 100)
	tone := memoryTone(pct)
	section.Children = append(section.Children, pluginapi.View{
		Type: "chart", ID: "memory-chart", Label: "Memory utilization", Description: "Rolling 60 sample window",
		Format: "percent", Tone: tone,
		Series: []pluginapi.Series{{Label: "Memory", Tone: tone, Values: append([]float64(nil), state.history.Memory...)}},
	})
	card := pluginapi.View{Type: "card", ID: "memory-detail", Children: []pluginapi.View{
		{Type: "progress", Label: "RAM", Progress: pct, Total: 100, Tone: tone,
			Description: fmt.Sprintf("Used %s / %s (%s) · Available %s", formatBytes(mem.UsedBytes), formatBytes(mem.TotalBytes), formatPercent(pct), formatBytes(mem.AvailableBytes))},
	}}
	if mem.SwapUnavailable != "" || mem.SwapTotalBytes == 0 {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "Swap: N/A"})
	} else {
		swapPct := clampPercent(float64(mem.SwapUsedBytes) / float64(mem.SwapTotalBytes) * 100)
		card.Children = append(card.Children, pluginapi.View{
			Type: "progress", Label: "Swap", Progress: swapPct, Total: 100, Tone: swapTone(swapPct),
			Description: fmt.Sprintf("Swap %s / %s (%s)", formatBytes(mem.SwapUsedBytes), formatBytes(mem.SwapTotalBytes), formatPercent(swapPct)),
			Values:      append([]float64(nil), state.history.Swap...),
		})
	}
	section.Children = append(section.Children, card)
	return section
}

func (s *Service) diskSectionLocked(state *sessionState) pluginapi.View {
	section := pluginapi.View{Type: "section", Label: "Disks", Description: "Capacity saturation by mount"}
	if !state.hasSample || state.snapshot.DisksUnavailable != "" || len(state.snapshot.Disks) == 0 {
		section.Children = append(section.Children, pluginapi.View{Type: "text", Text: "Disks: N/A"})
		return section
	}
	limit := min(len(state.snapshot.Disks), 8)
	items := make([]pluginapi.Item, 0, limit)
	for _, disk := range state.snapshot.Disks[:limit] {
		if disk.Unavailable != "" {
			items = append(items, pluginapi.Item{
				ID: "disk:" + cleanText(disk.Mountpoint, 64), Title: cleanText(disk.Mountpoint, 80),
				Subtitle: "Metrics unavailable", Badge: "N/A", Tone: "neutral",
			})
			continue
		}
		pct := clampPercent(disk.UsedPercent)
		subtitle := fmt.Sprintf("%s used / %s", formatBytes(disk.UsedBytes), formatBytes(disk.TotalBytes))
		if disk.FSType != "" {
			subtitle = disk.FSType + " · " + subtitle
		}
		items = append(items, pluginapi.Item{
			ID: "disk:" + cleanText(disk.Mountpoint, 64), Title: cleanText(disk.Mountpoint, 80),
			Subtitle: subtitle, Badge: formatPercent(pct), Tone: diskTone(pct),
			Fields: []pluginapi.ItemField{{Label: "Free", Value: formatBytes(disk.FreeBytes)}, {Label: "Total", Value: formatBytes(disk.TotalBytes)}},
		})
	}
	section.Children = append(section.Children, pluginapi.View{Type: "list", ID: "disk-list", Items: items})
	if len(state.snapshot.Disks) > limit {
		section.Children = append(section.Children, pluginapi.View{Type: "text", Text: fmt.Sprintf("+%d more mounts", len(state.snapshot.Disks)-limit)})
	}
	return section
}

func (s *Service) networkSectionLocked(state *sessionState) pluginapi.View {
	section := pluginapi.View{Type: "section", Label: "Network", Description: "Throughput and interface health"}
	if !state.hasSample || state.snapshot.NetworkUnavailable != "" || len(state.snapshot.Networks) == 0 {
		section.Children = append(section.Children, pluginapi.View{Type: "text", Text: "Network: N/A"})
		return section
	}
	section.Children = append(section.Children, pluginapi.View{
		Type: "chart", ID: "network-chart", Label: "Network throughput", Description: "RX / TX · rolling 60 sample window",
		Format: "rate",
		Series: []pluginapi.Series{
			{Label: "RX", Tone: "accent", Values: append([]float64(nil), state.history.NetRX...)},
			{Label: "TX", Tone: "success", Values: append([]float64(nil), state.history.NetTX...)},
		},
	})
	limit := min(len(state.snapshot.Networks), 8)
	items := make([]pluginapi.Item, 0, limit)
	for _, iface := range state.snapshot.Networks[:limit] {
		errors := iface.ErrorsIn + iface.ErrorsOut
		drops := iface.DropIn + iface.DropOut
		badge, tone := "OK", "success"
		if errors+drops > 0 {
			badge, tone = fmt.Sprintf("%d issues", errors+drops), "warning"
		}
		rate := "Rates collecting…"
		if iface.RatesAvailable {
			rate = fmt.Sprintf("↓ %s · ↑ %s", formatRate(iface.RecvRate), formatRate(iface.SendRate))
		}
		fields := []pluginapi.ItemField{
			{Label: "Total RX", Value: formatBytes(iface.BytesRecv)},
			{Label: "Total TX", Value: formatBytes(iface.BytesSent)},
		}
		if errors+drops > 0 {
			fields = append(fields,
				pluginapi.ItemField{Label: "Errors", Value: fmt.Sprintf("in %d / out %d", iface.ErrorsIn, iface.ErrorsOut)},
				pluginapi.ItemField{Label: "Drops", Value: fmt.Sprintf("in %d / out %d", iface.DropIn, iface.DropOut)})
		}
		items = append(items, pluginapi.Item{
			ID: "iface:" + cleanText(iface.Name, 64), Title: cleanText(iface.Name, 80),
			Subtitle: rate, Badge: badge, Tone: tone, Fields: fields,
		})
	}
	section.Children = append(section.Children, pluginapi.View{Type: "list", ID: "network-list", Items: items})
	if len(state.snapshot.Networks) > limit {
		section.Children = append(section.Children, pluginapi.View{Type: "text", Text: fmt.Sprintf("+%d more interfaces", len(state.snapshot.Networks)-limit)})
	}
	return section
}

func (s *Service) processCardLocked(state *sessionState) pluginapi.View {
	card := pluginapi.View{Type: "section", Label: "Processes", Description: "Read-only top processes by CPU or memory",
		Children: []pluginapi.View{}}
	if !state.hasSample || state.snapshot.ProcessesUnavailable != "" {
		card.Children = append(card.Children, pluginapi.View{Type: "text", Text: "Processes: N/A"})
		return card
	}
	intervalOptions := []pluginapi.Option{{Value: "1", Label: "1 s"}, {Value: "2", Label: "2 s"}, {Value: "5", Label: "5 s"}, {Value: "10", Label: "10 s"}}
	card.Children = append(card.Children, pluginapi.View{Type: "card", ID: "processes", Children: []pluginapi.View{
		{Type: "form", ID: "process-controls", Children: []pluginapi.View{
			{Type: "text_input", ID: "filter", Label: "Process filter", Value: state.filter, Placeholder: "name filter"},
			{Type: "grid", GridColumns: 2, Children: []pluginapi.View{
				{Type: "select", ID: "sort", Label: "Sort", Value: state.sortBy, Options: []pluginapi.Option{{Value: "cpu", Label: "CPU"}, {Value: "memory", Label: "Memory"}}},
				{Type: "select", ID: "interval", Label: "Interval", Value: strconv.Itoa(s.cfg.IntervalSeconds), Options: intervalOptions},
			}},
			{Type: "button", ID: "apply", Label: "Apply", ActionID: "apply-settings", Tone: "primary"},
		}},
	}})
	processes := collector.SortAndFilterProcesses(state.snapshot.Processes, state.filter, state.sortBy, s.cfg.ProcessLimit)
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
		{Label: "PID", Width: 40}, {Label: "Name", Grow: 1}, {Label: "State", Width: 42},
		{Label: "CPU %", Width: 46, Align: "right"}, {Label: "Mem %", Width: 46, Align: "right"}, {Label: "RSS", Width: 64, Align: "right"},
	}, Rows: rows})
	return card
}

func (s *Service) pressureBannerLocked(state *sessionState) *pluginapi.View {
	if !state.hasSample || state.paused {
		return nil
	}
	var alerts []string
	danger := false
	add := func(level string, text string) {
		alerts = append(alerts, text)
		if level == "danger" {
			danger = true
		}
	}
	if cpu := state.snapshot.CPU; cpu.Unavailable == "" && !cpu.Collecting {
		switch tone := utilizationTone(cpu.TotalPercent); tone {
		case "warning", "danger":
			add(tone, "CPU "+formatPercent(cpu.TotalPercent))
		}
	}
	if mem := state.snapshot.Memory; mem.Unavailable == "" && mem.TotalBytes > 0 {
		pct := clampPercent(float64(mem.UsedBytes) / float64(mem.TotalBytes) * 100)
		switch tone := memoryTone(pct); tone {
		case "warning", "danger":
			add(tone, "Memory "+formatPercent(pct))
		}
	}
	if state.snapshot.DisksUnavailable == "" {
		if worst, count := worstDisk(state.snapshot.Disks); count > 0 {
			switch tone := diskTone(worst.UsedPercent); tone {
			case "warning", "danger":
				add(tone, cleanText(worst.Mountpoint, 32)+" "+formatPercent(worst.UsedPercent))
			}
		}
	}
	if len(state.snapshot.LoadAvg) > 0 && state.snapshot.CPU.LogicalCores > 0 {
		switch tone := loadPressureTone(state.snapshot.LoadAvg[0], state.snapshot.CPU.LogicalCores); tone {
		case "warning", "danger":
			add(tone, fmt.Sprintf("Load %.2f", state.snapshot.LoadAvg[0]))
		}
	}
	if len(alerts) == 0 {
		return nil
	}
	tone := "warning"
	if danger {
		tone = "danger"
	}
	return &pluginapi.View{Type: "banner", Tone: tone, Text: "Resource pressure · " + strings.Join(alerts, " · ")}
}

func worstDisk(disks []collector.DiskStats) (collector.DiskStats, int) {
	var worst collector.DiskStats
	count := 0
	for _, disk := range disks {
		if disk.Unavailable != "" {
			continue
		}
		count++
		if count == 1 || disk.UsedPercent > worst.UsedPercent {
			worst = disk
		}
	}
	return worst, count
}

func utilizationTone(percent float64) string {
	switch {
	case percent >= 90:
		return "danger"
	case percent >= 70:
		return "warning"
	default:
		return "success"
	}
}

func memoryTone(percent float64) string {
	switch {
	case percent >= 90:
		return "danger"
	case percent >= 75:
		return "warning"
	default:
		return "success"
	}
}

func diskTone(percent float64) string {
	switch {
	case percent >= 90:
		return "danger"
	case percent >= 80:
		return "warning"
	default:
		return "success"
	}
}

func swapTone(percent float64) string {
	switch {
	case percent >= 90:
		return "danger"
	case percent >= 60:
		return "warning"
	default:
		return "accent"
	}
}

func loadPressureTone(load float64, cores int) string {
	if load < 0 || cores <= 0 {
		return "success"
	}
	ratio := load / float64(cores)
	switch {
	case ratio >= 1.5:
		return "danger"
	case ratio >= 1.0:
		return "warning"
	default:
		return "success"
	}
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
