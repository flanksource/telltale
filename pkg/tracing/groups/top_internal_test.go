package groups

import (
	"context"
	"errors"

	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = ginkgo.Describe("a process that cannot be read", func() {
	ginkgo.It("fails a tick of the host's tree, and is left out of one of given processes", func(ctx ginkgo.SpecContext) {
		unreadable := errors.New("unreadable")
		var got []int
		read := func(pids ...int) error {
			for _, pid := range pids {
				if pid == 2 {
					return unreadable
				}
				got = append(got, pid)
			}
			return nil
		}
		Expect((&Top{}).eachOf(ctx, []int{1, 2, 3}, read)).To(MatchError(unreadable))
		got = nil
		given := &Top{options: TopOptions{PIDs: func() (map[int]bool, error) { return nil, nil }}}
		Expect(given.eachOf(ctx, []int{1, 2, 3}, read)).To(Succeed())
		Expect(got).To(Equal([]int{1, 3}))
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		Expect(given.eachOf(stopped, []int{2}, read)).To(MatchError(unreadable))
	})
})
