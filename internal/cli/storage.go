package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/api"
	"github.com/flanksource/telltale/internal/otelreceiver"
	"github.com/flanksource/telltale/internal/storage"
	"github.com/spf13/cobra"
)

func newStorageCommand() *cobra.Command {
	service := storage.Service{ReceiverActive: otelreceiver.Receiving}
	command := &cobra.Command{
		Use: "storage", Short: "Show active and historical record stores", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stores, err := service.List(cmd.Context())
			if err != nil {
				return err
			}
			rows := make([]storageRow, len(stores))
			for i, store := range stores {
				rows[i] = storageRow(store)
			}
			return printStorage(cmd, rows)
		},
	}
	bindDataDir(command.PersistentFlags(), &service.DataDir)
	var options storage.HistoryOptions
	history := &cobra.Command{
		Use: "history <store-id>", Short: "Show ingestion and query rate history", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.StoreID = args[0]
			history, err := service.History(cmd.Context(), options)
			if err != nil {
				return err
			}
			switch clicky.Flags.ResolveFormat() {
			case "json", "yaml":
				return printStorage(cmd, history)
			}
			rows := make([]storageBucket, len(history.Buckets))
			for i, bucket := range history.Buckets {
				rows[i] = storageBucket(bucket)
			}
			return printStorage(cmd, rows)
		},
	}
	history.Flags().StringVar(&options.From, "from", "", "History start (RFC3339)")
	history.Flags().StringVar(&options.Until, "until", "", "History end (RFC3339)")
	command.AddCommand(history)
	return command
}

func printStorage(cmd *cobra.Command, value any) error {
	output, err := clicky.Format(value)
	if err != nil || output == "" {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), strings.TrimRight(output, "\n"))
	return err
}

type storageRow storage.Store

func (storageRow) Columns() []api.ColumnDef {
	return []api.ColumnDef{
		clicky.Column("id").Label("Store ID").Build(),
		clicky.Column("status").Label("Status").Build(),
		clicky.Column("recordCount").Label("Records").Build(),
		clicky.Column("kinds").Label("Kinds").Build(),
		clicky.Column("size").Label("Size").Build(),
		clicky.Column("ingestRate").Label("Rows/s").Build(),
		clicky.Column("queryRate").Label("Queries/s").Build(),
		clicky.Column("error").Label("Diagnostic").Build(),
	}
}

func (r storageRow) Row() map[string]any {
	status := "Historical"
	switch {
	case r.Active:
		status = "Active"
	case r.Archived:
		status = "Archived copy"
	}
	kinds := make([]string, 0, len(r.Kinds))
	for _, kind := range r.Kinds {
		kinds = append(kinds, fmt.Sprintf("%s (%d)", kind.Kind, kind.Count))
	}
	count := "—"
	var size any = "—"
	if r.RecordCount != nil {
		count = strconv.FormatInt(*r.RecordCount, 10)
	}
	if r.SizeBytes != nil {
		size = api.HumanizeBytes(*r.SizeBytes)
	}
	return map[string]any{"id": r.ID, "status": status, "recordCount": count, "kinds": strings.Join(kinds, ", "),
		"size": size, "ingestRate": displayRate(r.IngestRate), "queryRate": displayRate(r.QueryRate), "error": r.Error}
}

type storageBucket storage.Bucket

func (storageBucket) Columns() []api.ColumnDef {
	return []api.ColumnDef{clicky.Column("start").Label("Bucket start (UTC)").Build(), clicky.Column("ingestRate").Label("Rows/s").Build(), clicky.Column("queryRate").Label("Queries/s").Build()}
}

func (b storageBucket) Row() map[string]any {
	return map[string]any{"start": b.Start.Format("2006-01-02 15:04"), "ingestRate": displayRate(b.IngestRate), "queryRate": displayRate(b.QueryRate)}
}

func displayRate(rate *float64) string {
	if rate == nil {
		return "No data"
	}
	return fmt.Sprintf("%.3f", *rate)
}
