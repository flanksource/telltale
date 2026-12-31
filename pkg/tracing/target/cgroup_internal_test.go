package target

import (
	"os"
	"path/filepath"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a cgroup", func() {
	const group = "system.slice/job.scope"
	var reader cgroupReader
	write := func(path, text string) {
		GinkgoHelper()
		Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
		Expect(os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
	}
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		reader = cgroupReader{cgroups: filepath.Join(dir, "cgroup"), proc: filepath.Join(dir, "proc")}
		write(filepath.Join(reader.cgroups, "cgroup.controllers"), "cpu memory\n")
	})
	procs := func(name, pids string) { write(filepath.Join(reader.cgroups, name, "cgroup.procs"), pids) }
	member := func(pid, path string) { write(filepath.Join(reader.proc, pid, "cgroup"), "0::"+path+"\n") }

	It("holds the processes of the group and of those below it, by their own account", func() {
		procs(group, "10\n11\n12\n13\n14\n")
		Expect(os.MkdirAll(filepath.Join(reader.proc, "14", "cgroup"), 0o700)).To(Succeed(), "a membership that cannot be read")
		procs(group+"/nested", "20\n")
		procs("system.slice/job.scope-other", "30\n")
		member("10", "/"+group)
		member("11", "/system.slice/elsewhere.scope")
		member("12", "/system.slice/job.scope-other")
		member("20", "/"+group+"/nested")
		member("30", "/system.slice/job.scope-other")
		Expect(reader.pids(group)).To(Equal(map[int]bool{10: true, 20: true}))
	})
	It("says that the group is gone, that its list is invalid, or that the host has no cgroup v2", func() {
		_, err := reader.pids(group)
		Expect(err).To(MatchError(os.ErrNotExist))
		procs(group, "0\n")
		_, err = reader.pids(group)
		Expect(err).To(MatchError(ContainSubstring(`invalid process ID "0"`)))
		Expect(os.Remove(filepath.Join(reader.cgroups, "cgroup.controllers"))).To(Succeed())
		_, err = reader.pids(group)
		Expect(err).To(MatchError(ContainSubstring("cgroup v2 is required")))
	})
	It("accepts only a clean path below the cgroup root", func() {
		Expect(Cgroup("/sys/fs/cgroup/system.slice/job.scope").Validate()).To(Succeed())
		for _, path := range []Cgroup{"", "/", "/sys/fs/cgroup", "/sys/fs/cgroup/", "/sys/fs/cgroup/../../proc", "/sys/fs/cgroup/a//b", "system.slice"} {
			Expect(path.Validate()).To(MatchError(ErrInvalidTarget), string(path))
		}
	})
	It("cannot be read elsewhere than on Linux", func() {
		if runtime.GOOS == "linux" {
			Skip("covered by the live spec")
		}
		_, err := Cgroup("/sys/fs/cgroup/job").PIDs()
		Expect(err).To(MatchError(ErrUnsupportedSeam))
		Expect(err).To(MatchError(ContainSubstring("only on Linux")))
	})
})
