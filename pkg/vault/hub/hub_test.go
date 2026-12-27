package hub_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/internet"
)

func TestHub(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault hub")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

// private is a place that knows who calls, or refuses to.
type private struct {
	net.Listener
	who     *identity.Caller
	refuses error
	fails   error
}

func (p *private) Validate() error { return nil }
func (p *private) Open(context.Context) (hub.Door, error) {
	if p.fails != nil {
		return nil, p.fails
	}
	p.Listener = must(net.Listen("tcp", "127.0.0.1:0"))
	return p, nil
}
func (p *private) Caller(*http.Request) (*identity.Caller, error) { return p.who, p.refuses }

func get(door net.Listener) (int, string) {
	GinkgoHelper()
	response := must(http.Get("http://" + door.Addr().String()))
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode, string(must(io.ReadAll(response.Body)))
}

var _ = Describe("a hub", func() {
	who := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if caller := hub.Caller(r.Context()); caller != nil {
			_, _ = io.WriteString(w, caller.Subject)
			return
		}
		_, _ = io.WriteString(w, "nobody")
	})
	anywhere := &internet.Place{Listen: "127.0.0.1:0"}

	It("answers in every place, and knows who calls only where that is known", func(spec SpecContext) {
		ctx, end := context.WithCancel(spec)
		doors := must(hub.Open(ctx, anywhere, &private{who: &identity.Caller{Subject: "alice@acme.com"}}, &private{refuses: errors.New("stranger")}))
		ended := make(chan error, 1)
		go func() { ended <- hub.Serve(ctx, who, doors...) }()
		_, first := get(doors[0])
		_, second := get(doors[1])
		status, _ := get(doors[2])
		Expect([]any{first, second, status}).To(Equal([]any{"nobody", "alice@acme.com", http.StatusForbidden}))
		end()
		Eventually(ended, "5s").Should(Receive(BeNil()))
		_, err := net.Dial("tcp", doors[0].Addr().String())
		Expect(err).To(HaveOccurred())
	})

	It("ends everywhere if one place fails", func(ctx SpecContext) {
		doors := must(hub.Open(ctx, anywhere, &private{}))
		ended := make(chan error, 1)
		go func() { ended <- hub.Serve(ctx, who, doors...) }()
		get(doors[0])
		Expect(doors[1].Close()).To(Succeed())
		Eventually(ended, "5s").Should(Receive(MatchError(net.ErrClosed)))
	})

	It("opens every place or none", func(ctx SpecContext) {
		first := &private{}
		_, err := hub.Open(ctx, first, &private{fails: errors.New("no such tailnet")})
		Expect(err).To(MatchError("no such tailnet"))
		_, err = net.Dial("tcp", first.Addr().String())
		Expect(err).To(HaveOccurred())
	})

	DescribeTable("refuses settings that cannot work", func(why string, places ...hub.Place) {
		_, err := hub.Open(context.Background(), places...)
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("nowhere", "needs somewhere to answer"),
		Entry("no address", "needs an address", &internet.Place{}),
		Entry("half a certificate", "go together", &internet.Place{Listen: ":0", Certificate: "a"}),
	)
})
