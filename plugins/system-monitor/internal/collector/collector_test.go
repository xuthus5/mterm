package collector

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSystemMonitorRateDiffer(t *testing.T) {
	d := &Difference{}
	start := time.Unix(100, 0)
	first := d.Apply(start,
		[]CPUTime{{User: 10, System: 5, Idle: 85}, {User: 20, System: 10, Idle: 70}},
		[]NetSample{{Name: "eth0", BytesRecv: 1000, BytesSent: 500}})
	if !first.Collecting || first.Network["eth0"].RatesAvailable {
		t.Fatalf("first sample = %+v", first)
	}
	second := d.Apply(start.Add(2*time.Second),
		[]CPUTime{{User: 30, System: 20, Idle: 150}, {User: 30, System: 15, Idle: 155}},
		[]NetSample{{Name: "eth0", BytesRecv: 3048, BytesSent: 2548}})
	if second.Collecting || second.TotalPercent != 25 || len(second.PerCore) != 2 || second.PerCore[0] != 35 || second.PerCore[1] != 15 {
		t.Fatalf("second CPU sample = %+v", second)
	}
	eth := second.Network["eth0"]
	if !eth.RatesAvailable || eth.RecvRate != 1024 || eth.SendRate != 1024 {
		t.Fatalf("second network sample = %+v", eth)
	}
	// Counter reset is clamped instead of producing a negative rate.
	third := d.Apply(start.Add(4*time.Second),
		[]CPUTime{{User: 30, System: 20, Idle: 150}, {User: 30, System: 15, Idle: 155}},
		[]NetSample{{Name: "eth0", BytesRecv: 10, BytesSent: 20}})
	if third.Network["eth0"].RecvRate != 0 || third.Network["eth0"].SendRate != 0 || third.TotalPercent != 0 {
		t.Fatalf("counter reset = %+v", third)
	}
	d.Reset()
	if next := d.Apply(start.Add(6*time.Second), []CPUTime{{User: 1, Idle: 9}}, nil); !next.Collecting {
		t.Fatal("Reset did not clear baseline")
	}
}

func TestSystemMonitorProcessSortFilterAndLimit(t *testing.T) {
	processes := []ProcessStats{
		{PID: 3, Name: "worker-alpha", CPUPercent: 10, MemoryPercent: 30, ResidentBytes: 300},
		{PID: 1, Name: "init", CPUPercent: 50, MemoryPercent: 5, ResidentBytes: 100},
		{PID: 2, Name: "worker-beta", CPUPercent: 20, MemoryPercent: 25, ResidentBytes: 500},
	}
	byCPU := SortAndFilterProcesses(processes, "", "cpu", 2)
	if len(byCPU) != 2 || byCPU[0].PID != 1 || byCPU[1].PID != 2 {
		t.Fatalf("CPU sort = %+v", byCPU)
	}
	byMemory := SortAndFilterProcesses(processes, "WORKER", "memory", 10)
	if len(byMemory) != 2 || byMemory[0].PID != 3 || byMemory[1].PID != 2 {
		t.Fatalf("memory filter/sort = %+v", byMemory)
	}
	if got := SortAndFilterProcesses(processes, "", "cpu", 500); len(got) != 3 {
		t.Fatalf("limit normalized got %d", len(got))
	}
}

func TestSystemMonitorLabelTruncationKeepsUTF8(t *testing.T) {
	got := cleanLabel(strings.Repeat("界", 10), 8)
	if len(got) > 8 || !utf8.ValidString(got) || got != "界界" {
		t.Fatalf("cleanLabel = %q (len=%d, valid=%t)", got, len(got), utf8.ValidString(got))
	}
	invalid := cleanLabel(string([]byte{'a', 0xff, 'b'}), 80)
	if !utf8.ValidString(invalid) {
		t.Fatalf("cleanLabel returned invalid UTF-8: %q", invalid)
	}
}
