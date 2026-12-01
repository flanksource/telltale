package snapshot

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"

	"github.com/flanksource/telltale/pkg/tracing/jvm/jvmruntime"
)

//go:embed telemetry.html
var telemetryPage string

var telemetryTemplate = template.Must(template.New("telemetry").Parse(telemetryPage))

func addTelemetryReport(result *Result) {
	data, ok := result.Files["telemetry.json"]
	var page []byte
	var err error
	if !ok {
		err = fmt.Errorf("telemetry.json is unavailable; see its collector outcome")
	} else {
		page, err = telemetryHTML(data)
	}
	result.add("telemetry.html", page, err)
}

func telemetryHTML(data []byte) ([]byte, error) {
	snapshot, err := jvmruntime.DecodeTelemetry(data)
	if err != nil {
		return nil, err
	}
	var escaped bytes.Buffer
	json.HTMLEscape(&escaped, data)
	var output bytes.Buffer
	err = telemetryTemplate.Execute(&output, struct {
		jvmruntime.Telemetry
		JSON template.JS
	}{snapshot, template.JS(escaped.String())})
	return output.Bytes(), err
}
