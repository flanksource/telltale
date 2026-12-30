package cli

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	flagmeta "github.com/flanksource/clicky/flags"
	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/traces"
	"github.com/flanksource/telltale/pkg/tracing/target"
	"github.com/spf13/cobra"
)

// targets title each traces.Target's kinds, in the order help lists them.
var targets = []struct {
	target target.Seam
	title  string
	says   string
}{
	{target.Proxy, "Kinds a command is pointed at",
		"The command is started with the variables the capture exports. They cannot attach to a running process."},
	{target.Process, "Kinds that observe a process tree",
		"They observe telltale's own tree, which holds the command, or the process --pid attaches to."},
	{target.Agent, "Kinds read through an agent",
		"They arm a probe in a process that embeds a telltale agent: the process --pid names, or the connected agents --selector matches."},
	{target.Self, "Kinds that record telltale itself",
		"They record telltale's own sources while the run lasts, nothing of the command."},
	{target.Host, "Kinds that observe the whole host",
		"They record the host's processes or the services it reaches, such as metrics endpoints: run alone they need no command and run until Ctrl+C or --duration."},
	{target.Connection, "Kinds that observe a database connection", "They observe the configured database without requiring a local process or command."},
}

func targetOf(target target.Seam) (string, string) {
	for _, entry := range targets {
		if entry.target == target {
			return entry.title, entry.says
		}
	}
	panic(fmt.Sprintf("trace target %q has no help", target))
}

func kindNameWidth() int {
	width := 0
	for _, registration := range traces.Registrations() {
		width = max(width, len(registration.Name))
	}
	return width
}

func runHelp(cmd *cobra.Command) helpText {
	h := newHelp("Trace a command, or a running process, with one trace kind.").
		section("Usage").
		command("telltale run <kind> [flags] -- command [args...]", "start the command and trace it").
		command("telltale run <kind> [flags] --pid PID", "attach to a running process until Ctrl+C, --duration, or it exits").
		command("telltale run --definition <name|file.yaml> [flags] [-- command [args...] | --pid PID]", "arm a trace definition's captures; neither command nor pid is a host run")
	width := kindNameWidth()
	for _, entry := range targets {
		h = h.section(entry.title).paragraph(entry.says)
		for _, registration := range traces.Registrations() {
			if slices.Contains(registration.Seams, entry.target) {
				h = h.term(registration.Name, registration.Summary, width)
			}
		}
	}
	h = h.section("Presets").paragraph("Named runs of several kinds, each its own command:")
	builtins, err := definition.Builtins()
	if err != nil {
		panic(err)
	}
	for _, def := range builtins {
		h = h.term("telltale "+def.Name, def.Summary(), width)
	}
	return h.section("Examples").
		command("telltale run http --seam proxy --mode mitm -- curl -sS https://example.com", "decrypt and record a request").
		command("telltale run process --pid 1234 --facets sockets --duration 1m", "sample a running process for a minute").
		command("telltale run stacks --every 10s -- ./server", "dump a server's stacks every 10 seconds").
		section("See also").
		command("telltale run <kind> --help", "a kind's params, exports and examples").
		command("telltale trace run --help", "arm several kinds around one command").
		command("telltale trace list", "the runs recorded").
		flags(cmd)
}

func kindHelp(cmd *cobra.Command, registration traces.Registration) helpText {
	title, says := targetOf(registration.DefaultSeam)
	h := newHelp(registration.Summary + ".").
		section("Description").paragraph(registration.Description).
		section("Usage")
	if registration.DefaultSeam == target.Host || registration.DefaultSeam == target.Connection {
		h = h.command("telltale run "+registration.Name+" [flags]", "")
	}
	h = h.command("telltale run "+registration.Name+" [flags] -- command [args...]", "")
	if registration.DefaultSeam != target.Proxy && registration.DefaultSeam != target.Connection {
		h = h.command("telltale run "+registration.Name+" [flags] --pid PID", "")
	}
	h = h.section("Target: " + title).paragraph(says)
	if seam := cmd.Flags().Lookup("seam"); seam != nil {
		h = h.paragraph("Default seam: " + seam.DefValue + ". Supported seams: " + strings.Join(flagmeta.AllowedValues(seam), ", ") + ".")
	}
	if len(registration.Exports) > 0 {
		h = h.section("Exports").paragraph(strings.Join(registration.Exports, " "))
	}
	if registration.Checkpoint != nil {
		checkpoint, err := json.Marshal(registration.Checkpoint)
		if err != nil {
			panic(fmt.Sprintf("trace kind %s checkpoint params: %v", registration.Name, err))
		}
		h = h.section("Checkpoints").
			paragraph("Read every --every, and once as an attached run stops, with " + string(checkpoint) + ".")
	}
	h = h.section("Examples")
	for _, example := range registration.Examples {
		h = h.command("telltale run "+registration.Name+" "+example.Args, example.Says)
	}
	return h.section("See also").
		command("telltale run --help", "every trace kind").
		command("telltale trace list --kind "+registration.Name, "the runs that armed it").
		flags(cmd)
}

