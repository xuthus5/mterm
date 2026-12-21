package buildinfo

import (
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func TestResolveVersionAndChannel(t *testing.T) {
	cases := []struct {
		name       string
		explicit   string
		packaged   string
		want       string
		channel    string
		displayVer string
	}{
		{"default", "", "", "dev", ChannelDev, "dev"},
		{"packaged", "dev", "0.1.0", "0.1.0", ChannelStable, "v0.1.0"},
		{"explicit-wins", "1.2.3", "0.1.0", "1.2.3", ChannelStable, "v1.2.3"},
		{"nightly", "0.1.0-nightly.42", "", "0.1.0-nightly.42", ChannelNightly, "v0.1.0-nightly.42"},
		{"prerelease", "1.0.0-rc.1", "", "1.0.0-rc.1", ChannelPrerelease, "v1.0.0-rc.1"},
		{"v-prefix", "v2.0.0", "", "v2.0.0", ChannelStable, "v2.0.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := resolve(Input{Version: tc.explicit, PackagedVersion: tc.packaged}, nil)
			if info.Version != tc.want || info.Channel != tc.channel || info.DisplayVersion() != tc.displayVer {
				t.Fatalf("info = %+v, display=%q", info, info.DisplayVersion())
			}
		})
	}
}

func TestResolveFromDebugBuildInfo(t *testing.T) {
	bi := &debug.BuildInfo{
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abcdef1234567890abcdef1234567890abcdef12"},
			{Key: "vcs.time", Value: "2026-12-21T12:34:56Z"},
			{Key: "vcs.modified", Value: "true"},
		},
		Deps: []*debug.Module{{
			Path: "github.com/egoist/mygo", Version: "v1.0.0-beta.11",
		}},
	}
	info := resolve(Input{Version: "1.0.0", PackagedVersion: "0.1.0"}, bi)
	if info.Version != "1.0.0" || info.Channel != ChannelStable ||
		info.Commit != "abcdef1234567890abcdef1234567890abcdef12" || info.ShortCommit() != "abcdef1" ||
		info.BuildDate != "2026-12-21T12:34:56Z" || !info.Dirty || info.MyGoVersion != "v1.0.0-beta.11" {
		t.Fatalf("resolved info = %+v", info)
	}
	if info.GoVersion != runtime.Version() || info.Platform != runtime.GOOS || info.Arch != runtime.GOARCH {
		t.Fatalf("runtime info = %+v", info)
	}

	overridden := resolve(Input{
		Version: "2.0.0", Commit: "1234567890", BuildDate: "2026-01-02T03:04:05Z",
	}, bi)
	if overridden.Commit != "1234567890" || overridden.BuildDate != "2026-01-02T03:04:05Z" || !overridden.Dirty {
		t.Fatalf("overridden info = %+v", overridden)
	}
}

func TestDiagnosticsAndShortCommit(t *testing.T) {
	info := Info{
		Version: "0.1.0", Channel: ChannelNightly, Commit: "abcdef1234567890", Dirty: true,
		BuildDate: "2026-12-21T12:34:56Z", GoVersion: "go1.27.5", MyGoVersion: "v1.0.0-beta.11",
		Platform: "linux", Arch: "amd64",
	}
	text := info.Diagnostics("mterm")
	for _, want := range []string{
		"mterm 0.1.0 (nightly)", "commit: abcdef1-dirty", "build: 2026-12-21T12:34:56Z",
		"go: go1.27.5", "mygo: v1.0.0-beta.11", "platform: linux/amd64",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostics missing %q:\n%s", want, text)
		}
	}
	empty := Info{Version: "dev"}.Diagnostics("")
	if empty != "mterm dev (dev)" {
		t.Fatalf("minimal diagnostics = %q", empty)
	}
}
