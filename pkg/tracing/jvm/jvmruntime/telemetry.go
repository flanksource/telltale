package jvmruntime

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/flanksource/clicky/api"
)

const TelemetryOp = "jvm.telemetry"

type Telemetry struct {
	CapturedAt   time.Time              `json:"capturedAt"`
	Applications []TelemetryApplication `json:"applications"`
	raw          json.RawMessage
}

type TelemetryApplication struct {
	Loader string `json:"loader"`
	Label  string `json:"label"`
	Status struct {
		Armed           bool   `json:"armed"`
		Mode            string `json:"mode"`
		OtelMode        string `json:"otelMode"`
		SeriesCount     int    `json:"seriesCount"`
		Errors          int64  `json:"errors"`
		AbandonedFrames int64  `json:"abandonedFrames"`
		Overflow        int64  `json:"overflow"`
		LastError       string `json:"lastError"`
	} `json:"status"`
	Histograms []TelemetryHistogram `json:"histograms"`
}

type TelemetryHistogram struct {
	Name       string            `json:"name"`
	Labels     map[string]string `json:"labels"`
	Count      int64             `json:"count"`
	SumSeconds float64           `json:"sumSeconds"`
	Buckets    map[string]int64  `json:"buckets"`
}

type TelemetryBucket struct {
	Bound string
	Count int64
	limit float64
}

func (h TelemetryHistogram) BucketRows() ([]TelemetryBucket, error) {
	rows := make([]TelemetryBucket, 0, len(h.Buckets))
	for bound, count := range h.Buckets {
		limit, err := strconv.ParseFloat(bound, 64)
		if err != nil || math.IsNaN(limit) || limit < 0 || math.IsInf(limit, 1) && bound != "+Inf" || count < 0 || count > h.Count {
			return nil, fmt.Errorf("invalid %s histogram bucket %q: %d", h.Name, bound, count)
		}
		rows = append(rows, TelemetryBucket{Bound: bound, Count: count, limit: limit})
	}
	slices.SortFunc(rows, func(a, b TelemetryBucket) int {
		if a.limit < b.limit {
			return -1
		}
		if a.limit > b.limit {
			return 1
		}
		return 0
	})
	for i := 1; i < len(rows); i++ {
		if rows[i].Count < rows[i-1].Count {
			return nil, fmt.Errorf("%s histogram buckets are not cumulative", h.Name)
		}
	}
	return rows, nil
}

// DecodeTelemetry checks the required fields in the agent's native telemetry.
func DecodeTelemetry(raw json.RawMessage) (Telemetry, error) {
	snapshot, err := decodeObject[Telemetry](TelemetryOp, raw, "capturedAt", "applications")
	if err != nil {
		return Telemetry{}, err
	}
	if snapshot.CapturedAt.IsZero() {
		return Telemetry{}, fmt.Errorf("native telemetry requires a capture time")
	}
	for _, application := range snapshot.Applications {
		if application.Loader == "" || application.Status.Mode == "" || application.Histograms == nil {
			return Telemetry{}, fmt.Errorf("native telemetry requires loader, status mode and histograms for every application")
		}
		for _, histogram := range application.Histograms {
			infinity, exists := histogram.Buckets["+Inf"]
			if histogram.Name == "" || histogram.Labels == nil || histogram.Count < 0 || histogram.SumSeconds < 0 || !exists || infinity != histogram.Count {
				return Telemetry{}, fmt.Errorf("invalid %s native telemetry histogram", histogram.Name)
			}
		}
	}
	snapshot.raw = slices.Clone(raw)
	return snapshot, nil
}

// MarshalJSON retains extension fields supplied by the instrumented application.
func (t Telemetry) MarshalJSON() ([]byte, error) {
	if t.raw != nil {
		return t.raw.MarshalJSON()
	}
	type wireTelemetry Telemetry
	return json.Marshal(wireTelemetry(t))
}

func (t Telemetry) Pretty() api.Text {
	text := api.Text{}.Append("JVM telemetry", "font-bold").Append(fmt.Sprintf(" · %d applications", len(t.Applications)), "text-muted")
	for _, application := range t.Applications {
		text = text.NewLine().Append(application.Loader, "font-mono").Append(" "+application.Label).
			Append(fmt.Sprintf(" · %s · %d histograms", application.Status.Mode, len(application.Histograms)), "text-muted")
	}
	return text
}
