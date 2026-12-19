# mterm Regression Matrix

Run the focused checks below from the repository root. The full gate is
reproduced by `sh scripts/ci-local.sh`: module tidiness, formatting, vet,
unit tests, race, build, `go tool mygo build -platform linux/amd64`, release
manifest generation, and SHA256 verification.

| Area | EARS | Command | Evidence |
|---|---|---|---|
| Search | SEARCH-* | `go test -run 'TestSearch1000HostsP95Under50ms|TestKeyboardOnlySearchTabsAndNewSession' .` | prefix search P95 and keyboard search |
| Connection state | CONN-* | `go test -run 'TestDial|TestProxyJump|TestOpenSSHEndToEnd' ./internal/sshx` | password/key/agent, timeout, jump chain, real sshd |
| Persistence | STORE-* | `go test ./internal/store` | atomic write, migration, backup, CSV/JSON |
| Settings | SET-* | `go test -run 'TestOptions|TestShortcut|TestSaveSettings|TestSettingsJSON' ./...` | safe defaults, shortcut recording and conflict fallback |
| File transfer | SFTP-013..019 | `go test -run 'TestFileTransfer|TestLazyTaskRemote|TestTransferRemotePool|TestIsRemoteLogicalError|TestTransferSettings|TestSettingsTransfer' . && go test -run 'TestPipeline|TestGlobalLimiter|TestNoProgress|TestCompatibility|TestUploadResume|TestDownloadResume|TestCanceledUpload|TestStrictPersistence|TestStaleTemporary|TestLimiterCapacity' ./internal/transfer` | no fixed total timeout, bounded pipeline/global budget, resume/retention, persistence/compatibility, connection pool and transfer settings page |
| Tabs | TAB-* | `go test -run 'TestSelectTab|TestMaxOpenTabs|TestRestoreSessions|TestSessionRunMarker|TestPersistSessionsTracks|TestFinishSessionRun|TestResumeRecovered|TestSixtyFour|TestSplit|TestClosingSplit|TestPaneReconnect|TestTwoShells' ./...` | switch latency, 64-tab cap, clean and unclean restart restore, split panes, independent reconnect and cleanup |
| Local shell | LOCAL-001/002 | `go test -run 'TestLocalShell' .` | toolbar opens native terminal tabs directly without dialogs, independent PTY instances, real `$SHELL` input/output, close cleanup |
| Certificate auth | CRED-010 | `go test -run 'TestDialCertificate|TestCertificateFor|TestHostFormRejectsUnreadableExplicitCertificate' ./...` | CA-signed user certificate, expired/mismatched cert rejection, OpenSSH convention path |
| Terminal input | TERM-004/013 | `go test -run 'TestKeyboard|TestMouse|TestTerminalIME|TestTerminalRightClick|TestTenMiBurst' ./...` | Ctrl/Alt/paste, IME, program mouse, burst output |
| History | HIST-001 | `go test -run 'TestCommandCapture|TestSensitiveAndBoundedHistory' ./...` | submitted-command capture and secret filtering |
| Recovery | RECOV-001/005 | `go test -run 'TestTransientDisconnect|TestRestoreSessions|TestSessionRunMarker|TestPersistSessionsTracks|TestFinishSessionRun|TestResumeRecovered|TestSixtyFour' .` | buffer retained during reconnect, clean and unclean restart recovery, resource bounds |
| Idle CPU | PERF-005 | `MTERM_IDLE_CPU_DURATION=5m go test -run TestKeepaliveIdleConnectionUsesNegligibleCPU -v ./internal/sshx` | CPU time bounded over a five-minute idle keepalive window |
| Accessibility | A11Y-001/002/004 | `go test -run 'TestKeyboardOnly|TestFocusRing|TestReduceMotion' .` | keyboard only, focus pixels, motion policy |
| List layout | UI-LIST-* | `go test -run 'TestList|TestFilePanelListScrollsHorizontallyWithoutOverlap|TestSidebarLongSessionNameStaysWithinSidebar|TestHistoryLongCommandStaysWithinRow|TestSessionManagementColumnsDoNotOverlap|TestTrustedHostsLongHostDoesNotOverlapSessionColumn' .` | unified clipping helpers, no column overlap, horizontal file-panel scroll, header/cell alignment |
| UI copy | I18N-001 | `go test -run TestUICopyIsCentralized .` | AST scan rejects Chinese literals outside `ui_text.go` |
| Startup library | BUILD-006 | `go test -run 'TestTerminalLoadRejectsWrongABILibrary|TestTerminalUnavailableMessageHasRebuildHint' .` | wrong-ABI load failure and rebuild hint |
| Serial library (UI deferred) | SERIAL-001/002 (n/a in UI scope) | `go test -run 'TestOpenLinux' -v ./internal/serial` | raw termios, 8N1, read/write, TIOCEXCL and lock release in the retained internal library |
| Screenshots | TEST-007 | `go test -run TestCaptureLayoutBaselines -update-baselines .` | PNG baselines in `docs/baselines/` |
| Cross-platform build | BUILD-004/009 | `for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64; do GOOS=${target%/*} GOARCH=${target#*/} go build ./...; done` | local compile smoke for six targets; GitHub Actions `ci.yml` builds native packages/artifacts on ubuntu-24.04, ubuntu-24.04-arm, windows-latest, macos-15 and macos-15-intel; `release.yml` publishes on `v*` tags |
| Release | BUILD-008 | `sh scripts/release-manifest.sh dist/linux-amd64` | SHA256SUMS and release-manifest.json |
