package sshconfig

import "testing"

func TestParseSupportedOptionsAndDiagnostics(t *testing.T) {
	cfg := []byte(`
Host prod web
  HostName 10.0.0.10
  User deploy
  Port 2222
  IdentityFile "~/.ssh/id_prod"
  CertificateFile "~/.ssh/id_prod-cert.pub"
  ProxyJump bastion

Host wildcard-*
  HostName ignored

Match host foo
  User bar
`)
	got, diags := Parse(cfg, "fallback")
	if len(got) != 2 {
		t.Fatalf("hosts = %#v", got)
	}
	if got[0].ProxyJump != "bastion" || got[0].KeyPath != "~/.ssh/id_prod" || got[0].CertPath != "~/.ssh/id_prod-cert.pub" || got[0].Port != 2222 {
		t.Fatalf("first host = %#v", got[0])
	}
	if len(diags) < 2 {
		t.Fatalf("diagnostics = %#v", diags)
	}
}

func TestQuickConnect(t *testing.T) {
	for _, tc := range []struct {
		in, user, addr string
		port           int
	}{
		{"root@example.com:2200", "root", "example.com", 2200},
		{"example.com", "me", "example.com", 22},
		{"[::1]:2222", "me", "::1", 2222},
	} {
		h, err := QuickConnect(tc.in, "me")
		if err != nil || h.User != tc.user || h.Addr != tc.addr || h.Port != tc.port {
			t.Fatalf("QuickConnect(%q) = %#v, %v", tc.in, h, err)
		}
	}
	if _, err := QuickConnect("bad\nhost", "me"); err == nil {
		t.Fatal("control character accepted")
	}
}
