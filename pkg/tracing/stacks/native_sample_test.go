package stacks_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func sampleFixture(name string) stacks.NativeSample {
	GinkgoHelper()
	text, err := os.ReadFile(filepath.Join("testdata", name))
	Expect(err).NotTo(HaveOccurred())
	sample, err := stacks.ParseNativeSample(string(text))
	Expect(err).NotTo(HaveOccurred())
	return sample
}

// byLeaf sums the samples of stacks by the function they were in.
func byLeaf(sampled []stacks.NativeStack) map[string]int {
	leaves := map[string]int{}
	for _, stack := range sampled {
		leaves[stack.Frames[0].Func] += stack.Samples
	}
	return leaves
}

var _ = Describe("native samples", func() {
	It("reads a captured report's threads, stacks and images", func() {
		sample := sampleFixture("sample-busy-go.txt")
		Expect(sample.Main).To(Equal(stacks.NativeImage{Name: "run-plain", UUID: "DB7ED03A-0FBE-3492-9479-B732A49800C6", Load: 0x100824000, End: 0x10096633e}))
		Expect(sample.Threads).To(HaveLen(5))
		var all []stacks.NativeStack
		for _, thread := range sample.Threads {
			Expect(thread.Samples).To(Equal(865))
			total := 0
			for _, stack := range thread.Stacks {
				total += stack.Samples
			}
			Expect(total).To(Equal(865), "%s: every sample ends in one stack", thread.Name)
			all = append(all, thread.Stacks...)
		}
		// What the report's own "Sort by top of stack" counts.
		Expect(byLeaf(all)).To(And(HaveKeyWithValue("main.burnHash", 864), HaveKeyWithValue("__psynch_cvwait", 2592)))
		Expect(sample.Threads[0].Stacks).To(ContainElement(stacks.NativeStack{Samples: 472, Frames: []stacks.NativeFrame{
			{Func: "main.burnHash", Image: "run-plain", Address: 0x1008bf98c},
			{Func: "main.hotLoop", Image: "run-plain", Address: 0x1008bf9e8},
		}}))
	})

	It("ranks no idle wait as running, and counts what it left out", func() {
		running, waiting := sampleFixture("sample-busy-go.txt").Running()
		Expect(byLeaf(running)).To(And(HaveKeyWithValue("main.burnHash", 864), HaveKeyWithValue("runtime.lock2", 3),
			Not(HaveKey("__psynch_cvwait")), Not(HaveKey("__semwait_signal"))))
		Expect(waiting).To(And(HaveKeyWithValue("__psynch_cvwait", 2592), HaveKeyWithValue("__semwait_signal", 864)))
	})

	It("takes a call that may block as a wait only in a thread that did nothing else", func() {
		sample := sampleFixture("sample-supervisor.txt")
		running, waiting := sample.Running()
		Expect(waiting).To(And(HaveKeyWithValue("read", 853), HaveKey("kevent"), HaveKeyWithValue("__wait4_nocancel", 1746)))
		leaves := byLeaf(running)
		Expect(leaves).To(And(HaveKeyWithValue("__sysctl", 100), HaveKeyWithValue("read", 1), HaveKeyWithValue("__kill", 9)))
		Expect(stacks.MayBlock("read")).To(BeTrue())
		Expect(stacks.MayBlock("__sysctl")).To(BeFalse())
	})

	DescribeTable("refuse a report they cannot read whole",
		func(edit func(string) string, refusal string) {
			text, err := os.ReadFile(filepath.Join("testdata", "sample-busy-go.txt"))
			Expect(err).NotTo(HaveOccurred())
			_, err = stacks.ParseNativeSample(edit(string(text)))
			Expect(err).To(MatchError(ContainSubstring(refusal)))
		},
		Entry("no call graph", func(string) string { return "nothing\n" }, "no call graph"),
		Entry("an unknown line", func(text string) string {
			return strings.Replace(text, "runtime.lock2  (in run-plain) + 176  [0x100837dc0]", "runtime.lock2", 1)
		}, "runtime.lock2"),
		Entry("no image at the load address", func(text string) string { return strings.Replace(text, "+run-plain", " run-plain", 1) }, "0x100824000"),
	)

	It("is unsupported, not a snapshot ranked as CPU, where the OS has no sampler", func() {
		for _, goos := range []string{"linux", "windows"} {
			_, err := stacks.NativeSampler(goos, stacks.NativeOptions{})
			Expect(errors.Is(err, errors.ErrUnsupported)).To(BeTrue())
			Expect(err).To(MatchError(ContainSubstring(goos)))
		}
	})
})
