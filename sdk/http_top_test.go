package telltale

import (
	"net/url"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("HTTP Top sampling", func() {
	It("returns the oldest requests up to the limit while counting every active one", func() {
		paths := []string{"/first", "/second", "/third"}
		started := time.Now().Add(-time.Minute)
		activity := &httpActivity{requests: map[uint64]activeHTTPRequest{}}
		for i, path := range paths {
			id := uint64(i + 1)
			activity.requests[id] = activeHTTPRequest{id: id, method: "GET", started: started.Add(time.Duration(i) * time.Second), target: url.URL{Scheme: "http", Host: "example.test", Path: path}}
		}

		_, observed, rows := activity.sample(httpTopOptions{Limit: 2})

		Expect(observed).To(Equal(len(paths)))
		Expect([]any{len(rows), rows[0].Attributes["url"], rows[1].Attributes["url"]}).To(Equal([]any{2, "http://example.test/first", "http://example.test/second"}))
	})
})
