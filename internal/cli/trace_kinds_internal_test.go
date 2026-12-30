package cli

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"

	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/traces"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

var _ = Describe("trace run and trace attach kind flags", func() {
	pid := strconv.Itoa(os.Getpid())

	// started runs args on a fresh root and returns the options the run
	// would start with, or the error the command refused them with.
	started := func(args ...string) (telltale.StartOptions, error) {
		DeferCleanup(func(previous func(context.Context, telltale.StartOptions) (*telltale.Run, error)) {
			startKindRun = previous
		}, startKindRun)
		var options telltale.StartOptions
		startKindRun = func(_ context.Context, given telltale.StartOptions) (*telltale.Run, error) {
			options = given
			return nil, errNotStarted
		}
		root := NewRoot("test")
		root.SilenceErrors, root.SilenceUsage = true, true
		root.SetOut(GinkgoWriter)
		root.SetErr(GinkgoWriter)
		// --data-dir goes before any --, which would make it the command's.
		root.SetArgs(append(append(slices.Clone(args[:2]), "--data-dir", GinkgoT().TempDir()), args[2:]...))
		err := root.ExecuteContext(context.Background())
		if err == errNotStarted {
			err = nil
		}
		return options, err
	}
	type armed struct {
		Kind   string
		Params string
	}
	armedOf := func(options telltale.StartOptions) []armed {
		var kinds []armed
		for _, spec := range options.Traces {
			kinds = append(kinds, armed{Kind: spec.Kind, Params: string(spec.Params)})
		}
		return kinds
	}

	DescribeTable("arms every kind named by flag or --trace",
		func(args []string, command []string, attached bool, expected []armed) {
			options, err := started(args...)
			Expect(err).NotTo(HaveOccurred())
			Expect(options.Command).To(Equal(command))
			if attached {
				Expect(options.PID).To(Equal(os.Getpid()))
			} else {
				Expect(options.PID).To(BeZero())
			}
			Expect(armedOf(options)).To(Equal(expected))
		},
		Entry("attach: several kinds by flag, in catalog order", []string{"trace", "attach", "--sql", "--http", "--llm", pid}, nil, true,
			[]armed{{Kind: "http"}, {Kind: "llm"}, {Kind: "sql"}}),
		Entry("attach: a flag and a --trace with params", []string{"trace", "attach", "--http-top", "--trace", `sql:{"minDuration":"50ms"}`, pid}, nil, true,
			[]armed{{Kind: "http_top"}, {Kind: "sql", Params: `{"minDuration":"50ms"}`}}),
		Entry("run: several kinds by flag replace the default", []string{"trace", "run", "--sql", "--http-proxy", "--", "true"}, []string{"true"}, false,
			[]armed{{Kind: "http_proxy"}, {Kind: "sql"}}),
		Entry("run: let the Go overlay choose its defaults", []string{"trace", "run", "--", "go", "test", "."}, []string{"go", "test", "."}, false, []armed(nil)),
		Entry("run: opt out keeps the proxy", []string{"trace", "run", "--no-go-overlay", "--", "go", "run", "."}, []string{"go", "run", "."}, false, []armed{{Kind: "http", Params: `{"target":{"seam":"proxy"}}`}}),
		Entry("run: no kind keeps the http proxy default", []string{"trace", "run", "--", "true"}, []string{"true"}, false,
			[]armed{{Kind: "http", Params: `{"target":{"seam":"proxy"}}`}}),
		Entry("run: a param flag arms its kind with that param", []string{"trace", "run", "--http-proxy-mode", "mitm", "--", "true"}, []string{"true"}, false,
			[]armed{{Kind: "http_proxy", Params: `{"mode":"mitm"}`}}),
		Entry("run: a kind's flag and its param flags arm it once", []string{"trace", "run", "--http-proxy", "--http-proxy-mode", "mitm", "--http-proxy-hosts", "example.com,api.example.com", "--", "true"}, []string{"true"}, false,
			[]armed{{Kind: "http_proxy", Params: `{"hosts":["example.com","api.example.com"],"mode":"mitm"}`}}),
		Entry("attach: param flags of several kinds", []string{"trace", "attach", "--sql-min-duration", "50ms", "--http-direction", "incoming", "--llm", pid}, nil, true,
			[]armed{{Kind: "http", Params: `{"direction":"incoming"}`}, {Kind: "llm"}, {Kind: "sql", Params: `{"minDuration":"50ms"}`}}),
		Entry("attach: a nested param by its dotted path", []string{"trace", "attach", "--process-environment-keys", "PATH,HOME", pid}, nil, true,
			[]armed{{Kind: "process", Params: `{"environment":{"keys":["PATH","HOME"]}}`}}),
	)

	DescribeTable("refuses an attach or run it cannot start",
		func(args []string, message string) {
			_, err := started(args...)
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("attach without a kind", []string{"trace", "attach", pid}, "name a kind"),
		Entry("attach without a pid", []string{"trace", "attach", "--sql"}, "give the pid or name"),
		Entry("attach to two pids", []string{"trace", "attach", "--sql", pid, pid}, "give the pid or name"),
		Entry("attach to a process no name matches", []string{"trace", "attach", "--sql", "telltale-test-no-such-process"}, `no process is named "telltale-test-no-such-process"`),
		Entry("attach to a pid that is not one", []string{"trace", "attach", "--sql", "0"}, `"0" is not a pid`),
		Entry("attach with a command", []string{"trace", "attach", "--sql", "--", "true"}, "trace run"),
		Entry("attach with an unknown --trace kind", []string{"trace", "attach", "--trace", "bogus", pid}, "bogus"),
		Entry("run with an unknown --trace kind", []string{"trace", "run", "--trace", "bogus", "--", "true"}, "bogus"),
		Entry("run with a param flag outside its choices", []string{"trace", "run", "--http-proxy-mode", "spy", "--", "true"}, `--http-proxy-mode: "spy" is not one of`),
		Entry("attach with a pid param of its own", []string{"trace", "attach", "--process-pid", pid, pid}, "unknown flag: --process-pid"),
	)

	It("offers attach a flag for every kind that reaches a process, and run one for every kind", func() {
		root := NewRoot("test")
		find := func(path ...string) *cobra.Command {
			cmd, _, err := root.Find(path)
			Expect(err).NotTo(HaveOccurred())
			return cmd
		}
		attach, run := find("trace", "attach"), find("trace", "run")
		for _, registration := range traces.Registrations() {
			name := kindFlagName(registration.Name)
			Expect(run.Flags().Lookup(name)).NotTo(BeNil(), name)
			Expect(attach.Flags().Lookup(name) != nil).To(Equal(attachable(registration)), name)
		}
		for _, kind := range []string{"http_proxy", "pg_proxy", "prometheus", "sql_plancache"} {
			Expect(attach.Flags().Lookup(kindFlagName(kind))).To(BeNil(), kind)
		}
		for _, kind := range []string{"sql", "http", "llm", "logs", "stacks", "process"} {
			Expect(attach.Flags().Lookup(kindFlagName(kind))).NotTo(BeNil(), kind)
		}
	})

	DescribeTable("offers attach only the params a run attached to a pid reads, and run every one",
		func(flag string, onAttach bool) {
			root := NewRoot("test")
			attach, _, err := root.Find([]string{"trace", "attach"})
			Expect(err).NotTo(HaveOccurred())
			run, _, err := root.Find([]string{"trace", "run"})
			Expect(err).NotTo(HaveOccurred())
			Expect(attach.Flags().Lookup(flag) != nil).To(Equal(onAttach), "trace attach --"+flag)
			Expect(run.Flags().Lookup(flag)).NotTo(BeNil(), "trace run --"+flag)
		},
		Entry("an agent probe's own param", "http-direction", true),
		Entry("a param of the agent seam alone", "http-features", true),
		Entry("a param every seam reads", "sql-min-duration", true),
		Entry("whether a probe may change the process", "http-allow-mutation", true),
		Entry("a seam among the process and agent seams", "stacks-seam", true),
		Entry("the proxy's mode", "http-mode", false),
		Entry("the proxy's listen address", "http-listen", false),
		Entry("the proxy's upstream DSN", "sql-dsn", false),
		Entry("a host log backend", "logs-backend", false),
		Entry("a host OpenSearch index", "spans-opensearch-index", false),
		Entry("a database connection", "sql-top-connection", false),
		Entry("another agent than the pid's", "http-agent", false),
		Entry("an agent selector", "http-selector", false),
		Entry("waiting for an agent", "http-wait", false),
		Entry("a seam choice of one", "http-seam", false),
	)

	It("offers attach a seam choice only among the process and agent seams", func() {
		root := NewRoot("test")
		attach, _, err := root.Find([]string{"trace", "attach"})
		Expect(err).NotTo(HaveOccurred())
		Expect(attach.Flags().Lookup("stacks-seam").Usage).To(ContainSubstring("(one of process, agent)"))
	})

	It("keeps the params a --trace entry gives as JSON", func() {
		options, err := started("trace", "attach", "--trace", `logs:{"minLevel":"warn"}`, pid)
		Expect(err).NotTo(HaveOccurred())
		var params map[string]any
		Expect(json.Unmarshal(options.Traces[0].Params, &params)).To(Succeed())
		Expect(params).To(Equal(map[string]any{"minLevel": "warn"}))
	})
})
