package app

import (
	"testing"

	"mterm/internal/domain/model"
)

func TestHostFormSavesAndReloadsPassword(t *testing.T) {
	a := uiAppFixture(t)
	h, ok := a.hostByKey("h1")
	if !ok {
		t.Fatal("fixture host h1 is missing")
	}
	a.openHostForm(&h)
	a.form.auth.Set(string(model.AuthPassword))
	a.form.password.Set("form-password")
	a.saveHostForm()
	if a.form.open.Peek() {
		t.Fatal("host form stayed open after saving")
	}
	if got := appCredential(a, "h1#password"); got != "form-password" {
		t.Fatalf("saved host credential = %q", got)
	}
	if got := a.getSecret("h1"); got != "form-password" {
		t.Fatalf("saved session credential = %q", got)
	}

	a.refreshStore()
	updated, _ := a.hostByKey("h1")
	a.openHostForm(&updated)
	if got := a.form.password.Peek(); got != "form-password" {
		t.Fatalf("host form did not reload saved password: %q", got)
	}
	a.form.password.Set("")
	a.saveHostForm()
	if got := appCredential(a, "h1#password"); got != "" {
		t.Fatalf("cleared password remained in store: %q", got)
	}
}

func TestSessionCredentialUsesPersistedPassword(t *testing.T) {
	a := uiAppFixture(t)
	if err := a.services.Credentials.Set("h1#password", "disk-password"); err != nil {
		t.Fatal(err)
	}
	if got := a.sessionCredential("h1", "h1", "", "#password"); got != "disk-password" {
		t.Fatalf("persisted password = %q", got)
	}
	if got := a.getSecret("h1"); got != "disk-password" {
		t.Fatalf("persisted password was not cached in memory: %q", got)
	}
	if err := a.services.Credentials.Set("h1#passphrase", "disk-passphrase"); err != nil {
		t.Fatal(err)
	}
	if got := a.sessionCredential("h1#pane.1", "h1", "#passphrase", "#passphrase"); got != "disk-passphrase" {
		t.Fatalf("persisted passphrase = %q", got)
	}
}

func TestPromptedPasswordIsPersistedForPasswordHosts(t *testing.T) {
	a := uiAppFixture(t)
	h, _ := a.hostByKey("h1")
	h.Auth = model.AuthPassword
	a.rememberPromptedPassword(h, "password", "deploy@127.0.0.1 的密码", "prompt-password")
	if got := appCredential(a, "h1#password"); got != "prompt-password" {
		t.Fatalf("prompted password was not persisted: %q", got)
	}

	h.ID = "h2"
	a.rememberPromptedPassword(h, "verification", "Verification code", "123456")
	if got := appCredential(a, "h2#password"); got != "" {
		t.Fatalf("non-password prompt was persisted: %q", got)
	}

	h.ID = "h3"
	h.Auth = model.AuthAgent
	a.rememberPromptedPassword(h, "password", "Password", "ignored")
	if got := appCredential(a, "h3#password"); got != "" {
		t.Fatalf("agent host prompt was persisted: %q", got)
	}
}
