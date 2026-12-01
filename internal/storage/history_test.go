package storage

import (
	"testing"
	"time"

	"github.com/flanksource/commons-db/recordstore/sqlite"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestStorage(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Storage Suite")
}

var _ = Describe("storage rates", func() {
	minute := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)

	It("averages over completed observed minutes and distinguishes idle from missing", func() {
		activity := sqlite.Activity{Since: minute, Minutes: []sqlite.ActivityMinute{{Start: minute, Count: 120}}}
		Expect(rollingRate(activity, minute.Add(-3*time.Minute), minute)).To(BeNil())
		Expect(rollingRate(activity, minute.Add(-3*time.Minute), minute.Add(2*time.Minute))).To(HaveValue(BeNumerically("==", 1)))
		Expect(rollingRate(activity, minute.Add(time.Minute), minute.Add(2*time.Minute))).To(HaveValue(BeZero()))
		Expect(rollingRate(sqlite.Activity{}, minute, minute.Add(time.Minute))).To(BeNil())
	})

	It("ends default historical ranges at the end of the last observed minute", func() {
		from, until, err := historyRange(HistoryOptions{}, minute.AddDate(0, 0, 2), minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(until).To(Equal(minute.Add(time.Minute)))
		Expect(until.Sub(from)).To(Equal(time.Hour))
		_, _, err = historyRange(HistoryOptions{From: "yesterday"}, minute, time.Time{})
		Expect(err).To(MatchError(ErrRange))
	})
})
