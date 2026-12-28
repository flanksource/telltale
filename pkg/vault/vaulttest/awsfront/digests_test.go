package awsfront

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("periodic digest delivery", func() {
	It("accepts a tick already covered by a manual digest but rejects an explicit duplicate", func() {
		ctx := context.Background()
		trail := Trail{Name: "vault"}
		end := time.Now().UTC().Truncate(time.Second)
		front := &Front{chains: map[string]*chain{trail.key(): {end: end}}}

		Expect(front.deliverDue(ctx, trail, end)).To(Succeed())
		_, err := front.Digest(ctx, trail, end)
		Expect(err).To(MatchError(errAlreadyCovered))
	})
})
