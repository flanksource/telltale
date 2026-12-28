package reach

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestReach(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Which addresses are dialled")
}

var _ = Describe("an address", func() {
	never := netip.MustParseAddr("10.96.0.1")
	DescribeTable("is of the internet, of a service or of neither", func(address string, public, service bool) {
		check := func(err error, allowed bool, why string) {
			GinkgoHelper()
			if allowed {
				Expect(err).NotTo(HaveOccurred())
				return
			}
			Expect(err).To(MatchError(ContainSubstring(why)))
		}
		check(Public(address), public, "not an address of the internet")
		check(Dialer{Cluster: true, Never: []netip.Addr{never}}.service(address), service, "the cluster")
	},
		Entry("a public one", "93.184.215.14:443", true, false),
		Entry("a public one of IPv6", "[2606:2800:21f:cb07::1]:443", true, false),
		Entry("a public one through NAT64", "[64:ff9b::5db8:d70e]:443", true, false),
		Entry("this machine", "127.0.0.1:443", false, false),
		Entry("this machine, by IPv6", "[::1]:443", false, false),
		Entry("this machine, inside IPv6", "[::ffff:127.0.0.1]:443", false, false),
		Entry("a private network", "10.0.0.1:443", false, true),
		Entry("a private network of IPv6", "[fd00::1]:443", false, true),
		Entry("a private network through NAT64", "[64:ff9b::a00:1]:443", false, true),
		Entry("a private network through 6to4", "[2002:a00:1::1]:443", false, true),
		Entry("the API server", "10.96.0.1:443", false, false),
		Entry("the API server, inside IPv6", "[::ffff:10.96.0.1]:443", false, false),
		Entry("a cloud's metadata", "169.254.169.254:80", false, false),
		Entry("a cloud's metadata through NAT64", "[64:ff9b::a9fe:a9fe]:80", false, false),
		Entry("a link", "[fe80::a9fe:a9fe%eth0]:80", false, false),
		Entry("the metadata of AWS by IPv6, in a private range", "[fd00:ec2::254]:80", false, false),
		Entry("the metadata of Google Cloud by IPv6, in a private range", "[fd20:ce::254]:80", false, false),
		Entry("the metadata of Alibaba Cloud", "100.100.100.200:80", false, false),
		Entry("a tailnet", "100.100.100.100:443", false, true),
		Entry("no address", "0.0.0.0:443", false, false),
	)

	It("is checked for the name that was asked for", func(ctx SpecContext) {
		server := httptest.NewServer(http.NotFoundHandler())
		DeferCleanup(server.Close)
		dial := func(d Dialer, host string) error {
			connection, err := d.DialContext(ctx, "tcp", host+server.URL[len("http://127.0.0.1"):])
			if err == nil {
				err = connection.Close()
			}
			return err
		}
		Expect(dial(Dialer{Cluster: true}, "localhost")).To(MatchError(ContainSubstring("not an address of the internet")))
		Expect(dial(Dialer{}, "orders.shop.svc")).To(MatchError(ContainSubstring("cannot be reached from here")))
	})
})
