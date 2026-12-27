package tailnet

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
)

// control is a tailnet on this machine alone.
var control string

func TestTailnet(t *testing.T) {
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	server := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), Logf: logger.Discard, MagicDNSDomain: "acme.ts.net"}
	server.HTTPTestServer = httptest.NewServer(server)
	defer server.HTTPTestServer.Close()
	control = server.HTTPTestServer.URL
	RegisterFailHandler(Fail)
	RunSpecs(t, "Hub on a tailnet")
}

var _ = Describe("a hub on a tailnet", func() {
	It("answers there, and knows who calls", func(spec SpecContext) {
		directory := GinkgoT().TempDir()
		ctx, end := context.WithCancel(spec)
		doors, err := hub.Open(ctx, &Place{Hostname: "hub", Directory: filepath.Join(directory, "hub"), Control: control})
		Expect(err).NotTo(HaveOccurred())
		ended := make(chan error, 1)
		go func() {
			ended <- hub.Serve(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				caller := hub.Caller(r.Context())
				_, _ = io.WriteString(w, caller.Provider+" "+caller.Subject)
			}), doors...)
		}()

		alice := &tsnet.Server{Hostname: "alice-mac", Dir: filepath.Join(directory, "alice"), ControlURL: control, Logf: logger.Discard}
		DeferCleanup(alice.Close)
		status, err := alice.Up(ctx)
		Expect(err).NotTo(HaveOccurred())
		login := status.User[status.Self.UserID].LoginName
		Expect(login).NotTo(BeEmpty())
		Eventually(func(g Gomega) {
			response, err := alice.HTTPClient().Get("http://" + doors[0].Addr().String())
			g.Expect(err).NotTo(HaveOccurred())
			defer func() { _ = response.Body.Close() }()
			body, err := io.ReadAll(response.Body)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(body)).To(Equal("tailnet " + login))
		}, "30s", "200ms").Should(Succeed())
		end()
		Eventually(ended, "10s").Should(Receive(BeNil()))
	})

	It("knows a machine with tags by its name, and not as whoever added it", func() {
		who := &apitype.WhoIsResponse{Node: &tailcfg.Node{Name: "public-hub.acme.ts.net.", Tags: []string{"tag:telltale-public-hub"}}, UserProfile: &tailcfg.UserProfile{LoginName: "tagged-devices"}}
		Expect(callerOf(who)).To(Equal(&identity.Caller{Provider: "tailnet", Subject: "public-hub.acme.ts.net", Claims: jwt.MapClaims{"node": "public-hub.acme.ts.net", "tags": []string{"tag:telltale-public-hub"}}}))
	})

	DescribeTable("refuses settings that cannot work", func(place Place, why string) {
		Expect(place.Validate()).To(MatchError(ContainSubstring(why)))
	},
		Entry("no name", Place{Directory: "a"}, "needs a hostname"),
		Entry("no directory", Place{Hostname: "hub"}, "a directory"),
		Entry("no tag", Place{Hostname: "hub", Directory: "a", Tags: []string{"hub"}}, `"hub" is no tag`),
	)
})
