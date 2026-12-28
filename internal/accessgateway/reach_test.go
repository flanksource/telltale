package accessgateway_test

import (
	"context"
	"net"
	"net/http"
	"net/netip"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/net/dns/dnsmessage"
	"k8s.io/client-go/rest"

	"github.com/flanksource/telltale/internal/accessgateway"
	"github.com/flanksource/telltale/pkg/proxy/reach"
)

// names has every name lead to one address, by a DNS server of this machine.
func names(to string) {
	GinkgoHelper()
	socket, err := net.ListenPacket("udp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	go func() {
		buffer := make([]byte, 1500)
		for {
			n, from, err := socket.ReadFrom(buffer)
			if err != nil {
				return
			}
			var message dnsmessage.Message
			if message.Unpack(buffer[:n]) != nil || len(message.Questions) != 1 {
				continue
			}
			message.Response, message.Additionals = true, nil
			if question := message.Questions[0]; question.Type == dnsmessage.TypeA {
				message.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: question.Name, Class: question.Class, TTL: 1}, Body: &dnsmessage.AResource{A: netip.MustParseAddr(to).As4()}}}
			}
			if packed, err := message.Pack(); err == nil {
				_, _ = socket.WriteTo(packed, from)
			}
		}
	}()
	before := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", socket.LocalAddr().String())
	}}
	DeferCleanup(func() {
		net.DefaultResolver = before
		_ = socket.Close()
	})
}

// The client is the one of the program, but for the broker's keys. Nothing is dialled at
// any of these addresses.
var _ = Describe("what a name leads to", func() {
	DescribeTable("is not dialled", func(role, address, why string) {
		names(address)
		never, err := accessgateway.APIServers(context.Background(), &rest.Config{Host: "https://10.0.0.1:6443"})
		Expect(err).NotTo(HaveOccurred())
		Expect(never).To(ConsistOf(netip.MustParseAddr("10.0.0.1")))
		w := newWorld()
		w.client = func(settings reach.TLS) (http.RoundTripper, error) {
			client, err := accessgateway.Reach(never)(settings)
			return through(func(r *http.Request) (*http.Response, error) {
				if r.URL.Hostname() == "access.example.com" {
					return w.RoundTrip(r)
				}
				return client.RoundTrip(r)
			}), err
		}
		w.start(policyOf("ai", 1, invoices, orders), connection("billing", billingSpec), connection("orders", ordersSpec))
		answer := w.get(role)
		Expect(answer.Code).To(Equal(http.StatusBadGateway))
		Expect(answer.Body.String()).To(ContainSubstring("the gateway cannot connect to the service of this role, so nothing was sent"))
		Expect(w.logged()).To(ContainSubstring(why))
	},
		Entry("where a public name leads into the cluster", "invoices", "10.1.2.3", "10.1.2.3 is not an address of the internet"),
		Entry("where a public name leads to this machine", "invoices", "127.0.0.1", "127.0.0.1 is not an address of the internet"),
		Entry("where a public name leads to a cloud's metadata", "invoices", "169.254.169.254", "169.254.169.254 is not an address of the internet"),
		Entry("where a service leads to a cloud's metadata", "orders", "169.254.169.254", "is not the address of a service"),
		Entry("where a service leads to this machine", "orders", "127.0.0.1", "is not the address of a service"),
		Entry("where a service leads to the internet", "orders", "93.184.215.14", "is not the address of a service"),
		Entry("where a service leads to the API server", "orders", "10.0.0.1", "is the API server of the cluster"),
	)
})
