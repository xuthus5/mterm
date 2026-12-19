package main

import (
	"errors"
	"testing"

	"mterm/internal/secretstore"
)

type duplicateCredentialStore struct {
	values map[string]string
}

func (s *duplicateCredentialStore) LookPath(string) (string, error) { return "secret-tool", nil }

func (s *duplicateCredentialStore) Command(args []string, stdin string) ([]byte, error) {
	if len(args) >= 2 && args[0] == "lookup" {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "account" {
				value, ok := s.values[args[i+1]]
				if !ok {
					return nil, errors.New("No such secret")
				}
				return []byte(value), nil
			}
		}
	}
	return nil, nil
}

func TestDuplicateTabInheritsSessionCredentials(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected", panes: []string{"h1"}}})
	a.secrets["h1"] = "session-password"
	a.secrets["h1#passphrase"] = "session-passphrase"

	id, ok := a.duplicateHostForTab("h1")
	if !ok {
		t.Fatal("duplicate did not create a transient host")
	}
	if id == "h1" {
		t.Fatal("duplicate reused the source session key")
	}
	if got := a.getSecret(id); got != "session-password" {
		t.Fatalf("duplicate password = %q, want inherited session password", got)
	}
	if got := a.getSecret(id + "#passphrase"); got != "session-passphrase" {
		t.Fatalf("duplicate passphrase = %q, want inherited session passphrase", got)
	}
}

func TestDuplicateSessionCredentialFallsBackToHostKeyring(t *testing.T) {
	a := uiAppFixture(t)
	keys := &duplicateCredentialStore{values: map[string]string{"h1#password": "keyring-password"}}
	a.keys = &secretstore.Store{LookPath: keys.LookPath, Command: keys.Command}
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected", panes: []string{"h1"}}})

	if got := a.sessionCredential("dup-test", "h1", "", "#password"); got != "keyring-password" {
		t.Fatalf("credential fallback = %q, want keyring password", got)
	}
	if got := a.getSecret("dup-test"); got != "keyring-password" {
		t.Fatalf("resolved credential was not cached = %q", got)
	}
}

func TestDuplicateTabKeepsSourceHostIdentity(t *testing.T) {
	a := uiAppFixture(t)
	id, ok := a.duplicateHostForTab("h1")
	if !ok {
		t.Fatal("duplicate did not create a transient host")
	}
	if id == "h1" {
		t.Fatal("duplicate reused the source session key")
	}
	host, ok := a.hostByKey(id)
	if !ok {
		t.Fatal("duplicate host is missing")
	}
	if host.ID != "h1" {
		t.Fatalf("duplicate host id = %q, want source host h1", host.ID)
	}
	if host.Addr != "127.0.0.1" || host.Port != 1 || host.User != "deploy" {
		t.Fatalf("duplicate host changed connection fields: %+v", host)
	}
	if _, ok := a.hostByKey("h1"); !ok {
		t.Fatal("source host disappeared")
	}
}
