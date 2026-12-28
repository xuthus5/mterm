package collector

import (
	"context"
	"sort"
	"sync"
	"time"
)

// Snapshot is the protocol-neutral, bounded local host sample. It never
// contains command lines, environment variables, open files or working
// directories.
type Snapshot struct {
	CollectedAt   time.Time
	Hostname      string
	OS            string
	Platform      string
	UptimeSeconds uint64
	LoadAvg       []float64
	CPU           CPUStats
	Memory        MemoryStats
	Disks         []DiskStats
	Networks      []NetStats
	Processes     []ProcessStats

	DisksUnavailable     string
	NetworkUnavailable   string
	ProcessesUnavailable string
}

type CPUStats struct {
	Collecting   bool
	Unavailable  string
	TotalPercent float64
	PerCore      []float64
	LogicalCores int
}

type MemoryStats struct {
	Unavailable       string
	TotalBytes        uint64
	UsedBytes         uint64
	AvailableBytes    uint64
	SwapTotalBytes    uint64
	SwapUsedBytes     uint64
	SwapUnavailable   string
	MemoryUnavailable string
}

type DiskStats struct {
	Mountpoint  string
	FSType      string
	TotalBytes  uint64
	UsedBytes   uint64
	FreeBytes   uint64
	UsedPercent float64
	Unavailable string
}

type NetStats struct {
	Name           string
	BytesSent      uint64
	BytesRecv      uint64
	SendRate       float64
	RecvRate       float64
	ErrorsIn       uint64
	ErrorsOut      uint64
	DropIn         uint64
	DropOut        uint64
	RatesAvailable bool
}

type ProcessStats struct {
	PID             int32
	Name            string
	User            string
	Status          string
	CPUPercent      float64
	MemoryPercent   float64
	ResidentBytes   uint64
	StartedAtMillis uint64
}

type Collector interface {
	Snapshot(context.Context) (Snapshot, error)
	Close() error
}

type CPUTime struct {
	User, System, Nice, Idle, Iowait, Irq, Softirq, Steal float64
	Guest, GuestNice                                      float64
}

func (t CPUTime) Total() float64 {
	return t.User + t.System + t.Nice + t.Idle + t.Iowait + t.Irq + t.Softirq + t.Steal
}

func (t CPUTime) Busy() float64 {
	return t.User + t.System + t.Nice + t.Irq + t.Softirq + t.Steal
}

type NetSample struct {
	Name                                 string
	BytesSent, BytesRecv                 uint64
	ErrorsIn, ErrorsOut, DropIn, DropOut uint64
}

// Difference converts cumulative CPU times and network counters into
// utilization and rates. The first sample is marked collecting and is never
// mistaken for a live rate.
type Difference struct {
	mu      sync.Mutex
	hasPrev bool
	prevAt  time.Time
	prevCPU []CPUTime
	prevNet map[string]NetSample
}

type DifferenceResult struct {
	Collecting   bool
	TotalPercent float64
	PerCore      []float64
	Network      map[string]NetStats
}

func (d *Difference) Apply(now time.Time, cpus []CPUTime, nets []NetSample) DifferenceResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	result := DifferenceResult{PerCore: make([]float64, len(cpus)), Network: map[string]NetStats{}}
	if !d.hasPrev {
		d.hasPrev = true
		d.prevAt = now
		d.prevCPU = append([]CPUTime(nil), cpus...)
		d.prevNet = map[string]NetSample{}
		for _, item := range nets {
			d.prevNet[item.Name] = item
			result.Network[item.Name] = NetStatsFromSample(item, 0, 0, false)
		}
		result.Collecting = true
		return result
	}
	elapsed := now.Sub(d.prevAt).Seconds()
	if elapsed <= 0 {
		elapsed = 1
	}
	var totalBusy, totalAll float64
	for i, current := range cpus {
		var busyDelta, allDelta float64
		if i < len(d.prevCPU) {
			prev := d.prevCPU[i]
			busyDelta = maxFloat(0, current.Busy()-prev.Busy())
			allDelta = maxFloat(0, current.Total()-prev.Total())
		}
		pct := percent(busyDelta, allDelta)
		result.PerCore[i] = pct
		totalBusy += busyDelta
		totalAll += allDelta
	}
	result.TotalPercent = percent(totalBusy, totalAll)
	nextNet := map[string]NetSample{}
	for _, item := range nets {
		prev, ok := d.prevNet[item.Name]
		var rxRate, txRate float64
		if ok {
			if item.BytesRecv >= prev.BytesRecv {
				rxRate = float64(item.BytesRecv-prev.BytesRecv) / elapsed
			}
			if item.BytesSent >= prev.BytesSent {
				txRate = float64(item.BytesSent-prev.BytesSent) / elapsed
			}
		}
		result.Network[item.Name] = NetStatsFromSample(item, rxRate, txRate, ok)
		nextNet[item.Name] = item
	}
	d.prevAt = now
	d.prevCPU = append(d.prevCPU[:0], cpus...)
	d.prevNet = nextNet
	return result
}

func NetStatsFromSample(sample NetSample, rxRate, txRate float64, ratesAvailable bool) NetStats {
	return NetStats{
		Name: sample.Name, BytesSent: sample.BytesSent, BytesRecv: sample.BytesRecv,
		SendRate: txRate, RecvRate: rxRate, ErrorsIn: sample.ErrorsIn, ErrorsOut: sample.ErrorsOut,
		DropIn: sample.DropIn, DropOut: sample.DropOut, RatesAvailable: ratesAvailable,
	}
}

func (d *Difference) Reset() {
	d.mu.Lock()
	d.hasPrev = false
	d.prevAt = time.Time{}
	d.prevCPU = nil
	d.prevNet = nil
	d.mu.Unlock()
}

func percent(busy, total float64) float64 {
	if total <= 0 || busy <= 0 {
		return 0
	}
	value := busy / total * 100
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// SortAndFilterProcesses returns a bounded, privacy-preserving process view.
func SortAndFilterProcesses(processes []ProcessStats, filter, sortBy string, limit int) []ProcessStats {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	filter = lowerTrim(filter)
	out := make([]ProcessStats, 0, min(len(processes), limit))
	for _, item := range processes {
		if filter != "" && !containsFold(item.Name, filter) {
			continue
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if sortBy == "memory" {
			if out[i].MemoryPercent != out[j].MemoryPercent {
				return out[i].MemoryPercent > out[j].MemoryPercent
			}
			if out[i].ResidentBytes != out[j].ResidentBytes {
				return out[i].ResidentBytes > out[j].ResidentBytes
			}
		} else if out[i].CPUPercent != out[j].CPUPercent {
			return out[i].CPUPercent > out[j].CPUPercent
		}
		return out[i].PID < out[j].PID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func lowerTrim(value string) string {
	start, end := 0, len(value)
	for start < end && (value[start] == ' ' || value[start] == '\t') {
		start++
	}
	for end > start && (value[end-1] == ' ' || value[end-1] == '\t') {
		end--
	}
	return lowerASCII(value[start:end])
}

func lowerASCII(value string) string {
	buf := []byte(value)
	for i, b := range buf {
		if b >= 'A' && b <= 'Z' {
			buf[i] = b + ('a' - 'A')
		}
	}
	return string(buf)
}

func containsFold(value, lowerNeedle string) bool {
	return len(lowerNeedle) == 0 || indexOf(lowerASCII(value), lowerNeedle) >= 0
}

func indexOf(haystack, needle string) int {
	if len(needle) == 0 {
		return 0
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
