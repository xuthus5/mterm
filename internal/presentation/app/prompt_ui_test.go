package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

func TestPasswordPromptIgnoresOutsideClickAndEscape(t *testing.T) {
	a := uiAppFixture(t)
	req := &promptRequest{kind: "password", title: uiT022, message: "deploy@127.0.0.1 的密码", result: make(chan promptResult, 1)}
	a.prompt.Set(req)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()

	tt.ClickAt(ui.Point{X: 12, Y: 12})
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.prompt.Peek() != req {
		t.Fatal("outside click or Escape dismissed the credential prompt")
	}

	a.promptVal.Set("secret-pass")
	if err := tt.Click(uiT284); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	select {
	case res := <-req.result:
		if !res.ok || res.text != "secret-pass" {
			t.Fatalf("prompt result = %+v", res)
		}
	case <-time.After(time.Second):
		t.Fatal("credential prompt did not submit")
	}
	if a.prompt.Peek() != nil {
		t.Fatal("credential prompt stayed open after confirmation")
	}
}

func TestRapidDoubleClickKeepsSingleAttemptAndPrompt(t *testing.T) {
	a, h := newHarnessApp(t)
	if err := h.store.PutHost(model.Host{ID: "h1", Name: "web-1", Addr: "127.0.0.1", Port: 1, User: "deploy", Auth: model.AuthPassword}); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	dialedPassword := make(chan string, 1)
	h.ssh.DialFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHConn, error) {
		select {
		case dialedPassword <- req.Password:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	t.Cleanup(func() {
		if c := a.connections(); c != nil {
			c.CloseAll()
		}
	})
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connecting", panes: []string{"h1"}}})
	a.startConnect("h1")
	deadline := time.Now().Add(time.Second)
	for {
		h.main.pump()
		if a.prompt.Peek() != nil || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	req := a.prompt.Peek()
	if req == nil {
		t.Fatal("connection attempt did not show the password prompt")
	}
	a.startConnect("h1")
	if !a.connections().Attempting("h1") {
		t.Fatal("rapid double click replaced or duplicated the in-flight connection attempt")
	}

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	tt.ClickAt(ui.Point{X: 12, Y: 12})
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.prompt.Peek() != req {
		t.Fatal("rapid double click overwrote the password prompt")
	}
	if got := a.tabState("h1").status; got != "connecting" {
		t.Fatalf("connection state = %q, want connecting", got)
	}

	a.promptVal.Set("test-password")
	if err := tt.Click(uiT284); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Second)
	for {
		h.main.pump()
		select {
		case password := <-dialedPassword:
			if password != "test-password" {
				t.Fatalf("dialed password = %q", password)
			}
			goto passwordDelivered
		default:
			if !time.Now().Before(deadline) {
				t.Fatal("password prompt did not deliver its result to the dial")
			}
			time.Sleep(time.Millisecond)
		}
	}
passwordDelivered:
	h.main.pump()
	if a.prompt.Peek() != nil {
		t.Fatal("password prompt remained after submission")
	}
}
