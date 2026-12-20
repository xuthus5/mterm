package app

import (
	"context"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

func appSessions(a *app) []model.SessionRecord {
	records, _, err := a.services.Sessions.Restore()
	if err != nil {
		return nil
	}
	return records
}

type testRunMarker struct {
	unclean bool
	cleaned int
}

func (m *testRunMarker) WasUnclean() (bool, error) { return m.unclean, nil }
func (m *testRunMarker) MarkRunning() error        { return nil }
func (m *testRunMarker) MarkClean() error          { m.cleaned++; return nil }

func TestPersistSessionsTracksActiveConnections(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{
		{key: "h1", title: "web-1", status: "connected"},
		{key: "h2", title: "db-1", status: "connecting"},
	})
	a.persistSessions()
	for _, record := range appSessions(a) {
		if !record.Active || record.Status != "disconnected" {
			t.Fatalf("active session record = %#v", record)
		}
	}

	a.tabs.Set([]tabItem{
		{key: "h1", title: "web-1", status: "disconnected"},
		{key: "h2", title: "db-1", status: "failed"},
	})
	a.persistSessions()
	for _, record := range appSessions(a) {
		if record.Active {
			t.Fatalf("inactive session was persisted as active: %#v", record)
		}
	}
}

func TestFinishSessionRunWritesInactiveStateAndCleansMarker(t *testing.T) {
	a := uiAppFixture(t)
	marker := &testRunMarker{}
	a.marker = marker
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}})
	a.finishSessionRun()

	records := appSessions(a)
	if len(records) != 1 || records[0].Active || records[0].Status != "disconnected" {
		t.Fatalf("clean-exit sessions = %#v", records)
	}
	if marker.cleaned != 1 {
		t.Fatalf("clean exit marker calls = %d, want 1", marker.cleaned)
	}
}

func TestRestoreSessionsQueuesActiveSessionsOnlyAfterUncleanExit(t *testing.T) {
	records := []model.SessionRecord{
		{ID: "h1", HostID: "h1", Title: "web-1", Active: true},
		{ID: "h2", HostID: "h2", Title: "db-1", Active: false},
	}

	a := uiAppFixture(t)
	a.uncleanPrevious = true
	a.restoreSessions(records, 1)
	if len(a.recovered) != 1 || a.recovered[0] != "h1" {
		t.Fatalf("recovered queue = %#v, want h1", a.recovered)
	}
	if got := a.tabState("h1").status; got != "disconnected" {
		t.Fatalf("restored status = %q, want disconnected until resume", got)
	}

	b := uiAppFixture(t)
	b.uncleanPrevious = false
	b.restoreSessions(records, 1)
	if len(b.recovered) != 0 {
		t.Fatalf("clean restart queued sessions: %#v", b.recovered)
	}
}

func TestResumeRecoveredSessionsStartsConnectionAttempt(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	host, _ := a.hostByKey("h1")
	host.Auth = model.AuthPassword
	if err := h.store.PutHost(host); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	dialed := make(chan struct{}, 1)
	h.ssh.DialFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHConn, error) {
		select {
		case dialed <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	t.Cleanup(func() { a.connections().CancelAttempt("h1") })
	a.setSecret("h1", "test-secret")
	a.uncleanPrevious = true
	a.restoreSessions([]model.SessionRecord{{ID: "h1", HostID: "h1", Title: "web-1", Active: true}}, 0)
	a.resumeRecoveredSessions()

	if !a.connections().Attempting("h1") {
		t.Fatal("recovered session did not start a connection attempt")
	}
	if got := a.tabState("h1"); got.status != "connecting" || got.err != "" {
		t.Fatalf("recovered state = %+v, want connecting without error", got)
	}
	deadline := time.Now().Add(time.Second)
	for {
		h.main.pump()
		select {
		case <-dialed:
			return
		default:
			if !time.Now().Before(deadline) {
				t.Fatal("connection attempt did not dial the recovered host")
			}
			time.Sleep(time.Millisecond)
		}
	}
}
