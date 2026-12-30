package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"tailscale.com/net/netns"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/cmd/telltale-vault-hub/tailnet"
	"github.com/flanksource/telltale/pkg/vault/hub/brokered"
	"github.com/flanksource/telltale/pkg/vault/hub/client"
	"github.com/flanksource/telltale/pkg/vault/hub/internet"
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/operation"
)

// control is a tailnet on this machine alone.
var control string

func TestHub(t *testing.T) {
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	server := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), Logf: logger.Discard, MagicDNSDomain: "acme.ts.net"}
	server.HTTPTestServer = httptest.NewServer(server)
	defer server.HTTPTestServer.Close()
	control = server.HTTPTestServer.URL
	RegisterFailHandler(Fail)
	RunSpecs(t, "Hub")
}

var _ = Describe("an offline hub", func() {
	var directory string
	write := func(name, text string) string {
		path := filepath.Join(directory, name)
		ExpectWithOffset(1, os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
		return path
	}
	BeforeEach(func() { directory = GinkgoT().TempDir() })

	It("gives a program on its tailnet a token, and never the key", func(spec SpecContext) {
		machine := &tsnet.Server{Hostname: "public-hub", Dir: filepath.Join(directory, "machine"), ControlURL: control, Logf: logger.Discard}
		DeferCleanup(machine.Close)
		status, err := machine.Up(spec)
		Expect(err).NotTo(HaveOccurred())
		login := status.User[status.Self.UserID].LoginName

		key := make([]byte, 32)
		_, _ = rand.Read(key)
		file := write("key", base64.URLEncoding.EncodeToString(key))
		s := &settings{
			Tailnet: &tailnet.Place{Hostname: "offline", Directory: filepath.Join(directory, "offline"), Control: control},
			Secrets: &secrets.Settings{
				File: filepath.Join(directory, "secrets"), Key: json.RawMessage(`{"insecure":{"file":"` + file + `"}}`), Log: filepath.Join(directory, "log"),
				Rules:      write("rules", `@id("push") permit (principal, action in [Action::"put", Action::"issue"], resource == Secret::"telltale/apns") when { principal.subject == "`+login+`" };`),
				Operations: map[string]map[string]json.RawMessage{"telltale/apns": {"apns": json.RawMessage(`{"keyId":"ABC123DEFG","teamId":"TEAM123456"}`)}},
			},
		}
		Expect(s.validate()).To(Succeed())

		addresses := make(chan string, 2)
		log := slog.New(slog.NewJSONHandler(addressOf(addresses), nil))
		start := func() (*client.Hub, func()) {
			ctx, stop := context.WithCancel(spec)
			ended := make(chan error, 1)
			go func() { ended <- s.serve(ctx, program{log: log}) }()
			var address string
			select {
			case address = <-addresses:
			case err := <-ended:
				Fail(fmt.Sprintf("the hub did not start: %v", err), 1)
			case <-spec.Done():
				Fail("the hub did not start in time", 1)
			}
			h, err := client.New(client.Options{Address: "http://" + address, Through: machine.HTTPClient()})
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			return h, func() {
				stop()
				EventuallyWithOffset(1, ended, "15s").Should(Receive(BeNil()))
			}
		}
		h, stop := start()
		private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		der, err := x509.MarshalPKCS8PrivateKey(private)
		Expect(err).NotTo(HaveOccurred())
		var changed secrets.Changed
		Eventually(func() error {
			return h.Do(spec, secrets.Put, secrets.Ask{Name: "telltale/apns", Value: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})}, &changed)
		}, "30s", "500ms").Should(Succeed())
		Expect(h.Do(spec, secrets.Get, secrets.Ask{Name: "telltale/apns"}, &secrets.Value{})).To(MatchError(secrets.ErrRefused))

		stop()
		h, stop = start()
		defer stop()
		var token operation.Token
		Eventually(func() error { return h.Do(spec, secrets.Issue, secrets.Ask{Name: "telltale/apns"}, &token) }, "30s", "500ms").Should(Succeed())
		Expect((&client.Apple{Hub: h, Secret: "telltale/apns"}).Issue(spec, keeper.TokenRequest{Audience: client.AppleAudience})).To(HaveField("Value", token.Token))
		Expect(os.ReadFile(s.Secrets.Log)).To(And(ContainSubstring(`"who":"tailnet/`+login+`"`), ContainSubstring(`"action":"get","secret":"telltale/apns","allowed":false`)))
	}, SpecTimeout(3*time.Minute))

	It("does not start for a broker with rules that were written for a tailnet", func(spec SpecContext) {
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		s := &settings{Broker: &brokered.Place{}, Secrets: &secrets.Settings{
			File: filepath.Join(directory, "secrets"), Log: filepath.Join(directory, "log"),
			Key:   json.RawMessage(`{"insecure":{"file":"` + write("key", base64.URLEncoding.EncodeToString(key)) + `"}}`),
			Rules: write("rules", `@id("all") permit (principal, action == Action::"get", resource);`),
		}}
		Expect(s.serve(spec, program{log: slog.New(slog.DiscardHandler)})).To(MatchError(ContainSubstring(`@id "all" permits it to callers on the tailnet and to those of the broker alike`)))
	})

	DescribeTable("refuses settings that cannot work", func(s settings, why string) {
		Expect(s.validate()).To(MatchError(ContainSubstring(why)))
	},
		Entry("secrets on the internet", settings{Internet: &internet.Place{}, Tailnet: &tailnet.Place{}, Secrets: &secrets.Settings{}}, "does not answer on the internet"),
		Entry("secrets nowhere", settings{Secrets: &secrets.Settings{}}, "needs a tailnet or a broker"),
		Entry("a broker without secrets", settings{Broker: &brokered.Place{}}, "for a hub with secrets"),
		Entry("a broker beside organizations", settings{Broker: &brokered.Place{}, Organizations: []string{"a"}, Secrets: &secrets.Settings{}}, "has no organizations"),
		Entry("a broker without TLS", settings{Broker: &brokered.Place{Listen: ":0"}, Secrets: &secrets.Settings{}}, "must not go over plain HTTP"),
		Entry("secrets on the internet beside a broker", settings{Broker: &brokered.Place{}, Internet: &internet.Place{}, Secrets: &secrets.Settings{}}, "does not answer on the internet"),
		Entry("secrets without anything", settings{Tailnet: &tailnet.Place{}, Secrets: &secrets.Settings{}}, "it needs a file"),
	)
})

// addressOf passes on where a hub says that it answers.
type addressOf chan<- string

func (a addressOf) Write(line []byte) (int, error) {
	var said struct {
		Address string `json:"address"`
	}
	if json.Unmarshal(line, &said) == nil && said.Address != "" {
		a <- said.Address
	}
	return len(line), nil
}
