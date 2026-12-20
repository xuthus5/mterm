package app

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func TestSelectTabP95Under50msWithTwentyTabs(t *testing.T) {
	a := newApp()
	hosts := make([]model.Host, 20)
	tabs := make([]tabItem, 20)
	for i := range hosts {
		hosts[i] = model.Host{ID: fmt.Sprintf("h-%02d", i), Name: fmt.Sprintf("web-%02d", i)}
		tabs[i] = tabItem{key: hosts[i].ID, title: hosts[i].Name}
	}
	a.hosts.Set(hosts)
	a.tabs.Set(tabs)
	a.tabIdx.Set(0)
	const samples = 200
	durations := make([]time.Duration, samples)
	for i := 0; i < samples; i++ {
		start := time.Now()
		a.selectTab(i % len(tabs))
		durations[i] = time.Since(start)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p95 := durations[(samples*95)/100-1]
	if p95 > 50*time.Millisecond {
		t.Fatalf("tab switch P95 = %s, want <= 50ms", p95)
	}
	if a.tabIdx.Peek() != (samples-1)%len(tabs) {
		t.Fatalf("active tab = %d", a.tabIdx.Peek())
	}
}

func TestStartupBudgetFromProcessStart(t *testing.T) {
	raw := os.Getenv("MTERM_STARTUP_MS")
	if raw == "" {
		t.Skip("set MTERM_STARTUP_MS from the launcher to verify the 3000 ms budget")
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms < 0 {
		t.Fatalf("MTERM_STARTUP_MS = %q", raw)
	}
	if ms > 3000 {
		t.Fatalf("cold startup = %dms, want <= 3000ms", ms)
	}
}

func TestWarmStartupBudget(t *testing.T) {
	start := time.Now()
	_ = newApp()
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("warm app construction = %s, want <= 1500ms", d)
	}
}

func BenchmarkSelectTab20Tabs(b *testing.B) {
	a := newApp()
	tabs := make([]tabItem, 20)
	for i := range tabs {
		tabs[i] = tabItem{key: fmt.Sprintf("h-%02d", i), title: fmt.Sprintf("web-%02d", i)}
	}
	a.tabs.Set(tabs)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.selectTab(i % len(tabs))
	}
}

func TestMaxOpenTabsRejectsSixtyFifth(t *testing.T) {
	a := newApp()
	tabs := make([]tabItem, maxOpenTabs)
	hosts := make([]model.Host, maxOpenTabs+1)
	for i := range tabs {
		tabs[i] = tabItem{key: fmt.Sprintf("h-%02d", i), title: fmt.Sprintf("web-%02d", i)}
		hosts[i] = model.Host{ID: tabs[i].key, Name: tabs[i].title}
	}
	hosts[maxOpenTabs] = model.Host{ID: "overflow", Name: "overflow"}
	a.tabs.Set(tabs)
	a.hosts.Set(hosts)
	called := false
	ui.NewTester(func() {
		if !called {
			called = true
			a.openHost("overflow")
		}
	}, 320, 200)
	if got := len(a.tabs.Peek()); got != maxOpenTabs {
		t.Fatalf("tabs = %d, want capped at %d", got, maxOpenTabs)
	}
	for _, tab := range a.tabs.Peek() {
		if tab.key == "overflow" {
			t.Fatal("tab over the limit was opened")
		}
	}
}
