package cli

import (
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	commonshttp "github.com/flanksource/commons/http"
	"github.com/flanksource/commons/http/middlewares"
)

var _ = Describe("the default transport with wire logging", func() {
	It("still sees the requests of a client with TLS settings of its own", func(ctx SpecContext) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		DeferCleanup(server.Close)
		var seen []string
		before := http.DefaultTransport
		DeferCleanup(func() { http.DefaultTransport = before })
		http.DefaultTransport = newWireTransport(&http.Transport{}, func(inner http.RoundTripper) http.RoundTripper {
			return middlewares.RoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				seen = append(seen, r.URL.Path)
				return inner.RoundTrip(r)
			})
		})
		client, err := commonshttp.NewClient().TLSConfig(commonshttp.TLSConfig{InsecureSkipVerify: true})
		Expect(err).NotTo(HaveOccurred())
		response, err := client.R(ctx).Get(server.URL + "/there")
		Expect(err).NotTo(HaveOccurred())
		Expect(response.IsOK()).To(BeTrue())
		Expect(seen).To(Equal([]string{"/there"}))
	})
})
