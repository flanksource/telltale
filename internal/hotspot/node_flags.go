package hotspot

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	clickyprocess "github.com/flanksource/clicky/process"
	psprocess "github.com/shirou/gopsutil/v4/process"
)

// inspectorPort is where Node.js opens its debugger when nothing says where.
const inspectorPort = 9229

// debuggerSettings are where a Node.js process has its debugger: started with
// it open, or, when it is not, the port SIGUSR1 opens it on.
type debuggerSettings struct {
	started bool
	port    int
}

// nodeDebugger reads the settings pid was started with, from NODE_OPTIONS
// and then its command line, which Node.js lets override them.
func nodeDebugger(ctx context.Context, pid int) (debuggerSettings, error) {
	environment, err := clickyprocess.Environment(ctx, pid, clickyprocess.EnvironmentOptions{Keys: []string{"NODE_OPTIONS"}})
	if err != nil {
		return debuggerSettings{}, fmt.Errorf("read NODE_OPTIONS of process %d: %w", pid, err)
	}
	arguments, err := (&psprocess.Process{Pid: int32(pid)}).CmdlineSliceWithContext(ctx)
	if err != nil {
		return debuggerSettings{}, fmt.Errorf("read the command line of process %d: %w", pid, err)
	}
	return parseDebugger(append(strings.Fields(environment["NODE_OPTIONS"]), arguments...)), nil
}

var (
	inspectFlag     = regexp.MustCompile(`^--inspect(?:-brk|-wait)?(?:=(.*))?$`)
	inspectPortFlag = regexp.MustCompile(`^--(?:inspect|debug)-port(?:=(.*))?$`)
	portValue       = regexp.MustCompile(`(?:^|:)(\d+)$`)
)

// parseDebugger reads the debugger's flags out of arguments. One of the
// script's own that looks like them only moves where a debugger is looked for:
// it is used if the process listens there and it answers as one.
func parseDebugger(arguments []string) debuggerSettings {
	settings := debuggerSettings{port: inspectorPort}
	for i, argument := range arguments {
		var value string
		if flag := inspectFlag.FindStringSubmatch(argument); flag != nil {
			settings.started, value = true, flag[1]
		} else if flag := inspectPortFlag.FindStringSubmatch(argument); flag != nil {
			if value = flag[1]; value == "" && i+1 < len(arguments) {
				value = arguments[i+1]
			}
		}
		// A value of a host alone leaves the port as it is.
		if port := portValue.FindStringSubmatch(value); port != nil {
			if number, err := strconv.Atoi(port[1]); err == nil {
				settings.port = number
			}
		}
	}
	return settings
}
