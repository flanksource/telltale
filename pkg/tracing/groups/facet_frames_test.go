package groups_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func openFile(fd int) clickyprocess.Descriptor {
	return clickyprocess.Descriptor{FD: fmt.Sprintf("%dr", fd), Type: "REG", Name: fmt.Sprintf("/work/acme/file-%d", fd)}
}

func openFiles(from, to int) []clickyprocess.Descriptor {
	rows := []clickyprocess.Descriptor{}
	for fd := from; fd < to; fd++ {
		rows = append(rows, openFile(fd))
	}
	return rows
}

var listening = clickyprocess.Descriptor{FD: "7u", Type: "IPv4", Name: "localhost:8080", Protocol: "TCP", State: "LISTEN", LocalAddr: "127.0.0.1:8080", Port: 8080}

func readingOf(at time.Time, files []clickyprocess.Descriptor, sockets ...clickyprocess.Descriptor) *groups.DescriptorReading {
	return &groups.DescriptorReading{ReadAt: at, Facets: map[string][]clickyprocess.Descriptor{
		process.FacetOpenFiles: files, process.FacetSockets: sockets, process.FacetPorts: sockets, process.FacetConnections: {},
	}}
}

// replay applies frames as the webapp's reducer does, so a test compares what a
// follower ends up holding against the reading it was sent.
func replay(held map[string][]clickyprocess.Descriptor, frames []groups.FacetFrame) map[string][]clickyprocess.Descriptor {
	for _, frame := range frames {
		if frame.Op == groups.FacetFrameReset {
			held = map[string][]clickyprocess.Descriptor{}
		}
		for facet, rows := range frame.Removed {
			for _, row := range rows {
				for index, kept := range held[facet] {
					if kept == row {
						held[facet] = append(held[facet][:index:index], held[facet][index+1:]...)
						break
					}
				}
			}
		}
		for facet, rows := range frame.Rows {
			held[facet] = append(held[facet], rows...)
		}
	}
	return held
}

func sameRows(held, want map[string][]clickyprocess.Descriptor) {
	GinkgoHelper()
	for _, facet := range process.Facets {
		Expect(held[facet]).To(ConsistOf(want[facet]), facet)
	}
}

var _ = Describe("FacetFollower", func() {
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	header := groups.FacetsHeader{PID: 42, Key: "42@1", Name: "acme"}

	It("sends a first reading as a reset and pages of at most PageSize rows, the last complete", func() {
		follower := groups.FacetFollower{PageSize: 4}
		reading := readingOf(at, openFiles(0, 9), listening)

		frames := follower.Next(header, reading)

		Expect(frames).To(HaveLen(3), "9 open files and a socket and a port are 11 rows")
		Expect(frames[0].Op).To(Equal(groups.FacetFrameReset))
		Expect(frames[0].Header).To(Equal(&header))
		Expect(frames[0].Counts).To(Equal(map[string]int{process.FacetOpenFiles: 9, process.FacetSockets: 1, process.FacetPorts: 1, process.FacetConnections: 0}))
		for index, frame := range frames {
			rows := 0
			for _, list := range frame.Rows {
				rows += len(list)
			}
			Expect(rows).To(BeNumerically("<=", 4))
			Expect(frame.Complete).To(Equal(index == len(frames)-1))
			if index > 0 {
				Expect(frame.Op).To(Equal(groups.FacetFramePage))
			}
		}
		sameRows(replay(nil, frames), reading.Facets)
	})

	It("sends nothing for the reading it already holds, and a header-only delta when only the header changed", func() {
		follower := groups.FacetFollower{PageSize: 100}
		reading := readingOf(at, openFiles(0, 3))
		follower.Next(header, reading)

		Expect(follower.Next(header, reading)).To(BeEmpty())

		renamed := header
		renamed.Name = "acme-renamed"
		frames := follower.Next(renamed, reading)
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Op).To(Equal(groups.FacetFrameDelta))
		Expect(frames[0].Header).To(Equal(&renamed))
		Expect(frames[0].Rows).To(BeEmpty())
		Expect(frames[0].Removed).To(BeEmpty())
	})

	It("sends a small change as a delta of the rows added and removed, counting a repeated row once per occurrence", func() {
		follower := groups.FacetFollower{PageSize: 100}
		repeated := openFile(99)
		first := readingOf(at, append(openFiles(0, 10), repeated, repeated))
		held := replay(nil, follower.Next(header, first))
		second := readingOf(at.Add(time.Second), append(openFiles(1, 11), repeated))

		frames := follower.Next(header, second)

		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Op).To(Equal(groups.FacetFrameDelta))
		Expect(frames[0].Header).To(BeNil())
		Expect(frames[0].Removed[process.FacetOpenFiles]).To(ConsistOf(openFile(0), repeated))
		Expect(frames[0].Rows[process.FacetOpenFiles]).To(ConsistOf(openFile(10)))
		sameRows(replay(held, frames), second.Facets)
	})

	It("resets instead when more than half of the new reading changed", func() {
		follower := groups.FacetFollower{PageSize: 100}
		follower.Next(header, readingOf(at, openFiles(0, 10)))
		next := readingOf(at.Add(time.Second), openFiles(8, 18))

		frames := follower.Next(header, next)

		Expect(frames[0].Op).To(Equal(groups.FacetFrameReset))
		sameRows(replay(nil, frames), next.Facets)
	})
})

