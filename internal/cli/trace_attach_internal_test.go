package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/clicky/prompt"
	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

var _ = Describe("trace attach target", func() {
	const self, wrapper = 100, 99
	processes := []clickyprocess.Process{
		{PID: wrapper, Command: "sh -c telltale trace attach --sql billing.jar"},
		{PID: self, Command: "/usr/local/bin/telltale trace attach orders-api"},
		{PID: 201, Command: "/srv/bin/orders-api --port 8080"},
		{PID: 202, Command: "java -jar /srv/billing.jar"},
		{PID: 203, Command: "java -jar /srv/payments.jar"},
		{PID: 204, Command: "/usr/bin/worker --queue a"},
		{PID: 205, Command: "/usr/bin/worker --queue b"},
	}

	DescribeTable("resolves a process name to the one process it names",
		func(name string, pid int) {
			Expect(matchProcess(processes, name, []int{self, wrapper})).To(Equal(pid))
		},
		Entry("by its executable's name, not the telltale command naming it", "orders-api", 201),
		Entry("by a word of its command line when no executable has the name", "billing.jar", 202),
		Entry("by its command line, ignoring case", "PAYMENTS", 203),
	)

	DescribeTable("refuses a name that names no process or several",
		func(name string, message string) {
			_, err := matchProcess(processes, name, []int{self, wrapper})
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("no process", "inventory", `no process is named "inventory"`),
		Entry("several by executable, listing them", "worker", "204 /usr/bin/worker --queue a"),
		Entry("several by one interpreter, listing them", "java", "203 java -jar /srv/payments.jar"),
		Entry("several by command line, listing them", "srv", "202 java -jar /srv/billing.jar"),
	)

	It("completes the process argument with the user's processes, named", func() {
		complete := func(args ...string) []string {
			root := NewRoot("test")
			out := &strings.Builder{}
			root.SetOut(out)
			root.SetErr(GinkgoWriter)
			root.SetArgs(append([]string{cobra.ShellCompRequestCmd, "trace", "attach"}, args...))
			Expect(root.ExecuteContext(context.Background())).To(Succeed())
			return strings.Split(strings.TrimSpace(out.String()), "\n")
		}
		child := exec.Command("sleep", "30")
		Expect(child.Start()).To(Succeed())
		DeferCleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
		listed := strconv.Itoa(child.Process.Pid) + "\tsleep · sleep 30"
		completions := complete("")
		Expect(completions).To(ContainElement(listed))
		Expect(completions).NotTo(ContainElement(HavePrefix(strconv.Itoa(os.Getpid()) + "\t")))
		Expect(completions).NotTo(ContainElement(HavePrefix(strconv.Itoa(os.Getppid()) + "\t")))
		Expect(complete("1", "")).NotTo(ContainElement(listed))
	})

	It("excludes telltale and the processes it runs under", func() {
		parent := os.Getppid()
		listed := []clickyprocess.Process{{PID: parent, PPID: 4242}, {PID: 4242, PPID: 1}, {PID: 4343, PPID: 1}}
		Expect(attachExcluded(listed)).To(Equal([]int{os.Getpid(), parent, 4242}))
	})

	It("lists processes uid runs, other than self, by executable", func() {
		owned := []clickyprocess.Process{
			{PID: 7, UID: 501, Command: "/usr/bin/zsh -l"},
			{PID: 3, UID: 501, Command: "/srv/bin/api --port 80"},
			{PID: self, UID: 501, Command: "telltale trace attach"},
			{PID: 4, UID: 0, Command: "/sbin/launchd"},
			{PID: 5, UID: 501},
		}
		Expect(processChoices(owned, []int{self}, 501)).To(Equal([]string{"3\tapi · /srv/bin/api --port 80", "7\tzsh · /usr/bin/zsh -l"}))
	})

	It("asks for the process with -i and attaches to the one chosen", func() {
		manager := prompt.NewManager(prompt.NewMemory(prompt.MemoryConfig{}))
		prompt.SetDefault(manager)
		DeferCleanup(func() { prompt.SetDefault(nil) })
		DeferCleanup(func(previous func(context.Context, telltale.StartOptions) (*telltale.Run, error)) {
			startKindRun = previous
		}, startKindRun)
		var started telltale.StartOptions
		startKindRun = func(_ context.Context, options telltale.StartOptions) (*telltale.Run, error) {
			started = options
			return nil, errNotStarted
		}
		root := NewRoot("test")
		root.SilenceErrors, root.SilenceUsage = true, true
		root.SetArgs([]string{"trace", "attach", "--data-dir", GinkgoT().TempDir(), "--sql", "-i"})
		ctx, cancel := context.WithTimeout(prompt.WithScope(context.Background(), prompt.Scope{Owner: "attach"}), 10*time.Second)
		DeferCleanup(cancel)
		done := make(chan error, 1)
		go func() { done <- root.ExecuteContext(ctx) }()
		var pending []prompt.PromptSnapshot
		Eventually(func() []prompt.PromptSnapshot {
			pending = manager.List(prompt.Filter{Owner: "attach", Kind: "form", State: "pending"})
			return pending
		}).Should(HaveLen(1))
		var schema rpc.OpenAPISchema
		Expect(json.Unmarshal(pending[0].Schema, &schema)).To(Succeed())
		Expect(schema.Required).To(ContainElement("target"), string(pending[0].Schema))
		Expect(string(pending[0].Schema)).To(ContainSubstring(`"x-clicky-lookup"`))
		Expect(manager.Resolve(pending[0].ID, prompt.Answer{Values: map[string]any{"target": strconv.Itoa(os.Getppid())}})).To(Succeed())
		Eventually(done).Should(Receive(MatchError(errNotStarted)))
		Expect(started.PID).To(Equal(os.Getppid()))
		Expect(started.Traces).To(HaveLen(1))
	})
})
