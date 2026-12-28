package outgoing_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/hub/outgoing"
)

func TestOutgoing(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Outgoing requests of a hub")
}

var _ = Describe("a hub's outgoing requests", func() {
	It("refuses this machine even by a name, and plain HTTP", func(ctx SpecContext) {
		server := httptest.NewTLSServer(http.NotFoundHandler())
		DeferCleanup(server.Close)
		get := func(url string) error {
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			Expect(err).NotTo(HaveOccurred())
			response, err := outgoing.Client().Do(request)
			if err == nil {
				err = response.Body.Close()
			}
			return err
		}
		Expect(get("https://localhost:" + server.URL[len("https://127.0.0.1:"):])).To(MatchError(ContainSubstring("not an address of the internet")))
		Expect(get("http://example.com")).To(MatchError(ContainSubstring("not an https address")))
		Expect(get("https://me:secret@example.com")).To(MatchError(ContainSubstring("without a password")))
	})
})
