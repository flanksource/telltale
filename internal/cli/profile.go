package cli

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/flanksource/clicky/api"
	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/internal/hotspot"
	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/spf13/cobra"
)

// newProfileCommand is `telltale profile PID`: where one running process
// spends its CPU, printed and not recorded.
func newProfileCommand() *cobra.Command {
	options := hotspot.Options{Target: hotspot.Target{Seconds: 5, Limit: 15}, Stacks: 3}
	var attach, syscalls bool
	cmd := &cobra.Command{
		Use:   "profile [flags] PID",
		Short: "Show why a running process is hot: its functions ranked by the CPU they use",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error
			if options.PID, err = parsePID(args[0]); err != nil {
				return err
			}
			if _, remote := rpc.RequestFromContext(cmd.Context()); remote && attach {
				return errors.New("--attach changes the process it profiles: it is only supported by the local CLI")
			}
			options.Sources = func(language string) []hotspot.Source {
				return hotspot.Sources(hotspot.SourceOptions{Registry: agentclient.Default, Attach: attach}, language)
			}
			options.Started = func(source string, seconds int) {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Trying %s, which profiles for %ds\n", source, seconds) // a lost notice loses nothing measured
			}
			if syscalls {
				report, err := hotspot.Syscalls(cmd.Context(), hotspot.SyscallOptions{Target: options.Target, Sources: hotspot.SyscallSources(runtime.GOOS, attach)})
				if err != nil {
					return err
				}
				return printRecords(cmd, report)
			}
			report, err := hotspot.Profile(cmd.Context(), options)
			if err != nil {
				return err
			}
			return printRecords(cmd, report)
		},
	}
	cmd.Flags().IntVar(&options.Seconds, "seconds", options.Seconds, "How long to profile for; a gops agent always takes 30")
	cmd.Flags().IntVar(&options.Limit, "limit", options.Limit, "How many functions, or system calls, to list")
	cmd.Flags().IntVar(&options.Stacks, "stacks", options.Stacks, "How many of the hottest stacks to show")
	cmd.Flags().BoolVar(&attach, "attach", false, "Allow sources that change the process while they profile it: a Flight Recorder recording in a JVM, the debugger of Node.js, strace")
	cmd.Flags().BoolVar(&syscalls, "syscalls", false, "Rank the system calls the process makes by the time in them, instead of its functions")
	cmd.MarkFlagsMutuallyExclusive("syscalls", "stacks")
	setHelp(cmd, func(cmd *cobra.Command) api.Text { return profileHelp(cmd).Text })
	return cmd
}