func traceRunHelp(cmd *cobra.Command, kinds *kindSelection) helpText {
	h := newHelp("Run a command under trace, recording its traffic and process tree into the data dir.").
		section("Usage").
		command("telltale trace run [--<kind>…] [--trace kind:{json}…] -- command [args...]", "").
		section("How it works").
		paragraph("Each --<kind> flag and each --trace arms a capture before the command starts. With no flags, commands outside the Go overlay use the HTTP proxy.").
		paragraph("By default go run and go test record child commands, outbound net/http client requests without bodies or query strings, database/sql statements without bound arguments, and a heap profile at exit. Use --every for periodic profiles. Naming captures keeps exec and selects the other captures. Use --no-go-overlay to disable instrumentation. Go cannot overlay a toolchain downloaded into the module cache.").
		paragraph("The process tree under telltale, which holds the command, is always recorded with its samples and stacks.").
		paragraph("Everything is kept in a store at <data-dir>/traces/<run id> (--data-dir defaults to $XDG_CACHE_HOME/telltale or the OS cache dir); the newest 20 runs are kept.").
		paragraph("The command's exit code is the run's: a command that fails fails trace run.")
	return kindFlagTerms(h, kinds).section("Examples").
		command("telltale trace run -- curl -sS https://example.com", "record the tunnel to example.com through the HTTP proxy").
		command("telltale trace run --http-proxy --process -- ./server", "record a server's HTTP through the proxy and its process resources").
		command("telltale trace run --http-proxy-mode mitm -- curl -sS https://example.com", "decrypt and record the exchange in full").
		command(`telltale trace run --http-proxy --trace 'pg_proxy:{"env":"ORDERS_DB_URL"}' -- go test ./...`, "record the tests' HTTP and SQL").
		command("telltale trace run --facets -- make build", "record every process's open files, sockets and environment").
		section("See also").
		command("telltale trace attach --help", "several kinds of a running process").
		command("telltale run <kind> --help", "one kind, its params as flags").
		command("telltale trace list --status failed --since 2h", "the runs recorded").
		command("telltale records spans --run receiver --filter service=checkout", "the spans telltale serve --otlp received").
		command("telltale serve", "browse the runs in the web UI").
		flags(cmd)
}

func profileHelp(cmd *cobra.Command) helpText {
	return newHelp("Show why a running process is hot: its functions ranked by the CPU they use.").
		section("Usage").
		command("telltale profile [flags] PID", "").
		section("How it works").
		paragraph("Profiles the process once, from the best source it has, and says which that was and why each better one was unavailable:").
		term("agent", "a CPU profile from the telltale agent it embeds", 9).
		term("gops", "a 30s CPU profile from the gops agent of a Go process", 9).
		term("jfr", "a Flight Recorder recording of a JVM; needs --attach", 9).
		term("inspector", "V8's CPU profile of a Node.js process; needs --attach", 9).
		term("py-spy", "py-spy, when it is on PATH, for a Python process", 9).
		term("rbspy", "rbspy, when it is on PATH, for a Ruby process", 9).
		term("perf", "Linux perf, for any process you may inspect", 9).
		term("native", "macOS's sample, for any process you may inspect", 9).
		paragraph("agent, gops and perf measure CPU time. The others sample by the clock and leave out what they know to be idle, which the report says. perf and native name compiled code, not the functions of an interpreter or a JIT. Names come only from the build the process runs, not from another now at its path.").
		section("What it does to the process").
		paragraph("By default the process is only read. --attach also allows the sources that change it while they profile, and undoes it after, on Ctrl-C too:").
		term("jfr", "records in the JVM, which slows it by a few percent; the recorder stays loaded, recording nothing", 9).
		term("inspector", "sends SIGUSR1, which opens the debugger on 127.0.0.1:9229, where any local program can run code in the process until the profile ends; Node.js prints so on its stderr", 9).
		term("strace", "with --syscalls, stops the process at every system call, which can slow it many times over", 9).
		paragraph("Nothing is recorded in the data dir.").
		section("System calls").
		paragraph("--syscalls ranks the system calls the process makes instead: how often, the total and average time in each, and its errors. The time includes waiting, so a blocking call such as epoll_wait or futex at the top is not CPU use. On Linux they come from perf trace, which needs the kernel's tracepoints readable, else with --attach from strace. On macOS only dtrace counts them, as root, which telltale does not run.").
		section("Examples").
		command("telltale profile 1234", "what process 1234 is busy with").
		command("telltale profile 1234 --attach", "a JVM's or Node.js's own functions").
		command("telltale profile 1234 --syscalls", "the system calls it makes, on Linux").
		command("telltale profile 1234 --seconds 10 --format json", "a longer look, as JSON").
		section("See also").
		command("telltale ps PID", "record the process tree's CPU, memory and IO").
		command("telltale gops PID", "record a Go process's goroutines and heap").
		flags(cmd)
}

