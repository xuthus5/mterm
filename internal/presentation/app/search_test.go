package app

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"mterm/internal/domain/model"
)

func searchFixture(hostCount int) *app {
	a := newApp()
	groups := make([]model.Group, 20)
	for i := range groups {
		groups[i] = model.Group{ID: fmt.Sprintf("g-%02d", i), Name: fmt.Sprintf("环境 %02d", i)}
	}
	hosts := make([]model.Host, hostCount)
	for i := range hosts {
		hosts[i] = model.Host{
			ID:      fmt.Sprintf("h-%04d", i),
			GroupID: groups[i%len(groups)].ID,
			Name:    fmt.Sprintf("web-%04d", i),
			Addr:    fmt.Sprintf("10.%d.%d.%d", i/65536%256, i/256%256, i%256),
			User:    fmt.Sprintf("deploy-%02d", i%20),
		}
	}
	a.groups.Set(groups)
	a.hosts.Set(hosts)
	a.query.Set("web-0999")
	return a
}

func TestSearch1000HostsP95Under50ms(t *testing.T) {
	a := searchFixture(1000)
	const samples = 40
	durations := make([]time.Duration, samples)
	for i := range durations {
		start := time.Now()
		roots := a.tree()
		durations[i] = time.Since(start)
		if i == 0 {
			found := false
			for _, root := range roots {
				for _, child := range root.kids {
					if child.key == "h-0999" {
						found = true
					}
				}
			}
			if !found {
				t.Fatal("search fixture did not match web-0999")
			}
		}
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p95 := durations[(len(durations)*95)/100-1]
	if p95 > 50*time.Millisecond {
		t.Fatalf("search P95 = %s, want <= 50ms", p95)
	}
}

func BenchmarkSearch1000Hosts(b *testing.B) {
	a := searchFixture(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = a.tree()
	}
}
