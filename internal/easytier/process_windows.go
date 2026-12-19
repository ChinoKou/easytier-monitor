//go:build windows

package easytier

import (
	"os/exec"
	"time"
)

func configureGracefulStop(cmd *exec.Cmd) {
	cmd.WaitDelay = 3 * time.Second
}
