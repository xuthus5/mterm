package application

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	pluginapi "mterm/pkg/pluginapi/v1"
)

const remoteSystemProbeScript = `LC_ALL=C
export LC_ALL

fail() {
  printf 'error\t%s\n' "$1"
  printf 'end\n'
  exit 0
}

if [ ! -r /proc/stat ] || [ ! -r /proc/meminfo ]; then
  fail "remote host does not expose Linux /proc metrics"
fi

hostname=$(uname -n 2>/dev/null || hostname 2>/dev/null || true)
kernel=$(uname -s 2>/dev/null || true)
release=$(uname -r 2>/dev/null || true)
platform=""
if [ -r /etc/os-release ]; then
  platform=$(awk -F= '/^PRETTY_NAME=/{v=substr($0,index($0,"=")+1); gsub(/^"|"$/,"",v); print v; exit}' /etc/os-release 2>/dev/null)
fi
if [ -z "$platform" ]; then
  platform=$(printf '%s %s' "$kernel" "$release")
fi
uptime=$(awk '{printf "%d", $1}' /proc/uptime 2>/dev/null || true)
printf 'meta\t%s\t%s\t%s\t%s\n' "$hostname" "$kernel" "$platform" "$uptime"
awk '{printf "load\t%s\t%s\t%s\n", $1+0, $2+0, $3+0; exit}' /proc/loadavg 2>/dev/null
awk '/^cpu / {printf "cpu\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", $2+0,$3+0,$4+0,$5+0,$6+0,$7+0,$8+0,$9+0; exit}' /proc/stat 2>/dev/null
awk '/^cpu[0-9]+ / {printf "core\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", $2+0,$3+0,$4+0,$5+0,$6+0,$7+0,$8+0,$9+0}' /proc/stat 2>/dev/null
awk '
  /^MemTotal:/ {t=$2}
  /^MemFree:/ {f=$2}
  /^MemAvailable:/ {a=$2}
  /^Buffers:/ {b=$2}
  /^Cached:/ {c=$2}
  /^SwapTotal:/ {st=$2}
  /^SwapFree:/ {sf=$2}
  END {
    if (a == "") a = f + b + c
    printf "mem\t%.0f\t%.0f\t%.0f\t%.0f\t%.0f\t%.0f\n", t, a, f, st, sf, b + c
  }
' /proc/meminfo 2>/dev/null
if command -v df >/dev/null 2>&1; then
  df -Pk 2>/dev/null | awk '
    NR > 1 && $2 + 0 > 0 {
      mount = $6
      if (mount == "" || mount ~ /^\/(proc|sys|dev)(\/|$)/) next
      if (seen[mount]++) next
      if (count++ >= 32) next
      printf "disk\t%s\t%.0f\t%.0f\t%.0f\n", mount, $2 * 1024, $3 * 1024, $4 * 1024
    }'
fi
if [ -r /proc/net/dev ]; then
  awk 'NR > 2 {name=$1; sub(/:$/, "", name); if (name == "") next; printf "net\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", name, $2+0, $4+0, $5+0, $10+0, $12+0, $13+0}' /proc/net/dev 2>/dev/null
fi
ps_data=""
if command -v ps >/dev/null 2>&1; then
  ps_data=$(ps -eo pid=,comm=,user=,stat=,pcpu=,pmem=,rss= 2>/dev/null | head -n 200)
  if [ -z "$ps_data" ]; then
    ps_data=$(ps ax -o pid=,comm=,user=,stat=,pcpu=,pmem=,rss= 2>/dev/null | head -n 200)
  fi
fi
if [ -n "$ps_data" ]; then
  printf '%s\n' "$ps_data" | awk '{
    if (NF < 7) next
    name = $2
    for (i = 3; i <= NF - 5; i++) name = name " " $i
    printf "proc\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", $1, name, $(NF-4), $(NF-3), $(NF-2), $(NF-1), $NF
  }'
fi
printf 'end\n'
`

