//go:build unix

package diskpurge

import (
	"os/exec"
	"syscall"
)

// configureProcessGroup isolates the purge subprocess into its own process
// group so timeouts and daemon shutdowns terminate the entire process tree
// rather than leaving orphaned child commands running.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return nil
		}
		return err
	}
}
