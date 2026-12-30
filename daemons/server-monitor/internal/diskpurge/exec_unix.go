//go:build unix

package diskpurge

import (
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// sigtermGracePeriod is how long a canceled purge process group gets after
// SIGTERM to clean up temporary files or locks before escalating to SIGKILL.
// Kept strictly below execWaitDelay (5s). Tests may shorten it.
var sigtermGracePeriod = 2 * time.Second

// configureProcessGroup isolates the purge subprocess into its own process
// group so timeouts and daemon shutdowns terminate the entire process tree:
// first sending SIGTERM to allow cleanup, then escalating to SIGKILL if the
// process group does not exit within sigtermGracePeriod. Callers must invoke
// the returned cleanup function once cmd.Run returns.
func configureProcessGroup(cmd *exec.Cmd) func() {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	done := make(chan struct{})
	var closeOnce sync.Once
	cleanup := func() {
		closeOnce.Do(func() { close(done) })
	}

	grace := sigtermGracePeriod
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		pid := cmd.Process.Pid
		err := syscall.Kill(-pid, syscall.SIGTERM)
		if err == syscall.ESRCH {
			return nil
		}
		go func() {
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-done:
				return
			case <-timer.C:
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		}()
		return err
	}
	return cleanup
}
