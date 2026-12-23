package hotspot

import (
	"fmt"
	"strings"

	"github.com/flanksource/clicky/api"
	"github.com/flanksource/telltale/pkg/tracing"
)

const muted = "text-muted"

// Pretty is the source used and why better ones were not, the CPU the process
// used, its functions ranked, then its hottest stacks.
func (r Result) Pretty() api.Text {
	t := r.heading()
	if len(r.Waiting) > 0 {
		t = t.NewLine().Append("  Left out: "+r.idle(), muted)
	}
	if len(r.Functions) == 0 {
		return t.NewLine().NewLine().Append(r.nothing())
	}
	t = t.NewLine().NewLine().Append("Hottest functions", "font-bold").Append(" (self: in it alone; total: with what it called)", muted).
		NewLine().Add(api.NewTableFrom(r.Functions))
	for _, function := range r.Functions {
		if function.MayWait {
			t = t.NewLine().Append("* a call that may wait as well as work, so some of its samples may be idle", muted)
			break
		}
	}
	if len(r.Stacks) > 0 {
		t = t.NewLine().NewLine().Append("Hottest stacks", "font-bold")
	}
	for _, stack := range r.Stacks {
		t = t.NewLine().Append(fmt.Sprintf("  %.1f%% ", stack.Percent), "font-bold").Add(tracing.PrettySampleValue(stack.Value, r.Unit))
		for _, frame := range stack.Frames {
			t = t.NewLine().Append("    ").Add(frame.Pretty())
		}
	}
	return t
}

// heading is the process, the source read and why better ones were not.
func (r Run) heading() api.Text {
	t := api.Text{}.Append(fmt.Sprintf("pid %d", r.PID), "font-bold").
		Append(fmt.Sprintf("%s · %s for %ds · %s", r.language(), sourceTitle(r.Source), r.Seconds, r.usage()))
	for _, refusal := range r.Unavailable {
		t = t.NewLine().Append(fmt.Sprintf("  not from %s: %s", sourceTitle(refusal.Source), refusal.Reason), muted)
	}
	if r.Caveat != "" {
		t = t.NewLine().Append("  "+r.Caveat, "text-yellow-600")
	}
	for _, note := range r.Notes {
		t = t.NewLine().Append("  "+note, "text-yellow-600")
	}
	return t
}

var sourceTitles = map[string]string{
	"agent": "telltale agent CPU profile", "gops": "gops CPU profile", "native": "native stack sampler",
	"jfr": "Java Flight Recorder", "inspector": "Node.js inspector CPU profile",
}

func sourceTitle(source string) string {
	if title, ok := sourceTitles[source]; ok {
		return title
	}
	return source
}

// nothing says why no function is ranked: the process was idle, or was busy
// where its profile could not tell work from waiting.
func (r Result) nothing() string {
	const idlePercent = 1
	if r.CPUPercent != nil && *r.CPUPercent < idlePercent {
		return "Nothing was on CPU: the process was idle while it was profiled."
	}
	return "No sample was of a call on CPU, yet the process may not have been idle: " + r.usage() + "."
}

func (r Run) language() string {
	if r.Runtime == "" {
		return ""
	}
	return " · " + r.Runtime
}

func (r Run) usage() string {
	if r.CPUPercent == nil {
		return "CPU use unknown: " + r.CPUError
	}
	return fmt.Sprintf("used %.1f%% of a core", *r.CPUPercent)
}

func (r Result) idle() string {
	const shown = 4
	var parts []string
	rest := 0
	for i, wait := range r.Waiting {
		if i < shown {
			parts = append(parts, fmt.Sprintf("%s %d", wait.Func, wait.Samples))
		} else {
			rest += wait.Samples
		}
	}
	if rest > 0 {
		parts = append(parts, fmt.Sprintf("others %d", rest))
	}
	return strings.Join(parts, ", ") + " samples"
}

func (Hot) Columns() []api.ColumnDef {
	return []api.ColumnDef{
		api.Column("selfPercent").Label("Self %").Build(), api.Column("self").Label("Self").Build(),
		api.Column("totalPercent").Label("Total %").Build(),
		api.Column("func").Label("Function").Build(), api.Column("binary").Label("In").Build(),
	}
}

func (h Hot) Row() map[string]any {
	name := h.Func
	if h.MayWait {
		name += " *"
	}
	where := h.Binary
	if where == "" {
		where = h.File
	}
	return map[string]any{
		"selfPercent": fmt.Sprintf("%.1f", h.SelfPercent), "self": tracing.PrettySampleValue(h.Self, h.unit),
		"totalPercent": fmt.Sprintf("%.1f", h.TotalPercent), "func": name, "binary": where,
	}
}
