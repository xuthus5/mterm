package main

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestGlobalTopbarIconsShareHorizontalCenterline(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "disconnected"}})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	labels := []string{
		uiT246, uiT085, uiT329, uiT241, uiT239, uiT067,
	}
	assertIconsShareHorizontalCenterline(t, tt, labels)
}

func TestSessionToolbarIconsShareHorizontalCenterline(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "disconnected"}})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	labels := []string{
		uiT124, uiT314, uiT264, uiT115, uiT112, uiT221, uiT307, uiT104, uiT237,
	}
	assertIconsShareHorizontalCenterline(t, tt, labels)
}

func assertIconsShareHorizontalCenterline(t *testing.T, tt *ui.Tester, labels []string) {
	t.Helper()
	centerY := float32(0)
	for _, label := range labels {
		bounds, ok := topToolbarBounds(tt, label)
		if !ok {
			t.Fatalf("right top toolbar is missing %q", label)
		}
		center := bounds.Y + bounds.H/2
		if centerY == 0 {
			centerY = center
			continue
		}
		if math.Abs(float64(center-centerY)) > 0.01 {
			t.Fatalf("%q center Y = %.2f, want %.2f", label, center, centerY)
		}
	}
}

func TestSessionToolbarFollowsActiveSession(t *testing.T) {
	a := uiAppFixture(t)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	if _, ok := tt.Find("deploy@127.0.0.1:1"); !ok {
		t.Fatal("session toolbar is missing the first session connection label")
	}
	if _, ok := tt.Find("deploy@127.0.0.2:1"); ok {
		t.Fatal("session toolbar shows an inactive session label")
	}
	for _, label := range []string{uiT124, uiT112, uiT221, uiT307, uiT104} {
		bounds, ok := topToolbarBounds(tt, label)
		if !ok {
			t.Fatalf("session toolbar is missing %q", label)
		}
		if bounds.Y < 38 {
			t.Fatalf("session action %q is still in the global top bar at Y=%.2f", label, bounds.Y)
		}
	}

	a.tabIdx.Set(1)
	tt.Frame()
	if _, ok := tt.Find("deploy@127.0.0.2:1"); !ok {
		t.Fatal("session toolbar did not switch to the active tab connection label")
	}
	if _, ok := tt.Find("deploy@127.0.0.1:1"); ok {
		t.Fatal("session toolbar still shows the previous session label")
	}

	a.nav.Set(0)
	tt.Frame()
	if _, ok := topToolbarBounds(tt, uiT124); ok {
		t.Fatal("overview page still renders the terminal session toolbar")
	}

	a.nav.Set(1)
	a.tabs.Set(nil)
	tt.Frame()
	if _, ok := topToolbarBounds(tt, uiT124); ok {
		t.Fatal("empty terminal workspace still renders the session toolbar")
	}
}

func topToolbarBounds(tt *ui.Tester, label string) (ui.Rect, bool) {
	for _, node := range tt.AccessAll() {
		if node.Name == label && node.Bounds.X >= 760 {
			return node.Bounds, true
		}
	}
	return ui.Rect{}, false
}
