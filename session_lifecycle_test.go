package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mterm/internal/model"
)

func TestSessionRunMarkerLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), sessionRunMarkerName)
	unclean, err := sessionRunWasUnclean(path)
	if err != nil || unclean {
		t.Fatalf("fresh marker = %v, %v; want false, nil", unclean, err)
	}
	if err := markSessionRunning(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("marker mode = %o, want 600", got)
	}
	unclean, err = sessionRunWasUnclean(path)
	if err != nil || !unclean {
		t.Fatalf("existing marker = %v, %v; want true, nil", unclean, err)
	}
	if err := markSessionRunning(path); err != nil {
		t.Fatalf("rewrite running marker: %v", err)
	}
	if err := markSessionCleanExit(path); err != nil {
		t.Fatal(err)
	}
	if err := markSessionCleanExit(path); err != nil {
		t.Fatalf("clean exit is not idempotent: %v", err)
	}
	unclean, err = sessionRunWasUnclean(path)
	if err != nil || unclean {
		t.Fatalf("cleaned marker = %v, %v; want false, nil", unclean, err)
	}
}

func TestPersistSessionsTracksActiveConnections(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{
		{key: "h1", title: "web-1", status: "connected"},
		{key: "h2", title: "db-1", status: "connecting"},
	})
	a.persistSessions()
	for _, record := range a.store.Sessions() {
		if !record.Active || record.Status != "disconnected" {
			t.Fatalf("active session record = %#v", record)
		}
	}

	a.tabs.Set([]tabItem{
		{key: "h1", title: "web-1", status: "disconnected"},
		{key: "h2", title: "db-1", status: "failed"},
	})
	a.persistSessions()
	for _, record := range a.store.Sessions() {
		if record.Active {
			t.Fatalf("inactive session was persisted as active: %#v", record)
		}
	}
}

func TestFinishSessionRunWritesInactiveStateAndCleansMarker(t *testing.T) {
	a := uiAppFixture(t)
	marker := filepath.Join(t.TempDir(), sessionRunMarkerName)
	if err := markSessionRunning(marker); err != nil {
		t.Fatal(err)
	}
	a.sessionMarker = marker
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}})
	a.finishSessionRun()

	records := a.store.Sessions()
	if len(records) != 1 || records[0].Active || records[0].Status != "disconnected" {
		t.Fatalf("clean-exit sessions = %#v", records)
	}
	unclean, err := sessionRunWasUnclean(marker)
	if err != nil || unclean {
		t.Fatalf("clean exit left unclean marker: %v, %v", unclean, err)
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
	a := uiAppFixture(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn, 1)
	release := make(chan struct{})
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		accepted <- conn
		<-release
		_ = conn.Close()
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		close(release)
		select {
		case conn := <-accepted:
			_ = conn.Close()
		default:
		}
		a.cancelAttempt("h1")
	})

	hosts := a.hosts.Peek()
	for i := range hosts {
		if hosts[i].ID == "h1" {
			hosts[i].Addr = "127.0.0.1"
			hosts[i].Port = listener.Addr().(*net.TCPAddr).Port
			hosts[i].Auth = model.AuthPassword
		}
	}
	a.hosts.Set(hosts)
	a.setSecret("h1", "test-secret")
	a.uncleanPrevious = true
	a.restoreSessions([]model.SessionRecord{{ID: "h1", HostID: "h1", Title: "web-1", Active: true}}, 0)
	a.resumeRecoveredSessions()

	a.mu.Lock()
	attempt := a.attempts["h1"]
	a.mu.Unlock()
	if attempt == nil {
		t.Fatal("recovered session did not start a connection attempt")
	}
	if got := a.tabState("h1"); got.status != "connecting" || got.err != "" {
		t.Fatalf("recovered state = %+v, want connecting without error", got)
	}
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatal("connection attempt did not dial the recovered host")
	}
}
