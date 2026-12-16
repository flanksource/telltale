package storage

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/flanksource/commons-db/recordstore/recordstoretest"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
)

var _ = Describe("storage inventory", func() {
	It("pins the writer, includes archived copies, and keeps query history after the writer closes", func(ctx context.Context) {
		dataDir := GinkgoT().TempDir()
		service := Service{DataDir: dataDir}
		Expect(service.List(ctx)).To(BeEmpty())
		configured := RecordsPath(filepath.Join(dataDir, TracesDir, "recorded-run"))
		Expect(os.MkdirAll(filepath.Dir(configured), 0755)).To(Succeed())
		backend, err := sqlite.Open(sqlite.Options{Path: configured, Schema: recordstoretest.Schema, SweepInterval: time.Hour, TrackIngestion: true})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(backend.Close)
		_, err = backend.Append(ctx, "sample", recordstoretest.Kind, recordstoretest.SampleRows(1, 2))
		Expect(err).NotTo(HaveOccurred())
		path := backend.Path()
		Expect(backend.Close()).To(Succeed())
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(configured, data, 0600)).To(Succeed())

		closeWriter, err := LeaseWriter(path)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(closeWriter)
		request := WithQuery(ctx)
		ObserveQuery(request, path)
		ObserveQuery(request, path)
		stores, err := service.List(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(stores).To(HaveLen(2))
		Expect(stores[0]).To(MatchFields(IgnoreExtras, Fields{
			"Active": BeTrue(), "Archived": BeFalse(), "RecordCount": HaveValue(Equal(int64(2))), "SizeBytes": HaveValue(BeNumerically(">=", len(data))),
		}))
		Expect(stores[1]).To(MatchFields(IgnoreExtras, Fields{"Active": BeFalse(), "Archived": BeTrue(), "RecordCount": HaveValue(Equal(int64(2)))}))

		Expect(closeWriter()).To(Succeed())
		history, err := service.History(ctx, HistoryOptions{StoreID: stores[0].ID})
		Expect(err).NotTo(HaveOccurred())
		Expect(history.Buckets).To(ContainElement(MatchFields(IgnoreExtras, Fields{"QueryRate": HaveValue(BeNumerically("~", 1.0/60.0, 1e-9))})))
		Expect(history.Buckets).To(ContainElement(MatchFields(IgnoreExtras, Fields{"IngestRate": HaveValue(BeNumerically("~", 2.0/60.0, 1e-9))})))
	})
})
