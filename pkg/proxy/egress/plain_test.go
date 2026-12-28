package egress_test

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
)

var _ = DescribeTable("An address without TLS", func(address string, plain bool, why string) {
	_, err := egress.New(func(endpoint.Policy) (egress.Upstream, error) {
		return egress.Upstream{Type: "http", URL: address, Plain: plain, Transport: func() (http.RoundTripper, error) { return http.DefaultTransport, nil }}, nil
	}, []endpoint.Policy{{Name: "api", Connection: "connection://api", Inject: endpoint.Inject{Mode: endpoint.InjectReplace}}}, nil, nil)
	if why == "" {
		Expect(err).NotTo(HaveOccurred())
		return
	}
	Expect(err).To(MatchError(ContainSubstring(why)))
},
	Entry("of a service, where that is allowed", "http://orders.shop.svc:8080/api", true, ""),
	Entry("of a service", "http://orders.shop.svc:8080/api", false, "is not https"),
	Entry("of a public host", "http://api.example.com", true, "is not https"),
	Entry("that is an IP address", "http://10.0.0.1:8080", true, "is not https"),
	Entry("of the cluster's API server", "http://kubernetes.default.svc", true, "is not https"),
	Entry("of another scheme", "ftp://orders.shop.svc", true, "is not https"),
)
