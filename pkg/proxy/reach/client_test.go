package reach

import (
	"bufio"
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	commons "github.com/flanksource/commons/http"
)

// to has a client dial one server, whatever the host, and nothing else changed.
func to(server *httptest.Server, settings TLS) http.RoundTripper {
	GinkgoHelper()
	client, err := Dialer{dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}.Client(settings)
	Expect(err).NotTo(HaveOccurred())
	return client.RoundTripper()
}

func certificate(server *httptest.Server) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
}

// logging is a transport as the program puts around Go's own.
type logging struct {
	http.RoundTripper
	count *int
}

func (l logging) RoundTrip(r *http.Request) (*http.Response, error) {
	*l.count++
	return l.RoundTripper.RoundTrip(r)
}
func (l logging) Unwrap() http.RoundTripper                        { return l.RoundTripper }
func (l logging) Rewrap(inner http.RoundTripper) http.RoundTripper { return logging{inner, l.count} }

type only struct{ http.RoundTripper }

var _ = Describe("the client", func() {
	ask := func(client http.RoundTripper, method, url, body string, header http.Header) (*http.Response, error) {
		GinkgoHelper()
		request, err := http.NewRequest(method, url, strings.NewReader(body))
		Expect(err).NotTo(HaveOccurred())
		if header != nil {
			request.Header = header
		}
		return client.RoundTrip(request)
	}

	It("sends nothing to who has no certificate that it knows", func() {
		asked := false
		server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
		DeferCleanup(server.Close)
		_, err := ask(to(server, TLS{}), "GET", "https://example.com/", "", http.Header{"Authorization": {"Bearer key"}})
		Expect(err).To(MatchError(ContainSubstring("certificate")))
		_, err = ask(to(server, TLS{CA: certificate(server)}), "GET", "https://api.other.net/", "", nil)
		Expect(err).To(MatchError(ContainSubstring("certificate is valid for")), "a certificate for another host")
		Expect(asked).To(BeFalse())
		answer, err := ask(to(server, TLS{CA: certificate(server)}), "GET", "https://example.com/", "", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(answer.Body.Close()).To(Succeed())
		Expect(asked).To(BeTrue())
	})

	It("is why TLS is said out loud: the client of commons alone takes any certificate", func() {
		server := httptest.NewTLSServer(http.NotFoundHandler())
		DeferCleanup(server.Close)
		answer, err := ask(commons.NewClient().RoundTripper(), "GET", server.URL, "", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(answer.Body.Close()).To(Succeed())
	})

	It("dials for itself also where a program has put its logging around Go's transport", func() {
		before := http.DefaultTransport
		DeferCleanup(func() { http.DefaultTransport = before })
		logged := 0
		http.DefaultTransport = logging{before, &logged}
		server := httptest.NewTLSServer(http.NotFoundHandler())
		DeferCleanup(server.Close)
		answer, err := ask(to(server, TLS{CA: certificate(server)}), "GET", "https://example.com/", "", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(answer.Body.Close()).To(Succeed())
		Expect(logged).To(Equal(1))
		client, err := Dialer{}.Client(TLS{})
		Expect(err).NotTo(HaveOccurred())
		_, err = ask(client.RoundTripper(), "GET", server.URL, "", nil)
		Expect(err).To(MatchError(ContainSubstring("not an address of the internet")))
	})

	It("sends nothing through a transport that it cannot tell what to reach", func() {
		_, err := ask(Dialer{}.over(only{http.DefaultTransport}), "GET", "https://example.com/", "", nil)
		Expect(err).To(MatchError(ContainSubstring("cannot be told what to reach")))
	})

	It("passes a request on as it is", func() {
		var got *http.Request
		var body string
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			got, body = r, string(data)
			w.Header().Set("Location", "https://example.com/elsewhere")
			w.WriteHeader(http.StatusFound)
		}))
		DeferCleanup(server.Close)
		answer, err := ask(to(server, TLS{CA: certificate(server)}), "POST", "https://example.com/a%2Fb?b=2&a=1&a=x%20y", "hello", http.Header{"X-Many": {"one", "two"}, "Accept": {"a/b"}, "User-Agent": {"me"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(answer.StatusCode).To(Equal(http.StatusFound), "a redirect is for the caller to see")
		Expect(answer.Body.Close()).To(Succeed())
		Expect(got.Method + " " + got.RequestURI + " " + got.Host + " " + body).To(Equal("POST /a%2Fb?b=2&a=1&a=x%20y example.com hello"))
		Expect(got.Header.Values("X-Many")).To(Equal([]string{"one", "two"}))
	})

	It("gives each part of a stream as it comes", func(SpecContext) {
		next := make(chan struct{})
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "one\n")
			w.(http.Flusher).Flush()
			<-next
			_, _ = io.WriteString(w, "two\n")
		}))
		DeferCleanup(server.Close)
		answer, err := ask(to(server, TLS{CA: certificate(server)}), "GET", "https://example.com/", "", nil)
		Expect(err).NotTo(HaveOccurred())
		lines := bufio.NewReader(answer.Body)
		Expect(lines.ReadString('\n')).To(Equal("one\n"))
		close(next)
		Expect(lines.ReadString('\n')).To(Equal("two\n"))
		Expect(answer.Body.Close()).To(Succeed())
	}, SpecTimeout(10*time.Second))

	It("needs both parts of a client certificate", func() {
		_, err := Dialer{}.Client(TLS{Cert: "x"})
		Expect(err).To(MatchError(ContainSubstring("needs its key")))
		_, err = Dialer{}.Client(TLS{CA: "x"})
		Expect(err).To(MatchError(ContainSubstring("ca certificate")))
	})
})