func parseRemoteSystemSnapshot(raw []byte) (pluginapi.SessionSystemSnapshot, error) {
	var snapshot pluginapi.SessionSystemSnapshot
	var probeError string
	sawEnd := false
	seenMeta := false
	seenCPU := false
	seenMemory := false
	seenDisk := false
	seenNetwork := false

	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) == 0 {
			continue
		}
		switch parts[0] {
		case "error":
			if len(parts) >= 2 {
				probeError = sanitizeRemoteText(parts[1], 240)
			} else {
				probeError = "remote system probe is unsupported"
			}
		case "meta":
			if len(parts) >= 5 {
				snapshot.Hostname = cleanRemoteField(parts[1], 80)
				snapshot.OS = cleanRemoteField(parts[2], 32)
				snapshot.Platform = cleanRemoteField(parts[3], 120)
				snapshot.UptimeSeconds = parseRemoteUint(parts[4])
				seenMeta = true
			}
		case "load":
			if len(parts) >= 4 {
				values := make([]float64, 0, 3)
				for _, part := range parts[1:4] {
					if value, ok := parseRemoteFloat(part); ok {
						values = append(values, value)
					}
				}
				if len(values) == 3 {
					snapshot.LoadAvg = values
				}
			}
		case "cpu":
			if len(parts) >= 9 {
				if value, ok := parseRemoteCPUTime(parts[1:9]); ok {
					snapshot.CPU.Total = value
					seenCPU = true
				}
			}
		case "core":
			if len(parts) >= 9 && len(snapshot.CPU.Cores) < 256 {
				if value, ok := parseRemoteCPUTime(parts[1:9]); ok {
					snapshot.CPU.Cores = append(snapshot.CPU.Cores, value)
				}
			}
		case "mem":
			if len(parts) >= 7 {
				total := kibToBytes(parseRemoteUint(parts[1]))
				available := kibToBytes(parseRemoteUint(parts[2]))
				free := kibToBytes(parseRemoteUint(parts[3]))
				swapTotal := kibToBytes(parseRemoteUint(parts[4]))
				swapFree := kibToBytes(parseRemoteUint(parts[5]))
				cached := kibToBytes(parseRemoteUint(parts[6]))
				snapshot.Memory = pluginapi.SessionSystemMemory{
					TotalBytes: total, AvailableBytes: available, FreeBytes: free,
					SwapTotalBytes: swapTotal, SwapFreeBytes: swapFree, CachedBytes: cached,
				}
				seenMemory = true
			}
		case "disk":
			if len(parts) >= 5 && len(snapshot.Disks) < 32 {
				mount := cleanRemoteField(parts[1], 160)
				if mount == "" {
					continue
				}
				snapshot.Disks = append(snapshot.Disks, pluginapi.SessionDiskStats{
					Mountpoint: mount, TotalBytes: parseRemoteUint(parts[2]),
					UsedBytes: parseRemoteUint(parts[3]), AvailableBytes: parseRemoteUint(parts[4]),
				})
				seenDisk = true
			}
		case "net":
			if len(parts) >= 8 && len(snapshot.Networks) < 32 {
				name := cleanRemoteField(parts[1], 80)
				if name == "" {
					continue
				}
				snapshot.Networks = append(snapshot.Networks, pluginapi.SessionNetworkStats{
					Name: name, BytesRecv: parseRemoteUint(parts[2]), ErrorsIn: parseRemoteUint(parts[3]),
					DropIn: parseRemoteUint(parts[4]), BytesSent: parseRemoteUint(parts[5]),
					ErrorsOut: parseRemoteUint(parts[6]), DropOut: parseRemoteUint(parts[7]),
				})
				seenNetwork = true
			}
		case "proc":
			if len(parts) >= 8 && len(snapshot.Processes) < 100 {
				pid64, err := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 32)
				if err != nil || pid64 == 0 {
					continue
				}
				cpu, _ := parseRemoteFloat(parts[5])
				mem, _ := parseRemoteFloat(parts[6])
				snapshot.Processes = append(snapshot.Processes, pluginapi.SessionProcessStats{
					PID: int32(pid64), Name: cleanRemoteField(parts[2], 80), User: cleanRemoteField(parts[3], 64),
					Status: cleanRemoteField(parts[4], 16), CPUPercent: clampRemotePercent(cpu),
					MemoryPercent: clampRemotePercent(mem), ResidentBytes: kibToBytes(parseRemoteUint(parts[7])),
				})
			}
		case "end":
			sawEnd = true
		}
	}

	if probeError != "" {
		return pluginapi.SessionSystemSnapshot{}, &SessionReadError{Reason: SessionReadReasonRemoteUnsupported, Message: probeError}
	}
	if !sawEnd {
		return pluginapi.SessionSystemSnapshot{}, &SessionReadError{Reason: SessionReadReasonRemoteReadFailed, Message: "远端系统指标响应不完整"}
	}
	if !seenMeta || snapshot.Hostname == "" && snapshot.OS == "" {
		return pluginapi.SessionSystemSnapshot{}, &SessionReadError{Reason: SessionReadReasonRemoteReadFailed, Message: "远端系统指标缺少主机信息"}
	}
	if snapshot.OS == "" {
		snapshot.OS = "linux"
	}
	if snapshot.Platform == "" {
		snapshot.Platform = "Linux"
	}
	if !seenCPU {
		snapshot.CPU = pluginapi.SessionSystemCPU{}
	} else {
		snapshot.CPU.LogicalCores = len(snapshot.CPU.Cores)
		if snapshot.CPU.LogicalCores == 0 {
			snapshot.CPU.LogicalCores = 1
		}
	}
	if !seenMemory || snapshot.Memory.TotalBytes == 0 {
		snapshot.Memory = pluginapi.SessionSystemMemory{}
	}
	snapshot.DisksUnavailable = !seenDisk
	snapshot.NetworksUnavailable = !seenNetwork
	snapshot.ProcessesUnavailable = len(snapshot.Processes) == 0
	sort.SliceStable(snapshot.Processes, func(i, j int) bool {
		if snapshot.Processes[i].CPUPercent != snapshot.Processes[j].CPUPercent {
			return snapshot.Processes[i].CPUPercent > snapshot.Processes[j].CPUPercent
		}
		return snapshot.Processes[i].PID < snapshot.Processes[j].PID
	})
	if len(snapshot.Processes) > 100 {
		snapshot.Processes = snapshot.Processes[:100]
	}
	return snapshot, nil
}