func traceAttachHelp(cmd *cobra.Command, kinds *kindSelection) helpText {
	h := newHelp("Attach several trace kinds to a running process, recording into the data dir.").
		section("Usage").
		command("telltale trace attach [--<kind>…] [--trace kind:{json}…] PID|NAME", "").
		command("telltale trace attach [--<kind>…] -i", "choose the process from a list").
		section("How it works").
		paragraph("Each --<kind> flag, and each --trace, arms one capture of the process: through the telltale agent it embeds, or by observing it. Name at least one.").
		paragraph("The process is a pid, or a name: the one process whose executable has it, else the one whose command line holds it, ignoring case. A name several processes match lists them. -i, like tab completion, lists your processes to choose from.").
		paragraph("The process's tree is always recorded. The run lasts until Ctrl+C, --duration, or the process exits, and is kept in a store at <data-dir>/traces/<run id>.")
	return kindFlagTerms(h, kinds).section("Examples").
		command("telltale trace attach --sql --http --llm --duration 1m orders-api", "a Go process's SQL, HTTP and LLM calls through its telltale agent, by name").
		command("telltale trace attach --logs --sql-min-duration 50ms 4242", "its logs and its statements that ran at least 50ms").
		command("telltale trace attach --stacks --process --every 10s 4242", "its stacks and resources every 10 seconds").
		section("See also").
		command("telltale trace run --help", "several kinds of a command telltale starts").
		command("telltale run --definition <name|file.yaml> --pid 4242", "the captures a trace definition names").
		command("telltale agents list", "the processes that embed a telltale agent").
		flags(cmd)
}

// kindFlagTerms is the kinds section of a trace command: each kind's --<kind>
// flag and the --<kind>-<param> flags that arm it with params.
func kindFlagTerms(h helpText, selection *kindSelection) helpText {
	h = h.section("Trace kinds").
		paragraph("Arm one with its flag at its defaults, or with params by its param flags, such as --http-proxy-mode mitm, or as --trace 'kind:{\"param\": value}'.")
	width := kindNameWidth() + len("--")
	for _, kind := range selection.kinds {
		h = h.term("--"+kindFlagName(kind.registration.Name), kind.registration.Summary, width)
		var params []string
		for _, param := range kind.params.bound {
			usage := "--" + param.flag.Name + " " + describeType(param.schema)
			if choices := paramChoices(param.schema); len(choices) > 0 {
				usage += " (" + strings.Join(choices, "|") + ")"
			}
			params = append(params, usage)
		}
		if len(params) > 0 {
			h = helpText{h.Append(strings.Repeat(" ", width+4)).Append(strings.Join(params, ", "), codeStyle).NewLine()}
		}
	}
	return h
}

func presetHelp(cmd *cobra.Command, def *definition.TraceDefinition) helpText {
	h := newHelp(def.Summary()+".").
		section("Description").paragraph(def.Spec.Description).
		section("Usage").
		command("telltale "+def.Name+" [flags] PID", "attach to a running process until Ctrl+C, --duration, or it exits").
		command("telltale "+def.Name+" [flags] -- command [args...]", "start the command and trace it").
		section("Arms")
	entries := definition.Walk(&def.Spec)
	if len(entries) == 0 {
		h = h.paragraph("The run's own process trace: its tree, samples and stacks.")
	}
	width := kindNameWidth()
	for _, entry := range entries {
		registration, err := traces.Registered(entry.Kind)
		if err != nil {
			panic(err)
		}
		h = h.term(entry.Kind, registration.Summary, width)
	}
	if def.Tree().Facets {
		h = h.paragraph("Every process's open files, sockets, ports, connections and environment.")
	}
	if def.Spec.Every != "" {
		h = h.paragraph(fmt.Sprintf("Checkpoints are read every %s unless --every says otherwise.", def.Spec.Every))
	}
	examples, err := def.Examples()
	if err != nil {
		panic(err)
	}
	h = h.section("Examples")
	for _, example := range examples {
		h = h.command("telltale "+def.Name+" "+example.Args, example.Says)
	}
	return h.section("See also").
		command("telltale run --help", "every trace kind, one at a time").
		command("telltale trace list -q pid", "the attached runs recorded").
		flags(cmd)
}
