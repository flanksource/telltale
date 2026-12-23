package hotspot

import (
	"syscall"

	"golang.org/x/sys/unix"
)

const sigUSR1 = syscall.SIGUSR1

// catches reports whether pid has a handler for signal.
func catches(pid int, signal syscall.Signal) (bool, error) {
	process, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return false, err
	}
	return process.Proc.P_sigcatch&(1<<(uint(signal)-1)) != 0, nil
}

// sharesNamespaces is nil: darwin has no namespaces to be apart in.
func sharesNamespaces(int, ...string) error { return nil }

// interruptedWithParent is nothing: darwin tells no process of its parent's death.
func interruptedWithParent() *syscall.SysProcAttr { return nil }
