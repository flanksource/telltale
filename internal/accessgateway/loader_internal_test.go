package accessgateway

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a kept credential", func() {
	var (
		now   atomic.Int64
		asked atomic.Int32
		given func() (*loaded, error)
		l     *loader
	)
	start := time.Unix(1_900_000_000, 0)
	BeforeEach(func() {
		now.Store(0)
		asked.Store(0)
		l = newLoader(func() time.Time { return start.Add(time.Duration(now.Load())) }, time.Minute, func(context.Context) (*loaded, error) { asked.Add(1); return given() })
	})
	at := func(after time.Duration) int32 {
		GinkgoHelper()
		now.Store(int64(after))
		_, err := l.get(context.Background())
		Expect(err).NotTo(HaveOccurred())
		return asked.Load()
	}

	It("is read again after a minute where it has no end", func() {
		given = func() (*loaded, error) { return &loaded{endless: true}, nil }
		Expect([]int32{at(0), at(59 * time.Second), at(time.Minute)}).To(Equal([]int32{1, 1, 2}))
	})

	It("is read again a minute before its end, or halfway if that is sooner", func() {
		given = func() (*loaded, error) { return &loaded{end: start.Add(time.Hour)}, nil }
		Expect([]int32{at(0), at(58 * time.Minute), at(59 * time.Minute)}).To(Equal([]int32{1, 1, 2}))
		l.kept, given = nil, func() (*loaded, error) { return &loaded{end: start.Add(90 * time.Minute)}, nil }
		Expect(at(89 * time.Minute)).To(Equal(int32(3)))
		Expect(at(89*time.Minute + 29*time.Second)).To(Equal(int32(3)))
		Expect(at(89*time.Minute + 30*time.Second)).To(Equal(int32(4)))
	})

	It("counts the part without an end, if there is one", func() {
		given = func() (*loaded, error) { return &loaded{end: start.Add(time.Hour), endless: true}, nil }
		Expect([]int32{at(0), at(time.Minute)}).To(Equal([]int32{1, 2}))
	})

	It("is not used once it is over, and a failure counts for a moment", func() {
		given = func() (*loaded, error) { return &loaded{end: start}, nil }
		_, err := l.get(context.Background())
		Expect(err).To(MatchError(ContainSubstring("over already")))
		now.Store(int64(pause))
		given = func() (*loaded, error) { return nil, errors.New("away") }
		for range 100 {
			_, err = l.get(context.Background())
			Expect(err).To(MatchError("away"))
		}
		Expect(asked.Load()).To(Equal(int32(2)), "one busy client must not ask a person for approval again and again")
		given = func() (*loaded, error) { return &loaded{}, nil }
		Expect(at(2 * pause)).To(Equal(int32(3)))
	})

	It("is dropped once, however many were refused with it", func() {
		given = func() (*loaded, error) { return &loaded{}, nil }
		old, err := l.get(context.Background())
		Expect(err).NotTo(HaveOccurred())
		l.drop(old)
		Expect(at(pause-1)).To(Equal(int32(1)), "a new one is kept, whatever its service says")
		now.Store(int64(pause))
		var all sync.WaitGroup
		for range 100 {
			all.Go(func() {
				l.drop(old)
				_, _ = l.get(context.Background())
			})
		}
		all.Wait()
		Expect(asked.Load()).To(Equal(int32(2)))
	})

	It("is still read for the others when who asked first has left", func() {
		release := make(chan struct{})
		given = func() (*loaded, error) { <-release; return &loaded{}, nil }
		first, leave := context.WithCancel(context.Background())
		left := make(chan error)
		go func() { _, err := l.get(first); left <- err }()
		Eventually(asked.Load).Should(Equal(int32(1)))
		second := make(chan error)
		go func() { _, err := l.get(context.Background()); second <- err }()
		leave()
		Eventually(left).Should(Receive(MatchError(context.Canceled)))
		close(release)
		Eventually(second).Should(Receive(BeNil()))
		Expect(asked.Load()).To(Equal(int32(1)))
	})
})
