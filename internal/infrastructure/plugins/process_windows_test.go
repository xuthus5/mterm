//go:build windows

package plugins

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPluginProcessHiddenBackground(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "exit", "0")
	configureProcessGroup(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("Windows plugin process has no SysProcAttr")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("Windows plugin process must hide its window")
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("Windows plugin process creation flags = %#x, missing CREATE_NO_WINDOW", cmd.SysProcAttr.CreationFlags)
	}

	kill := exec.Command("cmd.exe", "/c", "exit", "0")
	kill.SysProcAttr = hiddenProcessAttributes()
	if !kill.SysProcAttr.HideWindow || kill.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("Windows taskkill attributes = %+v", kill.SysProcAttr)
	}
}
