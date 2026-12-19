//go:build !windows

package easytier

import (
	"os/exec"
	"syscall"
	"time"
)

func configureGracefulStop(cmd *exec.Cmd) {
	cmd.WaitDelay = 3 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
}
