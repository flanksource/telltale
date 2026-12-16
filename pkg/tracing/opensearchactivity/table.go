package opensearchactivity

import (
	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/api"
	"github.com/flanksource/commons-db/query"
)

func (Row) Columns() []api.ColumnDef {
	columns := query.TableColumnsFor[Row]("state", "description", "elapsedMs", "cpuMs", "memoryBytes", "node", "queryId", "rowsRead", "percentComplete")
	for i := range columns {
		switch columns[i].Name {
		case "description":
			columns[i].Grow, columns[i].MinWidthPixels = true, 160
		case "cpuMs":
			columns[i].Label = "CPU time"
		case "queryId", "node":
			columns[i].MaxWidth = 24
		}
	}
	return columns
}

func (r Row) Row() map[string]any { return query.TableRowFor(r) }

func (r Row) RowDetail() api.Textable { return clicky.Map(r.Row()) }
