package traces

import (
	"context"

	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/opensearchtop"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

func init() {
	MustRegister(Registration{
		Name: opensearchtop.Kind, Title: "OpenSearch top", Summary: "Sample running OpenSearch searches and query progress",
		Description: "Monitor the active searches on a saved connection, watch one opaque query ID, run a saved profile with activity sampling, or follow a Telltale query run that recorded activity.",
		Seams:       []target.Seam{target.Host}, DefaultSeam: target.Host, Armable: true,
		Examples: []Example{
			{Args: "--connection search --duration 1m --top 20", Says: "monitor the twenty longest-running searches"},
			{Args: "--connection search --query-id orders-search", Says: "watch tasks carrying this opaque ID"},
			{Args: "--profile orders", Says: "capture activity while running a saved query profile"},
			{Args: "--run-id dev20261130T123456Z", Says: "replay or follow activity from a Telltale query run"},
		},
		New: func(deps KindDeps) tracing.TracePlugin {
			return opensearchtop.New(opensearchtop.Dependencies{
				Profiles: configProfiles{}, BeforeExecute: deps.BeforeExecute,
				OpenRun: func(ctx context.Context, runID, stream string) (opensearchtop.RunSource, error) {
					return openSearchActivityRun(ctx, deps.DataDir, runID, stream)
				},
			})
		},
	})
}
