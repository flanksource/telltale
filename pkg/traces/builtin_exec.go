package traces

import (
	"github.com/flanksource/telltale/internal/gooverlay"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/exec"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

func init() {
	MustRegister(Registration{Name: exec.Kind, Title: "Executions", Summary: "Record observed command executions", Description: "Records Clicky executions in telltale itself or an instrumented agent, including output tails and environment variable names. The proxy seam records every command of a go run or go test through its os/exec, without output tails.", Examples: []Example{{Args: "--pid 1234 --name git --duration 1m", Says: "record git executions from the agent in process 1234"}, {Args: "--seam proxy -- go run ./cmd/server", Says: "record every command a Go program runs"}}, Seams: []target.Seam{target.Self, target.Agent, target.Proxy}, DefaultSeam: target.Self, Armable: true, Exports: []string{gooverlay.SocketEnv}, New: func(KindDeps) tracing.TracePlugin { return exec.NewKind(nil) }})
}
