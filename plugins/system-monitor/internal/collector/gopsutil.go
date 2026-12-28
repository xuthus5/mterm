package collector

import (
	"context"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

const (
	maxDisks       = 32
	maxInterfaces  = 32
	maxProcessScan = 4096
	maxProcessRows = 100
)

// GopsutilCollector implements Collector using pure-Go platform APIs wrapped
// by gopsutil. It never shells out and never reads command lines or
// environments.
type GopsutilCollector struct {
	cpuDiff *Difference
	netDiff *Difference
}

func NewGopsutilCollector() *GopsutilCollector {
	return &GopsutilCollector{cpuDiff: &Difference{}, netDiff: &Difference{}}
}

func (c *GopsutilCollector) Close() error { return nil }

func (c *GopsutilCollector) Snapshot(ctx context.Context) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	now := time.Now().UTC()
	snapshot := Snapshot{CollectedAt: now}

	if info, err := host.InfoWithContext(ctx); err == nil && info != nil {
		snapshot.Hostname = cleanLabel(info.Hostname, 80)
		snapshot.OS = cleanLabel(info.OS, 32)
		snapshot.Platform = cleanLabel(strings.TrimSpace(info.Platform+" "+info.PlatformVersion), 80)
		snapshot.UptimeSeconds = info.Uptime
	} else {
		snapshot.Platform = "N/A"
	}
	if avg, err := load.AvgWithContext(ctx); err == nil && avg != nil {
		snapshot.LoadAvg = []float64{avg.Load1, avg.Load5, avg.Load15}
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}

	// CPU utilization is derived from deltas between two samples. The first
	// frame is explicitly marked Collecting rather than reporting a bogus rate.
	if times, err := cpu.TimesWithContext(ctx, true); err == nil && len(times) > 0 {
		cpuTimes := make([]CPUTime, 0, len(times))
		for _, item := range times {
			cpuTimes = append(cpuTimes, CPUTime{
				User: item.User, System: item.System, Nice: item.Nice, Idle: item.Idle,
				Iowait: item.Iowait, Irq: item.Irq, Softirq: item.Softirq, Steal: item.Steal,
				Guest: item.Guest, GuestNice: item.GuestNice,
			})
		}
		cpuResult := c.cpuDiff.Apply(now, cpuTimes, nil)
		snapshot.CPU = CPUStats{
			Collecting: cpuResult.Collecting, TotalPercent: cpuResult.TotalPercent,
			PerCore: cpuResult.PerCore, LogicalCores: len(cpuTimes),
		}
	} else {
		snapshot.CPU = CPUStats{LogicalCores: runtime.NumCPU(), Unavailable: "N/A"}
	}

	if vm, err := mem.VirtualMemoryWithContext(ctx); err == nil && vm != nil {
		snapshot.Memory.TotalBytes = vm.Total
		snapshot.Memory.UsedBytes = vm.Used
		snapshot.Memory.AvailableBytes = vm.Available
	} else {
		snapshot.Memory.Unavailable = "N/A"
	}
	if swap, err := mem.SwapMemoryWithContext(ctx); err == nil && swap != nil {
		snapshot.Memory.SwapTotalBytes = swap.Total
		snapshot.Memory.SwapUsedBytes = swap.Used
	} else {
		snapshot.Memory.SwapUnavailable = "N/A"
	}

	if parts, err := disk.PartitionsWithContext(ctx, false); err == nil {
		snapshot.Disks = collectDisks(ctx, parts)
	} else {
		snapshot.DisksUnavailable = "N/A"
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}

	if counters, err := gnet.IOCountersWithContext(ctx, true); err == nil {
		samples := make([]NetSample, 0, len(counters))
		for _, item := range counters {
			samples = append(samples, NetSample{
				Name: cleanLabel(item.Name, 80), BytesSent: item.BytesSent, BytesRecv: item.BytesRecv,
				ErrorsIn: item.Errin, ErrorsOut: item.Errout, DropIn: item.Dropin, DropOut: item.Dropout,
			})
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i].Name < samples[j].Name })
		if len(samples) > maxInterfaces {
			samples = samples[:maxInterfaces]
		}
		netResult := c.netDiff.Apply(now, nil, samples)
		snapshot.Networks = make([]NetStats, 0, len(samples))
		for _, sample := range samples {
			snapshot.Networks = append(snapshot.Networks, netResult.Network[sample.Name])
		}
	} else {
		snapshot.NetworkUnavailable = "N/A"
	}

	processes, unavailable := collectProcesses(ctx)
	snapshot.Processes = processes
	snapshot.ProcessesUnavailable = unavailable
	return snapshot, nil
}

func collectDisks(ctx context.Context, parts []disk.PartitionStat) []DiskStats {
	seen := map[string]bool{}
	out := make([]DiskStats, 0, min(len(parts), maxDisks))
	sort.Slice(parts, func(i, j int) bool { return parts[i].Mountpoint < parts[j].Mountpoint })
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return out
		}
		mount := cleanLabel(part.Mountpoint, 120)
		if mount == "" || seen[mount] {
			continue
		}
		seen[mount] = true
		usage, err := disk.UsageWithContext(ctx, part.Mountpoint)
		item := DiskStats{Mountpoint: mount, FSType: cleanLabel(part.Fstype, 32)}
		if err != nil || usage == nil {
			item.Unavailable = "N/A"
		} else {
			item.TotalBytes = usage.Total
			item.UsedBytes = usage.Used
			item.FreeBytes = usage.Free
			item.UsedPercent = clampPercent(usage.UsedPercent)
		}
		out = append(out, item)
		if len(out) >= maxDisks {
			break
		}
	}
	return out
}

func collectProcesses(ctx context.Context) ([]ProcessStats, string) {
	procs, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return nil, "N/A"
	}
	if len(procs) > maxProcessScan {
		procs = procs[:maxProcessScan]
	}
	out := make([]ProcessStats, 0, len(procs))
	for _, proc := range procs {
		if proc == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return SortAndFilterProcesses(out, "", "cpu", maxProcessRows), ""
		}
		item := ProcessStats{PID: proc.Pid}
		if name, err := proc.NameWithContext(ctx); err == nil {
			item.Name = cleanLabel(name, 80)
		}
		if name := item.Name; name == "" {
			item.Name = "process"
		}
		if user, err := proc.UsernameWithContext(ctx); err == nil {
			item.User = cleanLabel(user, 64)
		}
		if status, err := proc.StatusWithContext(ctx); err == nil && len(status) > 0 {
			item.Status = cleanLabel(status[0], 24)
		}
		if pct, err := proc.CPUPercentWithContext(ctx); err == nil {
			item.CPUPercent = clampPercent(pct)
		}
		if pct, err := proc.MemoryPercentWithContext(ctx); err == nil {
			item.MemoryPercent = clampPercent(float64(pct))
		}
		if info, err := proc.MemoryInfoWithContext(ctx); err == nil && info != nil {
			item.ResidentBytes = info.RSS
		}
		if created, err := proc.CreateTimeWithContext(ctx); err == nil && created > 0 {
			item.StartedAtMillis = uint64(created)
		}
		out = append(out, item)
	}
	return SortAndFilterProcesses(out, "", "cpu", maxProcessRows), ""
}

func cleanLabel(value string, maxBytes int) string {
	value = strings.TrimSpace(value)
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "?")
	}
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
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

func clampPercent(value float64) float64 {
	if value != value || value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}
