package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"golang.org/x/crypto/ssh"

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
