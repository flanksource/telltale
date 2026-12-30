package exec

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"

	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/seam"
)

func serveProxy(ctx context.Context, name string, out tracing.Emitter[ExecRecord]) error {
	return seam.ServeOverlay(ctx, out, func(raw json.RawMessage) error {
		var record ExecRecord
		if err := json.Unmarshal(raw, &record.Record); err != nil {
			return err
		}
		if match, _ := filepath.Match(name, filepath.Base(record.Name)); !match {
			return nil
		}
		for i, arg := range record.Args {
			record.Args[i] = urlUserInfo.ReplaceAllString(arg, "$1")
		}

		out.TryEmit(record)
		return nil
	})
}

// urlUserInfo is a URL's credentials: masking keeps the user name, which is
// where a Git token often is.
var urlUserInfo = regexp.MustCompile(`(://)[^/\s@]+@`)
