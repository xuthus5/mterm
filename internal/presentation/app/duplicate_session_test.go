package app

import "testing"

func TestDuplicateTabInheritsSessionCredentials(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected", panes: []string{"h1"}}})
	a.services.Credentials.MemorySet("h1", "session-password")
	a.services.Credentials.MemorySet("h1#passphrase", "session-passphrase")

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
	a, h := uiAppHarnessFixture(t)
	h.keyring.Values["mterm/h1#password"] = "keyring-password"
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected", panes: []string{"h1"}}})

	if got := a.sessionCredential("dup-test", "h1", "", "#password"); got != "keyring-password" {
		t.Fatalf("credential fallback = %q, want keyring password", got)
	}
	if got := a.getSecret("dup-test"); got != "keyring-password" {
		t.Fatalf("resolved credential was not cached = %q", got)
	}
	if got := appCredential(a, "h1#password"); got != "keyring-password" {
		t.Fatalf("keyring credential was not migrated to local store: %q", got)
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
