package hotspot

import (
	"fmt"
	"os"
	"syscall"
)

const sigUSR1 = syscall.SIGUSR1

// catches reports whether pid has a handler for signal.
func catches(pid int, signal syscall.Signal) (bool, error) {
	path := fmt.Sprintf("/proc/%d/status", pid)
	status, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	caught, err := statusMask(string(status), "SigCgt")
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return caught&(1<<(uint(signal)-1)) != 0, nil
}

// sharesNamespaces refuses a process apart from this one in any of kinds.
func sharesNamespaces(pid int, kinds ...string) error { return sameNamespaces("/proc", pid, kinds...) }

// interruptedWithParent has the kernel interrupt a process when the thread
// that started it dies.
func interruptedWithParent() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGINT}
}