var _ = Describe("PageFacet", func() {
	reading := readingOf(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC), openFiles(0, 5))

	DescribeTable("pages a facet", func(offset, limit int, want []clickyprocess.Descriptor) {
		page, err := groups.PageFacet(reading, process.FacetOpenFiles, offset, limit)
		Expect(err).NotTo(HaveOccurred())
		Expect(page).To(Equal(groups.FacetPage{Facet: process.FacetOpenFiles, ReadAt: reading.ReadAt, Offset: offset, Total: 5, Rows: want}))
	},
		Entry("from the start", 0, 2, openFiles(0, 2)),
		Entry("the short last page", 4, 2, openFiles(4, 5)),
		Entry("past the end", 9, 2, []clickyprocess.Descriptor{}),
	)

	It("refuses an unknown facet and a non-positive limit", func() {
		_, err := groups.PageFacet(reading, "acme", 0, 1)
		Expect(err).To(MatchError(ContainSubstring(`facet="acme"`)))
		_, err = groups.PageFacet(reading, process.FacetOpenFiles, 0, 0)
		Expect(err).To(MatchError(ContainSubstring("limit positive")))
	})
})

var _ = Describe("DescriptorCache", func() {
	It("serves one read to every caller within its max age, concurrent callers waiting for it, and reads again after", func(ctx SpecContext) {
		var reads atomic.Int32
		release := make(chan struct{})
		cache := groups.NewDescriptorCache(200*time.Millisecond, func(context.Context, int) (map[string][]clickyprocess.Descriptor, error) {
			reads.Add(1)
			<-release
			return map[string][]clickyprocess.Descriptor{process.FacetOpenFiles: openFiles(0, 1)}, nil
		})
		var wg sync.WaitGroup
		readings := make([]*groups.DescriptorReading, 3)
		for index := range readings {
			wg.Go(func() {
				defer GinkgoRecover()
				reading, err := cache.Read(ctx, "42@1", 42)
				Expect(err).NotTo(HaveOccurred())
				readings[index] = reading
			})
		}
		close(release)
		wg.Wait()
		Expect(reads.Load()).To(Equal(int32(1)))
		Expect(readings[1]).To(BeIdenticalTo(readings[0]))
		Expect(readings[2]).To(BeIdenticalTo(readings[0]))

		Eventually(func() int32 {
			_, err := cache.Read(ctx, "42@1", 42)
			Expect(err).NotTo(HaveOccurred())
			return reads.Load()
		}).WithTimeout(2 * time.Second).WithPolling(50 * time.Millisecond).Should(Equal(int32(2)))
	})

	It("keeps processes apart by key and caches no failed read", func(ctx SpecContext) {
		var reads atomic.Int32
		failing := errors.New("lsof refused")
		cache := groups.NewDescriptorCache(time.Minute, func(_ context.Context, pid int) (map[string][]clickyprocess.Descriptor, error) {
			reads.Add(1)
			if pid == 7 {
				return nil, failing
			}
			return map[string][]clickyprocess.Descriptor{}, nil
		})
		_, err := cache.Read(ctx, "7@1", 7)
		Expect(err).To(MatchError(failing))
		_, err = cache.Read(ctx, "7@1", 7)
		Expect(err).To(MatchError(failing))
		_, err = cache.Read(ctx, "8@1", 8)
		Expect(err).NotTo(HaveOccurred())
		Expect(reads.Load()).To(Equal(int32(3)))
	})
})
