package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

func TestHostKeyRequestsAreIsolatedPerTab(t *testing.T) {
	a := newApp()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	key := model.HostKeyMaterial{Type: publicKey.Type(), Fingerprint: ssh.FingerprintSHA256(publicKey), Raw: publicKey.Marshal()}
	first := &hostKeyRequest{host: "a:22", key: key, tabKey: "tab-a", result: make(chan bool, 1)}
	second := &hostKeyRequest{host: "b:22", key: key, tabKey: "tab-b", result: make(chan bool, 1)}
	a.hostKeys[first.tabKey] = first
	a.hostKeys[second.tabKey] = second

	a.answerHostKey(first, true)
	select {
	case got := <-first.result:
		if !got {
			t.Fatal("first request answer = false")
		}
	default:
		t.Fatal("first request was not answered")
	}
	if a.pendingHostKey("tab-a") != nil {
		t.Fatal("first pending request was not cleared")
	}
	if a.pendingHostKey("tab-b") != second {
		t.Fatal("answering one tab cleared the other tab's request")
	}
	select {
	case <-second.result:
		t.Fatal("second tab received the first tab's answer")
	default:
	}
	a.answerHostKey(second, false)
	if got := <-second.result; got {
		t.Fatal("second request answer = true")
	}
}

func testHostKeyPair(t *testing.T) model.HostKeyMaterial {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return model.HostKeyMaterial{Type: publicKey.Type(), Fingerprint: ssh.FingerprintSHA256(publicKey), Raw: publicKey.Marshal()}
}

func TestChangedHostKeyDialogShowsOldAndNewFingerprints(t *testing.T) {
	a := newApp()
	old := model.TrustedHostEntry{Host: "127.0.0.1:2222", Type: "ssh-ed25519", Fingerprint: "SHA256:old-fingerprint"}
	current := testHostKeyPair(t)
	req := &hostKeyRequest{
		host: "127.0.0.1:2222", key: current, tabKey: "h1", status: model.HostKeyChanged,
		known: []model.TrustedHostEntry{old}, result: make(chan bool, 1),
	}
	a.hostKeys[req.tabKey] = req
	a.hkPrompt.Set(req)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	for _, want := range []string{
		uiT1158, uiT1159, req.host, uiT1160, old.Type + "  " + old.Fingerprint,
		uiT1161, current.Type + "  " + current.Fingerprint, uiT098, uiT1163,
	} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("changed host-key dialog is missing %q", want)
		}
	}
	if _, ok := tt.Find(uiT285); ok {
		t.Fatal("changed host-key dialog used the first-use title")
	}
	if err := tt.Click(uiT1163); err != nil {
		t.Fatalf("click update host key: %v", err)
	}
	select {
	case got := <-req.result:
		if !got {
			t.Fatal("update host key returned false")
		}
	default:
		t.Fatal("update host key did not submit an answer")
	}
	if a.hkPrompt.Peek() != nil {
		t.Fatal("host-key dialog stayed open after confirmation")
	}
}

func TestChangedHostKeyDialogCancelAndEscape(t *testing.T) {
	a := newApp()
	first := &hostKeyRequest{
		host: "host-a:22", key: testHostKeyPair(t), tabKey: "a", status: model.HostKeyChanged,
		result: make(chan bool, 1),
	}
	a.hostKeys[first.tabKey] = first
	a.hkPrompt.Set(first)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	if err := tt.Click(uiT098); err != nil {
		t.Fatalf("click cancel changed host key: %v", err)
	}
	if got := <-first.result; got {
		t.Fatal("cancel changed host key returned true")
	}
	if a.hkPrompt.Peek() != nil {
		t.Fatal("cancel left changed host-key dialog open")
	}

	second := &hostKeyRequest{
		host: "host-b:22", key: testHostKeyPair(t), tabKey: "b", status: model.HostKeyChanged,
		result: make(chan bool, 1),
	}
	a.hostKeys[second.tabKey] = second
	a.hkPrompt.Set(second)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	select {
	case got := <-second.result:
		if got {
			t.Fatal("escape changed host key returned true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("escape did not answer the host-key dialog")
	}
	if a.hkPrompt.Peek() != nil {
		t.Fatal("escape left changed host-key dialog open")
	}
}

func TestHostKeyPromptsAreQueuedAcrossSessions(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	first := make(chan bool, 1)
	go func() {
		ok, _ := a.ConfirmHostKey(context.Background(), application.HostKeyPrompt{
			SessionKey: "s1", Host: "host-a:22", Type: "ssh-ed25519", Fingerprint: "SHA256:a",
			Status: model.HostKeyChanged,
		})
		first <- ok
	}()
	waitForApp(t, h, func() bool { return a.hkPrompt.Peek() != nil })
	shown := a.hkPrompt.Peek()
	if shown == nil || shown.host != "host-a:22" {
		t.Fatalf("first host-key prompt = %+v", shown)
	}

	second := make(chan bool, 1)
	go func() {
		ok, _ := a.ConfirmHostKey(context.Background(), application.HostKeyPrompt{
			SessionKey: "s2", Host: "host-b:22", Type: "ssh-ed25519", Fingerprint: "SHA256:b",
			Status: model.HostKeyUnknown,
		})
		second <- ok
	}()
	waitForApp(t, h, func() bool { return a.pendingHostKey("s2") != nil })
	if a.hkPrompt.Peek() != shown {
		t.Fatal("second prompt replaced the visible prompt")
	}
	a.answerHostKey(shown, true)
	firstOK := false
	waitForApp(t, h, func() bool {
		select {
		case firstOK = <-first:
			return true
		default:
			return false
		}
	})
	if !firstOK {
		t.Fatal("first queued prompt was not accepted")
	}
	waitForApp(t, h, func() bool {
		next := a.hkPrompt.Peek()
		return next != nil && next != shown
	})
	next := a.hkPrompt.Peek()
	if next == nil || next.host != "host-b:22" {
		t.Fatalf("second queued prompt = %+v", next)
	}
	a.answerHostKey(next, false)
	secondOK := true
	waitForApp(t, h, func() bool {
		select {
		case secondOK = <-second:
			return true
		default:
			return false
		}
	})
	if secondOK {
		t.Fatal("second queued prompt was accepted unexpectedly")
	}
}
