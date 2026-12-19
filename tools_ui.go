package main

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/localshell"
	"mterm/internal/model"
	"mterm/internal/pane"
	"mterm/internal/terminalx"
	"mterm/internal/tunnel"
)

func (a *app) openTunnel() {
	_, key, ok := a.currentPane()
	if !ok {
		ui.Current().Toast(uiT338)
		return
	}
	if a.conns[key] == nil || a.conns[key].Client() == nil {
		ui.Current().Toast(uiT179)
		return
	}
	a.toolsTab = key
	if a.tunnelMgr[key] == nil {
		a.tunnelMgr[key] = tunnel.NewManager(a.conns[key].Client(), nil)
	}
	a.tunnelMsg.Set("")
	a.toolsKind.Set("tunnel")
	a.toolsOpen.Set(true)
}

func parseHostPort(v, defPort string) (string, int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", 0, fmt.Errorf(uiT117)
	}
	host, portText, err := net.SplitHostPort(v)
	if err != nil {
		host = v
		portText = defPort
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf(uiT305)
	}
	return host, port, nil
}

func (a *app) startTunnel() {
	tab := a.toolsTab
	conn := a.conns[tab]
	if conn == nil || conn.Client() == nil {
		a.tunnelMsg.Set(uiT176)
		return
	}
	lh, lp, err := parseHostPort(a.tunnelListen.Peek(), "8080")
	if err != nil {
		a.tunnelMsg.Set(uiT280 + err.Error())
		return
	}
	proto := tunnel.Local
	switch a.tunnelProto.Peek() {
	case "remote":
		proto = tunnel.Remote
	case "socks5":
		proto = tunnel.SOCKS5
	}
	cfg := tunnel.Config{ID: fmt.Sprintf("t-%s-%d", tab, time.Now().UnixNano()), Protocol: proto, ListenHost: lh, ListenPort: lp}
	if proto != tunnel.SOCKS5 {
		th, tp, err := parseHostPort(a.tunnelTarget.Peek(), "80")
		if err != nil {
			a.tunnelMsg.Set(uiT283 + err.Error())
			return
		}
		cfg.TargetHost, cfg.TargetPort = th, tp
	}
	cfg.ConfirmExposed = a.tunnelConfirm.Peek()
	mgr := a.tunnelMgr[tab]
	if mgr == nil {
		mgr = tunnel.NewManager(conn.Client(), nil)
		a.tunnelMgr[tab] = mgr
	}
	t, err := mgr.Start(context.Background(), cfg)
	if err != nil {
		a.tunnelMsg.Set(err.Error())
		a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
		return
	}
	_ = t
	a.tunnelMsg.Set(uiT394)
	a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
}

func (a *app) stopTunnel() {
	tab := a.toolsTab
	if mgr := a.tunnelMgr[tab]; mgr != nil {
		_ = mgr.Close()
		delete(a.tunnelMgr, tab)
	}
	a.tunnelMsg.Set(uiT393)
	a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
}

func (a *app) stopTunnelsFor(key string) {
	if mgr := a.tunnelMgr[key]; mgr != nil {
		_ = mgr.Close()
		delete(a.tunnelMgr, key)
	}
	a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
}

func (a *app) tunnelSnapshots() []tunnel.Snapshot {
	mgr := a.tunnelMgr[a.toolsTab]
	if mgr == nil {
		return nil
	}
	return mgr.Snapshots()
}

func (a *app) tunnelPanel() {
	ui.Dynamic(func() {
		a.tunnelVersion.Get()
		ui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Select(a.tunnelProto, []string{"local", "remote", "socks5"}).Style(s.Width(100), s.Height(28))
				ui.TextInput(a.tunnelListen).Placeholder("127.0.0.1:8080").Style(s.Grow(1), s.Height(28), s.FontSize(11))
				ui.TextInput(a.tunnelTarget).Placeholder("127.0.0.1:80").Style(s.Grow(1), s.Height(28), s.FontSize(11))
			})
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Switch(a.tunnelConfirm, uiT057)
				ui.Spacer()
				a.outlineButton(uiT108, a.startTunnel)
				a.outlineButton(uiT062, a.stopTunnel)
			})
			if m := a.tunnelMsg.Get(); m != "" {
				ui.Text(m).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
			}
			for _, sn := range a.tunnelSnapshots() {
				sn := sn
				ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(6, 8),
					s.Radius(5), s.Background(s.Palette.Surface),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
					ui.Badge(string(sn.Protocol)).Style(s.Of(s.FontSize(9), s.Padding(1, 5), s.NoShrink(true)))
					bind := sn.Listen + " → " + sn.Target
					ui.Text(bind).Style(listGrowCellStyle(1, 0, mono, s.FontSize(10), s.TextColor(s.Palette.Text))).Tooltip(bind)
					ui.Text(fmt.Sprintf(uiT009, sn.Conns)).Style(listCellStyle(s.FontSize(9),
						s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
					color := s.Palette.Success
					if sn.State == tunnel.StateError {
						color = s.Palette.Danger
					}
					ui.Text(string(sn.State)).Style(listCellStyle(s.FontSize(9), s.TextColor(color), s.NoShrink(true)))
					if sn.Error != "" {
						ui.Text(sn.Error).Style(listGrowCellStyle(1, 0, s.FontSize(9),
							s.TextColor(s.Palette.Danger))).Tooltip(sn.Error)
					}
				})
			}
		})
	})
}

