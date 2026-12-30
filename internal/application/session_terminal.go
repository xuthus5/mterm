package application

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxTerminalInsertBytes = 1024

const (
	SessionTerminalReasonUnavailable         = "terminal_unavailable"
	SessionTerminalReasonBusy                = "terminal_busy"
	SessionTerminalReasonSessionMismatch     = "session_mismatch"
	SessionTerminalReasonSessionDisconnected = "session_disconnected"
	SessionTerminalReasonInvalidText         = "invalid_text"
)

// SessionTerminalError describes a rejected terminal insertion without
// exposing terminal contents or command bodies.
type SessionTerminalError struct {
	Reason  string
	Message string
}

func (e *SessionTerminalError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return "terminal insertion failed"
}

// SessionTerminalPort inserts user-reviewed command text into the terminal
// bound to an interactive session. It never submits input or reads terminal
// contents.
type SessionTerminalPort interface {
	Insert(ctx context.Context, hostID, paneKey string, remote bool, text string) error
}

// SessionTerminalService validates session binding and inserts bracketed
// paste text into the live terminal belonging to the pane.
type SessionTerminalService struct {
	connections *ConnectionManager
}

func NewSessionTerminalService(connections *ConnectionManager) *SessionTerminalService {
	return &SessionTerminalService{connections: connections}
}

// ValidateTerminalInsertText rejects empty, oversized, invalid UTF-8 and
// non-printable text. A command must never contain a newline or control
// sequence that could execute or alter terminal state on paste.
func ValidateTerminalInsertText(text string) error {
	if text == "" {
		return &SessionTerminalError{Reason: SessionTerminalReasonInvalidText, Message: "terminal command text is empty"}
	}
	if len(text) > MaxTerminalInsertBytes {
		return &SessionTerminalError{Reason: SessionTerminalReasonInvalidText, Message: "terminal command text exceeds 1024 bytes"}
	}
	if !utf8.ValidString(text) {
		return &SessionTerminalError{Reason: SessionTerminalReasonInvalidText, Message: "terminal command text is not valid UTF-8"}
	}
	for _, r := range text {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return &SessionTerminalError{Reason: SessionTerminalReasonInvalidText, Message: "terminal command text contains control characters"}
		}
	}
	return nil
}

func (s *SessionTerminalService) Insert(ctx context.Context, hostID, paneKey string, remote bool, text string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err := ValidateTerminalInsertText(text); err != nil {
		return err
	}
	hostID = strings.TrimSpace(hostID)
	paneKey = strings.TrimSpace(paneKey)
	if s == nil || s.connections == nil || paneKey == "" || len(paneKey) > 256 || strings.ContainsFunc(paneKey, unicode.IsControl) {
		return &SessionTerminalError{Reason: SessionTerminalReasonUnavailable, Message: "terminal session is unavailable"}
	}
	term := s.connections.Terminal(paneKey)
	if term == nil {
		return &SessionTerminalError{Reason: SessionTerminalReasonUnavailable, Message: "the session terminal is not open"}
	}
	host, hasHost := s.connections.HostForKey(paneKey)
	if remote {
		if hostID == "" || !hasHost || host.ID == "" || host.ID != hostID {
			return &SessionTerminalError{Reason: SessionTerminalReasonSessionMismatch, Message: "the terminal does not belong to the target SSH session"}
		}
		if s.connections.Transport(paneKey) == nil {
			return &SessionTerminalError{Reason: SessionTerminalReasonSessionDisconnected, Message: "the SSH session is disconnected"}
		}
	} else if hasHost && host.ID != "" {
		return &SessionTerminalError{Reason: SessionTerminalReasonSessionMismatch, Message: "a local session cannot target a remote SSH terminal"}
	}
	if probe, ok := term.(interface{ CursorRow() (int, bool) }); ok {
		if _, alt := probe.CursorRow(); alt {
			return &SessionTerminalError{Reason: SessionTerminalReasonBusy, Message: "the terminal is running a full-screen program; return to the shell first"}
		}
	}
	term.Paste(text)
	term.Focus()
	return nil
}
