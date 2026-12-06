package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/flanksource/clicky/api"
	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/clicky/schemaform"
	"github.com/flanksource/telltale/pkg/agentclient"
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
			if options.PID, err = attachPID(cmd.Context(), args[0]); err != nil {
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
			processes, err := listProcesses(cmd.Context())
			if err != nil {
				return nil, cobra.ShellCompDirectiveError
			}
			return processChoices(processes, localAgents(), attachExcluded(processes), os.Getuid()), cobra.ShellCompDirectiveNoFileComp
		},
	}
	rpc.SetArgOptions(attach, attachProcessOptions)
	flags.bind(attach, true)
	attach.Flags().BoolVar(&flags.options.Tree.Facets, "facets", false, "Read every process's facets and environment into the process tree")
	kinds = bindKindFlags(attach, kindFlagOptions{Keep: attachable, Attached: true})
	setHelp(attach, func(cmd *cobra.Command) api.Text { return traceAttachHelp(cmd, kinds).Text })
	return attach
}

// attachPID is the pid arg names: a pid, or the name of one running process.
func attachPID(ctx context.Context, arg string) (int, error) {
	if _, err := strconv.Atoi(arg); err == nil {
		return parsePID(arg)
	}
	processes, err := listProcesses(ctx)
	if err != nil {
		return 0, err
	}
	return matchProcess(processes, arg, attachExcluded(processes))
}

func listProcesses(ctx context.Context) ([]clickyprocess.Process, error) {
	snapshot, err := clickyprocess.Discover(ctx, clickyprocess.SnapshotOptions{})
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	return snapshot.All(), nil
}

// localAgents are the telltale agents this user's processes announce, read
// from their discovery files without dialing any. Unreadable ones are left
// out: they only badge the choices.
func localAgents() []agentclient.Endpoint {
	endpoints, err := agentclient.Discover()
	if err != nil {
		return nil
	}
	return endpoints
}

// attachProcessOptions are the processes the interactive form offers to
// attach to, with their agents, memory and CPU as badges.
func attachProcessOptions(ctx context.Context) ([]schemaform.Option, error) {
	processes, err := listProcesses(ctx)
	if err != nil {
		return nil, err
	}
	return processOptions(processes, localAgents(), attachExcluded(processes), os.Getuid()), nil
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
	others := slices.DeleteFunc(slices.Clone(processes), func(p clickyprocess.Process) bool { return slices.Contains(excluded, p.PID) || exited(p) })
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
//
// The command line does not say where the program's path ends, so an absolute
// path that names no file takes the words after it, one at a time, until it
// does: /Applications/Activity Monitor.app/…/Activity Monitor is one program.
func executable(p clickyprocess.Process) string {
	words := strings.Split(p.Command, " ")
	if strings.HasPrefix(words[0], "/") {
		for end := 1; end <= len(words); end++ {
			program := strings.Join(words[:end], " ")
			if info, err := os.Stat(program); err == nil && !info.IsDir() {
				return filepath.Base(program)
			}
		}
	}
	return filepath.Base(words[0])
}

// nameColumn is the width of the form's executable column.
const nameColumn = 20

// columnName is p's executable, cut to nameColumn.
func columnName(p clickyprocess.Process) string {
	name := []rune(executable(p))
	if len(name) > nameColumn {
		return string(name[:nameColumn-1]) + "…"
	}
	return string(name)
}

// exited reports a process that has exited but not been reaped, which there
// is nothing to attach to in.
func exited(p clickyprocess.Process) bool {
	return p.Command == "<defunct>" || strings.HasPrefix(p.Status, "Z")
}

// shortCommand is p's command line, cut to fit one line of a list.
func shortCommand(p clickyprocess.Process) string {
	if len(p.Command) > 100 {
		return p.Command[:100] + "…"
	}
	return p.Command
}

// attachCandidates are the processes uid runs, but for those excluded:
// those with a telltale agent first, then by executable and pid.
func attachCandidates(processes []clickyprocess.Process, agents map[int]agentclient.Endpoint, excluded []int, uid int) []clickyprocess.Process {
	var candidates []clickyprocess.Process
	for _, p := range processes {
		if !slices.Contains(excluded, p.PID) && p.UID == uid && p.Command != "" && !exited(p) {
			candidates = append(candidates, p)
		}
	}
	slices.SortFunc(candidates, func(a, b clickyprocess.Process) int {
		_, aAgent := agents[a.PID]
		_, bAgent := agents[b.PID]
		switch {
		case aAgent != bAgent && aAgent:
			return -1
		case aAgent != bAgent:
			return 1
		}
		if byName := strings.Compare(executable(a), executable(b)); byName != 0 {
			return byName
		}
		return a.PID - b.PID
	})
	return candidates
}

func agentsByPID(endpoints []agentclient.Endpoint) map[int]agentclient.Endpoint {
	byPID := make(map[int]agentclient.Endpoint, len(endpoints))
	for _, endpoint := range endpoints {
		byPID[endpoint.PID] = endpoint
	}
	return byPID
}

// processChoices are the attach candidates as shell completions: the pid,
// then its executable and command line.
func processChoices(processes []clickyprocess.Process, agents []agentclient.Endpoint, excluded []int, uid int) []string {
	candidates := attachCandidates(processes, agentsByPID(agents), excluded, uid)
	completions := make([]string, len(candidates))
	for i, p := range candidates {
		completions[i] = fmt.Sprintf("%d\t%s · %s", p.PID, executable(p), shortCommand(p))
	}
	return completions
}

// processOptions are the attach candidates as the form lists them: executable,
// pid and command line, which typing filters on, then badges for a telltale
// agent and its runtime, resident memory and CPU.
func processOptions(processes []clickyprocess.Process, agents []agentclient.Endpoint, excluded []int, uid int) []schemaform.Option {
	byPID := agentsByPID(agents)
	candidates := attachCandidates(processes, byPID, excluded, uid)
	options := make([]schemaform.Option, len(candidates))
	for i, p := range candidates {
		pid := strconv.Itoa(p.PID)
		var badges []schemaform.Badge
		if agent, ok := byPID[p.PID]; ok {
			badges = append(badges, schemaform.Badge{Label: "telltale agent", Tone: "success"})
			if runtime := agent.Runtime.Version; runtime != "" {
				badges = append(badges, schemaform.Badge{Label: runtime})
			} else if agent.Runtime.Lang != "" {
				badges = append(badges, schemaform.Badge{Label: agent.Runtime.Lang})
			}
		}
		if p.RSSBytes > 0 {
			badges = append(badges, schemaform.Badge{Label: fmt.Sprintf("%d MiB", p.RSSBytes>>20)})
		}
		if p.CPUPercent >= 1 {
			badges = append(badges, schemaform.Badge{Label: fmt.Sprintf("%.0f%% cpu", p.CPUPercent)})
		}
		options[i] = schemaform.Option{
			Value: pid, Raw: pid, Label: fmt.Sprintf("%-*s %7d  %s", nameColumn, columnName(p), p.PID, p.Command),
			Description: p.Command, Badges: badges,
		}
	}
	return options
}