func parseRemoteCPUTime(parts []string) (pluginapi.SessionCPUTime, bool) {
	if len(parts) < 8 {
		return pluginapi.SessionCPUTime{}, false
	}
	values := make([]float64, 8)
	for i := 0; i < 8; i++ {
		value, ok := parseRemoteFloat(parts[i])
		if !ok {
			return pluginapi.SessionCPUTime{}, false
		}
		values[i] = value
	}
	return pluginapi.SessionCPUTime{
		User: values[0], Nice: values[1], System: values[2], Idle: values[3],
		IOWait: values[4], IRQ: values[5], SoftIRQ: values[6], Steal: values[7],
	}, true
}

func parseRemoteFloat(value string) (float64, bool) {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 {
		return 0, false
	}
	return parsed, true
}

func parseRemoteUint(value string) uint64 {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0
	}
	if parsed, err := strconv.ParseUint(text, 10, 64); err == nil {
		return parsed
	}
	if parsed, err := strconv.ParseFloat(text, 64); err == nil && parsed >= 0 && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed < float64(math.MaxUint64) {
		return uint64(parsed)
	}
	return 0
}

func kibToBytes(kib uint64) uint64 {
	if kib > math.MaxUint64/1024 {
		return math.MaxUint64
	}
	return kib * 1024
}

func clampRemotePercent(value float64) float64 {
	if math.IsNaN(value) || value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func cleanRemoteField(value string, maxBytes int) string {
	value = strings.TrimSpace(strings.ToValidUTF8(value, "?"))
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}
