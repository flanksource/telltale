package localname_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/flanksource/telltale/pkg/proxy/localname"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestLocalname(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Local names")
}

var _ = Describe("Guard", func() {
	ask := func(host string, allowed ...string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/", nil)
		request.Host = host
		request.Header.Set("Origin", "http://"+host)
		response := httptest.NewRecorder()
		localname.Guard{Next: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), Allowed: allowed, Hint: "; ask for it"}.ServeHTTP(response, request)
		return response
	}

	DescribeTable("answers to this computer's own names", func(host string) {
		Expect(ask(host).Code).To(Equal(http.StatusNoContent))
	},
		Entry("localhost", "localhost:8080"), Entry("in capitals", "LocalHost:8080"), Entry("with its final dot", "localhost.:8080"), Entry("without a port", "localhost"),
		Entry("a name below localhost", "telltale.localhost:8080"), Entry("IPv4", "127.0.0.1:8080"), Entry("another loopback address", "127.0.0.2"),
		Entry("IPv6", "[::1]:8080"), Entry("IPv6 without a port", "[::1]"),
	)

	DescribeTable("refuses the name of a site that points here", func(host string) {
		response := ask(host, "telltale.example.com")
		Expect(response.Code).To(Equal(http.StatusForbidden))
		Expect(response.Body.String()).To(ContainSubstring("; ask for it"))
	},
		Entry("a name", "attacker.example:8080"), Entry("one that begins with localhost", "localhost.attacker.example:8080"), Entry("one that ends in it without a dot", "notlocalhost:8080"),
		Entry("one that begins with an address", "127.0.0.1.attacker.example"), Entry("an address elsewhere", "192.0.2.1:8080"), Entry("no name", ""), Entry("nonsense", "[::1"),
		Entry("one below an allowed name", "attacker.telltale.example.com"),
	)

	It("answers to a name that it was given, on any port", func() {
		Expect(ask("Telltale.example.com:8443", "telltale.example.com").Code).To(Equal(http.StatusNoContent))
	})

	DescribeTable("refuses what is not a name", func(name string) {
		Expect(localname.Validate(name)).To(MatchError(ContainSubstring("not a host name")))
	}, Entry("an address of a page", "https://telltale.example.com"), Entry("a port", "telltale.example.com:8080"), Entry("a pattern", "*"), Entry("nothing", ""))

	It("takes a name", func() { Expect(localname.Validate("host.docker.internal")).To(Succeed()) })
})
