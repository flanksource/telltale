package target

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

const (
	cgroupDir = "/sys/fs/cgroup"
	procDir   = "/proc"
)

// Cgroup is the directory of a Linux cgroup v2, such as a container's: every
// process in it and in the groups below it, whoever its parent is.
type Cgroup string

// Validate refuses a path that is not the plain name of a group below the
// cgroup file system's root.
func (c Cgroup) Validate() error {
	if path := string(c); !strings.HasPrefix(path, cgroupDir+"/") || filepath.Clean(path) != path {
		return fmt.Errorf("%w: cgroup %q must be a clean path below %s", ErrInvalidTarget, path, cgroupDir)
	}
	return nil
}

// PIDs are the processes in the group now. A group that is gone is an
// os.ErrNotExist.
func (c Cgroup) PIDs() (map[int]bool, error) {
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("%w: a cgroup exists only on Linux, not %s", ErrUnsupportedSeam, runtime.GOOS)
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return cgroupReader{cgroups: cgroupDir, proc: procDir}.pids(strings.TrimPrefix(string(c), cgroupDir+"/"))
}

// cgroupReader reads the kernel's files below these directories.
type cgroupReader struct{ cgroups, proc string }

func (r cgroupReader) pids(group string) (_ map[int]bool, err error) {
	root, err := os.OpenRoot(r.cgroups)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if _, err := root.Stat("cgroup.controllers"); err != nil {
		return nil, fmt.Errorf("%w: cgroup v2 is required at %s: %w", ErrUnsupportedSeam, r.cgroups, err)
	}
	pids := map[int]bool{}
	err = fs.WalkDir(root.FS(), group, func(name string, entry fs.DirEntry, err error) error {
		nested := name != group
		if err == nil && entry.IsDir() {
			err = r.read(root, group, name, pids)
		}
		// A group below may go, or be threaded: its processes are then
		// listed by the group above it.
		if nested && (cgroupGone(err) || errors.Is(err, syscall.EOPNOTSUPP)) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read cgroup %s: %w", group, err)
	}
	return pids, nil
}

// read adds the processes of the directory name that are still in group.
func (r cgroupReader) read(root *os.Root, group, name string, pids map[int]bool) error {
	listed, err := root.ReadFile(filepath.Join(name, "cgroup.procs"))
	if err != nil {
		return err
	}
	for _, field := range strings.Fields(string(listed)) {
		pid, err := strconv.ParseInt(field, 10, 32)
		if err != nil || pid <= 0 {
			return fmt.Errorf("invalid process ID %q in cgroup.procs", field)
		}
		if r.holds(group, field) {
			pids[int(pid)] = true
		}
	}
	return nil
}

// holds reports whether pid is in group by its own account, so a process that
// left, or another that took its ID, is not taken for one of the group. One
// that has gone or can't be read is left out, and is no failure of the group.
func (r cgroupReader) holds(group, pid string) bool {
	membership, err := os.ReadFile(filepath.Join(r.proc, pid, "cgroup"))
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(membership)) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "0::/"); ok {
			return path == group || strings.HasPrefix(path, group+"/")
		}
	}
	return false
}

func cgroupGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENODEV) || errors.Is(err, syscall.ESRCH)
}
