package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/flanksource/clicky/api"
	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/spf13/cobra"
)

// newTraceAttachCommand is `trace attach --<kind>… PID|NAME`: several
// captures of one running process in one run.
func newTraceAttachCommand() *cobra.Command {
	var flags runFlags
	var kinds *kindSelection
	attach := &cobra.Command{
		Use:   "attach <target> [--<kind>…] [--trace kind:{json}…]",
		Short: "Attach several trace kinds to a running process, recording into the data dir",
		Args: func(cmd *cobra.Command, args []string) error {
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				return fmt.Errorf("trace attach observes a running process; run a command under trace with telltale trace run -- %v", args[dash:])
			}
			if len(args) != 1 {
				return errors.New("give the pid or name of one running process, or choose one with -i")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			options := flags.options
			var err error
			if options.PID, err = attachPID(cmd, args[0]); err != nil {
				return err
			}
			if options.Traces, err = kinds.traceSpecs(options.PID); err != nil {
				return err
			}
			return runTraced(cmd, options, startKindRun)
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			processes, err := listProcesses(cmd)
			if err != nil {
				return nil, cobra.ShellCompDirectiveError
			}
			return processChoices(processes, attachExcluded(processes), os.Getuid()), cobra.ShellCompDirectiveNoFileComp
		},
	}
	flags.bind(attach, true)
	attach.Flags().BoolVar(&flags.options.Tree.Facets, "facets", false, "Read every process's facets and environment into the process tree")
	kinds = bindKindFlags(attach, kindFlagOptions{Keep: attachable, Attached: true})
	setHelp(attach, func(cmd *cobra.Command) api.Text { return traceAttachHelp(cmd, kinds).Text })
	return attach
}

// attachPID is the pid arg names: a pid, or the name of one running process.
func attachPID(cmd *cobra.Command, arg string) (int, error) {
	if _, err := strconv.Atoi(arg); err == nil {
		return parsePID(arg)
	}
	processes, err := listProcesses(cmd)
	if err != nil {
		return 0, err
	}
	return matchProcess(processes, arg, attachExcluded(processes))
}

func listProcesses(cmd *cobra.Command) ([]clickyprocess.Process, error) {
	snapshot, err := clickyprocess.Discover(cmd.Context(), clickyprocess.SnapshotOptions{})
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	return snapshot.All(), nil
}

// attachExcluded are the pids a name or a choice never resolves to: telltale
// and its ancestors, whose command lines, such as sh -c '… trace attach NAME',
// may hold the name itself. A pid still attaches to one.
func attachExcluded(processes []clickyprocess.Process) []int {
	parents := map[int]int{}
	for _, p := range processes {
		parents[p.PID] = p.PPID
	}
	excluded := []int{os.Getpid()}
	for pid := os.Getppid(); pid > 1 && !slices.Contains(excluded, pid); pid = parents[pid] {
		excluded = append(excluded, pid)
	}
	return excluded
}

// matchProcess is the one process not excluded that name names: by its
// executable's base name, else by its command line, ignoring case. No match,
// or several, is an error naming them.
func matchProcess(processes []clickyprocess.Process, name string, excluded []int) (int, error) {
	others := slices.DeleteFunc(slices.Clone(processes), func(p clickyprocess.Process) bool { return slices.Contains(excluded, p.PID) })
	matches := slices.DeleteFunc(slices.Clone(others), func(p clickyprocess.Process) bool { return executable(p) != name })
	if len(matches) == 0 {
		lower := strings.ToLower(name)
		matches = slices.DeleteFunc(others, func(p clickyprocess.Process) bool { return !strings.Contains(strings.ToLower(p.Command), lower) })
	}
	switch len(matches) {
	case 0:
		return 0, fmt.Errorf("no process is named %q: give its pid, or choose one with -i", name)
	case 1:
		return matches[0].PID, nil
	}
	slices.SortFunc(matches, func(a, b clickyprocess.Process) int { return a.PID - b.PID })
	listed := make([]string, len(matches))
	for i, p := range matches {
		listed[i] = fmt.Sprintf("%d %s", p.PID, shortCommand(p))
	}
	return 0, fmt.Errorf("%d processes are named %q; give one's pid, or choose with -i:\n  %s", len(matches), name, strings.Join(listed, "\n  "))
}

// executable is the base name of the program p runs.
func executable(p clickyprocess.Process) string {
	program, _, _ := strings.Cut(p.Command, " ")
	return filepath.Base(program)
}

// shortCommand is p's command line, cut to fit one line of a list.
func shortCommand(p clickyprocess.Process) string {
	if len(p.Command) > 100 {
		return p.Command[:100] + "…"
	}
	return p.Command
}

// processChoices are the processes uid runs, but for those excluded, as
// completions: the pid, then its executable and command line.
func processChoices(processes []clickyprocess.Process, excluded []int, uid int) []string {
	var choices []clickyprocess.Process
	for _, p := range processes {
		if !slices.Contains(excluded, p.PID) && p.UID == uid && p.Command != "" {
			choices = append(choices, p)
		}
	}
	slices.SortFunc(choices, func(a, b clickyprocess.Process) int {
		if byName := strings.Compare(executable(a), executable(b)); byName != 0 {
			return byName
		}
		return a.PID - b.PID
	})
	completions := make([]string, len(choices))
	for i, p := range choices {
		completions[i] = fmt.Sprintf("%d\t%s · %s", p.PID, executable(p), shortCommand(p))
	}
	return completions
}
