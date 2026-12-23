package hotspot

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// syntheticPerfScript is no recording: it is written by hand to the format
// perf-script(1) documents for the fields telltale asks for.
const syntheticPerfScript = `# comment lines come first in some versions
web worker 4100/4102 cpu-clock: 
	        2f00a1c4 JS:*render /srv/shop/cart.js:88:14 (/tmp/perf-4100.map)
	          5581a0 shop::Cart::total(shop::Item const*, int) (/opt/shop/bin/shop)
	ffffffff81a00010 entry_SYSCALL_64_after_hwframe ([kernel.kallsyms])

shop  4100/4100 cpu-clock: 
	            7f10 memmove (/usr/lib/libc.so.6)

`

func procStatus(capabilities uint64, seccomp int) string {
	return fmt.Sprintf("Name:\ttelltale\nSigCgt:\t0000000000000200\nCapEff:\t%016x\nSeccomp:\t%d\n", capabilities, seccomp)
}

// linuxProgram is a stripped Go binary built for linux, as a process that has
// mapped it, from path, with the given inode.
func linuxProgram(path string, inode uint64) (*runningProgram, uint64) {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	Expect(os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() { burnHere() }\n\n//go:noinline\nfunc burnHere() { println() }\n"), 0o600)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module burner\n\ngo 1.25\n"), 0o600)).To(Succeed())
	built := filepath.Join(dir, "burner")
	build := func(out string, flags ...string) {
		cmd := exec.Command("go", append(append([]string{"build"}, flags...), "-o", out, ".")...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "GOWORK=off", "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
		output, err := cmd.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
	}
	build(built, "-ldflags=-s -w")
	unstripped := filepath.Join(dir, "unstripped")
	build(unstripped)
	symbols, err := exec.Command("go", "tool", "nm", unstripped).Output()
	Expect(err).NotTo(HaveOccurred())
	var address uint64
	for _, line := range strings.Split(string(symbols), "\n") {
		if strings.HasSuffix(line, " T main.burnHere") {
			_, err := fmt.Sscanf(strings.TrimSpace(line), "%x", &address)
			Expect(err).NotTo(HaveOccurred())
		}
	}
	Expect(address).NotTo(BeZero())
	file, err := os.Open(built)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(file.Close)
	// A Go binary of linux is linked at 0x400000 and mapped there.
	return newProgram([]mapping{{start: 0x400000, end: 0x10000000, path: path, inode: inode}}, path, file), address
}

var _ = Describe("perf", func() {
	It("is read as the calls of each sample, jitted ones by its map", func() {
		samples, err := parsePerfScript(syntheticPerfScript)
		Expect(err).NotTo(HaveOccurred())
		Expect(samples).To(Equal([]perfSample{
			{event: "cpu-clock", calls: []stacks.NativeFrame{
				{Func: "JS:*render /srv/shop/cart.js:88:14", Image: "/tmp/perf-4100.map", Address: 0x2f00a1c4},
				{Func: "shop::Cart::total(shop::Item const*, int)", Image: "/opt/shop/bin/shop", Address: 0x5581a0},
				{Func: "entry_SYSCALL_64_after_hwframe", Image: "[kernel.kallsyms]", Address: 0xffffffff81a00010},
			}},
			{event: "cpu-clock", calls: []stacks.NativeFrame{{Func: "memmove", Image: "/usr/lib/libc.so.6", Address: 0x7f10}}},
		}))
	})

	It("tells an unknown call and a deleted binary from a named one", func() {
		samples, err := parsePerfScript("my app 12/13 cpu-clock:u: \n\t    7f01 [unknown] ([unknown])\n\t  40 main.work (/srv/app (deleted))\n\n")
		Expect(err).NotTo(HaveOccurred())
		Expect(samples).To(Equal([]perfSample{{event: "cpu-clock:u", calls: []stacks.NativeFrame{
			{Address: 0x7f01}, {Func: "main.work", Image: "/srv/app (deleted)", Address: 0x40},
		}}}))
		_, err = parsePerfScript("my app 12/13 cpu-clock: \n\tnonsense\n")
		Expect(err).To(MatchError(ContainSubstring("line 2")))
	})

	DescribeTable("is refused up front only where the kernel would refuse it", func(paranoid int, capabilities uint64, refused bool) {
		host, err := parsePerfHost(fmt.Sprintln(paranoid), "6.8.0\n", procStatus(capabilities, 0))
		Expect(err).NotTo(HaveOccurred())
		if !refused {
			Expect(host.refusal()).To(Succeed())
			return
		}
		Expect(host.refusal()).To(MatchError(And(ContainSubstring("kernel.perf_event_paranoid is 4"), ContainSubstring("CAP_PERFMON"))))
	},
		Entry("Ubuntu's setting", 4, uint64(0), true),
		Entry("Ubuntu's setting with CAP_PERFMON", 4, uint64(1)<<capPerfmon, false),
		Entry("the kernel's own setting", 2, uint64(0), false),
	)

	It("names the cause the host has when perf is not permitted", func() {
		denied := errors.New("perf: exit status 255: cpu-clock: Operation not permitted")
		Expect(perfHost{filtered: true}.explain(denied)).To(MatchError(ContainSubstring("seccomp")))
		Expect(perfHost{paranoid: 2}.explain(denied)).To(MatchError(And(ContainSubstring("perf_event_paranoid is 2"), ContainSubstring("CAP_SYS_PTRACE"))))
		untraced := errors.New("perf: exit status 255: No permissions to read /sys/kernel/tracing//events/raw_syscalls/sys_enter")
		Expect(perfHost{paranoid: 2}.explain(untraced)).To(MatchError(ContainSubstring("mounted readable")))
		other := errors.New("perf: exit status 2: perf not found for kernel 6.8.0")
		Expect(perfHost{filtered: true}.explain(other)).To(Equal(other))
	})

	It("reads a process's mapped files", func() {
		maps, err := parseMaps("55e0-55f0 r-xp 00001000 08:01 131 /srv/my app (deleted)\n7f00-7f10 rw-p 00000000 00:00 0 \n7ffd-7ffe r-xp 00000000 00:00 0 [vdso]\n")
		Expect(err).NotTo(HaveOccurred())
		Expect(maps).To(Equal([]mapping{
			{start: 0x55e0, end: 0x55f0, offset: 0x1000, inode: 131, path: "/srv/my app (deleted)"}, {start: 0x7ffd, end: 0x7ffe, path: "[vdso]"},
		}))
	})

	It("names the Go calls of a stripped binary from the one that runs, though it was replaced", func() {
		path := "/srv/burner" + perfDeleted
		program, address := linuxProgram(path, 1)
		reading := perfReading([]perfSample{{event: "cpu-clock:u", calls: []stacks.NativeFrame{{Func: "wrong.Name", Image: path, Address: address}}}}, program, perfHost{paranoid: 2})
		Expect(reading.Basis).To(Equal(BasisCPU))
		Expect(reading.Stacks[0].Frames[0].Func).To(Equal("main.burnHere"))
		Expect(reading.Notes).To(HaveExactElements(ContainSubstring("Time in the kernel is not in the samples")))
	})

	It("drops the names perf took from a file that is not the one mapped", func() {
		other := filepath.Join(GinkgoT().TempDir(), "libother.so")
		Expect(os.WriteFile(other, nil, 0o600)).To(Succeed())
		program, _ := linuxProgram("/srv/burner", 1)
		program.foreign[other] = program.sameFile(mapping{path: other, inode: 1})
		reading := perfReading([]perfSample{{event: "cpu-clock", calls: []stacks.NativeFrame{{Func: "wrong_name", Image: other, Address: 0x40}}}}, program, perfHost{})
		Expect(reading.Stacks[0].Frames[0]).To(And(HaveField("Func", "0x40"), HaveField("Binary", "libother.so")))
		Expect(reading.Notes).To(HaveExactElements(ContainSubstring("is not the file the process loaded")))
	})
})
