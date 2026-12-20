package tunnel

import (
	"testing"

	"mterm/internal/domain/model"
)

func TestNormalizeProfile(t *testing.T) {
	got, exposed, err := NormalizeProfile(model.TunnelProfile{
		Name: " web ", HostID: "h1", Protocol: "LOCAL", ListenHost: "[::1]", ListenPort: 8080,
		TargetHost: "db.internal", TargetPort: 5432,
	})
	if err != nil || exposed || got.Name != "web" || got.Protocol != ProtocolLocal || got.ListenHost != "::1" {
		t.Fatalf("NormalizeProfile = %+v, exposed=%v, err=%v", got, exposed, err)
	}
	socks, _, err := NormalizeProfile(model.TunnelProfile{
		Name: "proxy", HostID: "h1", Protocol: ProtocolSOCKS5, ListenHost: "0.0.0.0", ListenPort: 1080,
		TargetHost: "ignored", TargetPort: 1,
	})
	if err != nil || socks.TargetHost != "" || socks.TargetPort != 0 {
		t.Fatalf("socks profile = %+v, err=%v", socks, err)
	}
	if !IsExposed("0.0.0.0") || IsExposed("localhost") || IsExposed("[::1]") {
		t.Fatal("IsExposed returned an unexpected result")
	}
}

func TestNormalizeProfileRejectsInvalidValues(t *testing.T) {
	valid := model.TunnelProfile{Name: "x", HostID: "h1", Protocol: ProtocolLocal, ListenHost: "127.0.0.1", ListenPort: 8080, TargetHost: "db", TargetPort: 22}
	cases := []model.TunnelProfile{
		{Name: "", HostID: "h1", Protocol: ProtocolLocal, ListenPort: 8080, TargetHost: "db", TargetPort: 22},
		{Name: "x", HostID: "", Protocol: ProtocolLocal, ListenPort: 8080, TargetHost: "db", TargetPort: 22},
		{Name: "x", HostID: "h1", Protocol: "udp", ListenPort: 8080, TargetHost: "db", TargetPort: 22},
		{Name: "x", HostID: "h1", Protocol: ProtocolLocal, ListenHost: "127.0.0.1", ListenPort: 0, TargetHost: "db", TargetPort: 22},
		{Name: "x", HostID: "h1", Protocol: ProtocolLocal, ListenHost: "127.0.0.1", ListenPort: 8080, TargetHost: "", TargetPort: 22},
		{Name: "x", HostID: "h1", Protocol: ProtocolLocal, ListenHost: "127.0.0.1", ListenPort: 8080, TargetHost: "bad\nhost", TargetPort: 22},
	}
	for i, tc := range cases {
		if _, _, err := NormalizeProfile(tc); err == nil {
			t.Fatalf("case %d accepted invalid profile: %+v", i, tc)
		}
	}
	if _, _, err := NormalizeProfile(valid); err != nil {
		t.Fatal(err)
	}
}
