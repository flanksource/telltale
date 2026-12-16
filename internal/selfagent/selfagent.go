// Package selfagent runs telltale's own SDK agent inside telltale, so a
// running telltale is inspected with telltale: its SQL, logs, clicky tasks,
// HTTP traffic, stacks and heap.
package selfagent

import (
	"fmt"
	"net/http"
	"os"
	"sync"

	"github.com/flanksource/commons/logger"
	telltale "github.com/flanksource/telltale/sdk"
	_ "github.com/flanksource/telltale/sdk/clicky"
	_ "github.com/flanksource/telltale/sdk/commonsdb"
	_ "github.com/flanksource/telltale/sdk/commonslog"
)

var instrumentTransport sync.Once

// Start starts the agent. defaultOn commands (serve) start it unless
// TELLTALE_AGENT=0; every other command starts it only when TELLTALE_AGENT=1
// or a hub is set with TELLTALE_URL. The returned stop closes the agent.
func Start(defaultOn bool, version string) (stop func(), err error) {
	mode := os.Getenv("TELLTALE_AGENT")
	if mode == "0" || (!defaultOn && mode != "1" && os.Getenv("TELLTALE_URL") == "") {
		return nil, nil
	}
	agent, err := telltale.Start(telltale.Options{Service: "telltale", Version: version})
	if err != nil {
		return nil, fmt.Errorf("start telltale's own agent: %w", err)
	}
	instrumentTransport.Do(telltale.InstrumentDefaultTransport)
	return func() {
		if err := agent.Close(); err != nil {
			logger.Errorf("close telltale's own agent: %v", err)
		}
	}, nil
}

// Handler records the requests next serves for the agent's http and
// http_top probes; it passes them straight through while neither is armed.
func Handler(next http.Handler) http.Handler { return telltale.Handler(next) }
