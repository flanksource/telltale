package traceui

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/flanksource/commons-db/recordstore/sampleframe"
	"github.com/flanksource/telltale/internal/terminalui"
)

func openSearchTopSummary(frame sampleframe.Frame, width int) []string {
	var parts []string
	state, _ := frame.Summary["state"].(string)
	metrics, _ := frame.Summary["clusterMetrics"].(map[string]any)
	cluster, _ := metrics["cluster"].(string)
	status, _ := metrics["status"].(string)
	if cluster != "" {
		parts = append(parts, cluster)
	}
	healthStyle := openSearchStatusStyle(status)
	if status != "" {
		parts = append(parts, healthStyle.Render(status))
	}
	if state != "" {
		parts = append(parts, "Query "+openSearchStatusStyle(state).Render(state))
	} else {
		parts = append(parts, fmt.Sprintf("Active searches %d", frame.Observed))
	}
	if queue, ok := metrics["searchQueue"].(float64); ok {
		parts = append(parts, fmt.Sprintf("Peak search queue %.0f", queue))
	}
	lines := []string{strings.Join(parts, " · ")}
	barWidth := max(4, min(60, width/3, width-26))
	for _, metric := range []struct {
		key, label string
		style      lipgloss.Style
	}{
		{"activeShardsPercent", "Active shards", healthStyle},
		{"heapPercent", "Peak node heap", terminalui.Memory},
		{"cpuPercent", "Peak node CPU", terminalui.CPU},
	} {
		if value, ok := metrics[metric.key].(float64); ok {
			percent := strings.TrimSuffix(strconv.FormatFloat(value, 'f', 1, 64), ".0")
			bar := terminalui.Bar(barWidth, []terminalui.Share{{Percent: value, Style: metric.style}})
			lines = append(lines, fmt.Sprintf("%s %s %s%%", metric.label, bar, percent))
		}
	}
	return lines
}

func openSearchStatusStyle(state string) lipgloss.Style {
	switch state {
	case "green", "completed":
		return terminalui.Memory
	case "yellow", "cancelled", "task not observed":
		return terminalui.Status
	case "red", "failed", "monitoring failed":
		return terminalui.Kernel
	case "running", "starting", "between pages":
		return terminalui.CPU
	default:
		return terminalui.Muted
	}
}
