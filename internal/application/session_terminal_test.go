package application

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"mterm/internal/domain/model"
)

type recordingTerminal struct {
	mu     sync.Mutex
	pasted []string
	focus  int
	sent   int
	alt    bool
}

func (t *recordingTerminal) Close() error           { return nil }
func (t *recordingTerminal) Done() <-chan struct{}  { ch := make(chan struct{}); close(ch); return ch }
func (t *recordingTerminal) ExitCode() int          { return 0 }
func (t *recordingTerminal) Dir() string            { return "" }
func (t *recordingTerminal) ClearScreen() bool      { return true }
func (t *recordingTerminal) Snapshot() []byte       { return nil }
func (t *recordingTerminal) Feed([]byte)            {}
func (t *recordingTerminal) Search(string)          {}
func (t *recordingTerminal) SearchNext()            {}
func (t *recordingTerminal) SearchPrevious()        {}
func (t *recordingTerminal) EndSearch()             {}
func (t *recordingTerminal) CursorRow() (int, bool) { return 0, t.alt }
func (t *recordingTerminal) Focus()                 { t.mu.Lock(); t.focus++; t.mu.Unlock() }
func (t *recordingTerminal) Send(data []byte)       { t.mu.Lock(); t.sent += len(data); t.mu.Unlock() }
func (t *recordingTerminal) Paste(text string) {
	t.mu.Lock()
	t.pasted = append(t.pasted, text)
	t.mu.Unlock()
}

func terminalTestManager(hostID, paneKey string, term Terminal, connected bool) *ConnectionManager {
	cm := &ConnectionManager{
		conns:      map[string]SSHConn{},
		transports: map[string]SSHTransport{},
		hostsByKey: map[string]model.Host{},
		terms:      map[string]Terminal{},
	}
	if hostID != "" {
		cm.hostsByKey[paneKey] = model.Host{ID: hostID, Name: "web-1"}
	}
	if connected {
		cm.transports[paneKey] = &sessionReadTransport{}
	}
	if term != nil {
		cm.terms[paneKey] = term
	}
	return cm
}

func requireTerminalReason(t *testing.T, err error, want string) {
	t.Helper()
	var terminalErr *SessionTerminalError
	if !errors.As(err, &terminalErr) || terminalErr.Reason != want {
		t.Fatalf("terminal error = %v, want reason %q", err, want)
	}
}

func TestSessionTerminalInsertLocalAndRemote(t *testing.T) {
	const command = "kubectl --context prod -n default exec -it web-1 -c web -- sh"

	localTerm := &recordingTerminal{}
	local := NewSessionTerminalService(terminalTestManager("", "local-pane", localTerm, false))
	if err := local.Insert(context.Background(), "", "local-pane", false, command); err != nil {
		t.Fatal(err)
	}
	if len(localTerm.pasted) != 1 || localTerm.pasted[0] != command || localTerm.focus != 1 || localTerm.sent != 0 {
		t.Fatalf("local paste=%v focus=%d sent=%d", localTerm.pasted, localTerm.focus, localTerm.sent)
	}

	remoteTerm := &recordingTerminal{}
	remote := NewSessionTerminalService(terminalTestManager("h1", "pane-1", remoteTerm, true))
	if err := remote.Insert(context.Background(), "h1", "pane-1", true, command); err != nil {
		t.Fatal(err)
	}
	if len(remoteTerm.pasted) != 1 || remoteTerm.pasted[0] != command || remoteTerm.focus != 1 || remoteTerm.sent != 0 {
		t.Fatalf("remote paste=%v focus=%d sent=%d", remoteTerm.pasted, remoteTerm.focus, remoteTerm.sent)
	}
}

func TestSessionTerminalInsertRejectsUnsafeText(t *testing.T) {
	term := &recordingTerminal{}
	service := NewSessionTerminalService(terminalTestManager("", "pane-1", term, false))
	for _, text := range []string{
		"", "kubectl get pods\n", "kubectl\rget pods", "kubectl\tget pods", "kubectl\x00get pods",
		"kubectl \u202e exec", strings.Repeat("x", MaxTerminalInsertBytes+1),
	} {
		err := service.Insert(context.Background(), "", "pane-1", false, text)
		requireTerminalReason(t, err, SessionTerminalReasonInvalidText)
	}
	if len(term.pasted) != 0 || term.focus != 0 || term.sent != 0 {
		t.Fatalf("invalid text reached terminal: paste=%v focus=%d sent=%d", term.pasted, term.focus, term.sent)
	}
}

func TestSessionTerminalInsertRejectsUnavailableMismatchAndBusy(t *testing.T) {
	service := NewSessionTerminalService(terminalTestManager("", "pane-1", nil, false))
	requireTerminalReason(t, service.Insert(context.Background(), "", "pane-1", false, "kubectl"), SessionTerminalReasonUnavailable)

	localOnRemote := NewSessionTerminalService(terminalTestManager("h1", "pane-1", &recordingTerminal{}, true))
	requireTerminalReason(t, localOnRemote.Insert(context.Background(), "", "pane-1", false, "kubectl"), SessionTerminalReasonSessionMismatch)
	requireTerminalReason(t, localOnRemote.Insert(context.Background(), "h2", "pane-1", true, "kubectl"), SessionTerminalReasonSessionMismatch)
	requireTerminalReason(t, localOnRemote.Insert(context.Background(), "", "pane-1", true, "kubectl"), SessionTerminalReasonSessionMismatch)

	disconnected := NewSessionTerminalService(terminalTestManager("h1", "pane-1", &recordingTerminal{}, false))
	requireTerminalReason(t, disconnected.Insert(context.Background(), "h1", "pane-1", true, "kubectl"), SessionTerminalReasonSessionDisconnected)

	busyTerm := &recordingTerminal{alt: true}
	busy := NewSessionTerminalService(terminalTestManager("", "pane-1", busyTerm, false))
	requireTerminalReason(t, busy.Insert(context.Background(), "", "pane-1", false, "kubectl"), SessionTerminalReasonBusy)
	if len(busyTerm.pasted) != 0 || busyTerm.focus != 0 {
		t.Fatalf("busy terminal received paste: %v focus=%d", busyTerm.pasted, busyTerm.focus)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := busy.Insert(ctx, "", "pane-1", false, "kubectl"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled insert error = %v", err)
	}
}