func (a *app) startLocalShell(key string) {
	if a.terms[key] != nil {
		return
	}
	tabKey, _ := pane.Parse(key)
	if tab, ok := a.tabByKey(tabKey); !ok || !tab.local {
		return
	}
	settings := a.settings()
	shellPath := localshell.DefaultShell()
	var term *terminal.Terminal
	var err error
	term, err = terminal.New(terminalx.Options(terminalx.Policy{
		Settings:      settings,
		Theme:         a.terminalTheme(),
		Font:          terminal.Font{Family: settings.FontFamily, Size: settings.FontSize},
		Command:       []string{shellPath},
		NoExitMessage: true,
		OnTitle: func(title string) {
			a.terminalTitleChanged(key, title)
		},
		OnPwd: func(dir string) {
			a.terminalDirectoryChanged(key, dir)
		},
		OnExit: func(code int) {
			mygo.RunOnMain(func() {
				if a.terms[key] == term {
					a.localShellEnded(key, term, code)
				}
			})
		},
		OnFocus: func(on bool) {
			if on {
				a.setActivePane(key)
			}
		},
		OnCopy: func(text string, source terminal.CopySource) {
			mygo.RunOnMain(func() {
				if source == terminal.CopyProgram {
					ui.Current().Toast(uiT301)
				}
			})
		},
		OpenLink: func(link string) bool {
			return a.requestLink(link)
		},
		OnSearch: func(st terminal.SearchStatus) {
			a.searchRes.Set(st)
		},
		OnClipboardRequest: func(req terminal.ClipboardRequest) {
			if a.settings().OSC52Read == model.OSC52Ask {
				r := req
				a.clipPrompt.Set(&r)
			}
		},
	}))
	if err != nil {
		a.setPaneStatus(tabKey, key, "failed", uiT434+": "+err.Error())
		return
	}
	a.terms[key] = term
	a.setPaneStatus(tabKey, key, "connected", "")
	term.Focus()
}

func (a *app) localShellEnded(key string, term *terminal.Terminal, code int) {
	tabKey, paneIndex := pane.Parse(key)
	if _, ok := a.tabByKey(tabKey); !ok {
		return
	}
	delete(a.terms, key)
	message := uiT435
	if code > 0 {
		message = fmt.Sprintf(uiT436, code)
	}
	a.setPaneStatus(tabKey, key, "disconnected", message)
	tabs := slices.Clone(a.tabs.Peek())
	if paneIndex == 0 {
		for i := range tabs {
			if tabs[i].key == tabKey {
				tabs[i].exitCode = code
			}
		}
	} else {
		state := a.paneStates[key]
		state.exitCode = code
		a.paneStates[key] = state
	}
	a.tabs.Set(tabs)
	a.rev.Set(a.rev.Peek() + 1)
}

func (a *app) closeTools() {
	a.toolsOpen.Set(false)
}

func (a *app) openTools(kind string) {
	a.toolsKind.Set(kind)
	if kind == "sftp" {
		a.openSFTP()
		return
	}
	if kind == "tunnel" {
		a.openTunnel()
		return
	}
}

func (a *app) toolsDialog() {
	ui.Dialog(a.toolsOpen, func(panel ui.Element) {
		width := float32(760)
		kind := a.toolsKind.Get()
		panel.Style(newYorkDialogStyle(width), s.MaxHeight(640))
		title := uiT245
		if kind == "tunnel" {
			title = uiT307
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
			ui.Spacer()
		})
		if kind == "tunnel" {
			a.tunnelPanel()
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT067, a.closeTools)
		})
	})
}
