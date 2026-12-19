//go:build windows

package localshell

import (
	"errors"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func setProcessGroup(cmd *exec.Cmd) {}

// terminateGroup terminates the shell and its descendant processes. Windows
// does not provide POSIX process-group signals, so taskkill /T performs the
// tree termination; /F is required because a console child has no graceful
// terminate signal equivalent to SIGTERM.
func terminateGroup(pid int, _ time.Duration) error {
	if pid <= 0 {
		return nil
	}
	cmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil
		}
		return err
	}
	return nil
}
