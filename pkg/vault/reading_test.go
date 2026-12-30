package vault_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// counted is a key that counts its uses, as a cloud's key service bills them.
type counted struct {
	crypto.Signer
	times int
	err   error
}

func (c *counted) Sign(random io.Reader, digest []byte, options crypto.SignerOpts) ([]byte, error) {
	if c.err != nil {
		return nil, c.err
	}
	c.times++
	return c.Signer.Sign(random, digest, options)
}

// drawer keeps a reading key as a person's computer does.
type drawer struct {
	key     crypto.Signer
	reading *vault.Reading
}

func (d *drawer) New() (_ crypto.Signer, err error) {
	d.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return d.key, err
}
func (d *drawer) Load() (crypto.Signer, *vault.Reading, error) { return d.key, d.reading, nil }
func (d *drawer) Save(reading *vault.Reading) error            { d.reading = reading; return nil }

var _ = Describe("a key that reads for an hour", func() {
	const id = "partner/carol-iphone"
	ctx := context.Background()
	origin := ledger.Origin(ledger.Test, "partner")
	var (
		s      *served
		member *vault.Signed
		signs  *counted
		node   *vault.Node
	)
	BeforeEach(func() {
		s = serve(ctx, "acme", "partner")
		member = s.join(ctx, s.member(id, "carol"))
		signs = &counted{Signer: s.signers[id].Key}
		node = must(vault.NewNode(vault.NodeOptions{Network: s.network, Signer: vault.Signer{Name: id, Key: signs}, Member: member, Directory: GinkgoT().TempDir(), Now: s.clock, ReadHourly: &vault.ReadHourly{}}))
	})

	reads := func(organization string) error {
		_, err := node.Reads(organization).Entries(ctx, 0)
		return err
	}
	It("is kept for the next program, until its hour ends or it is of another key", func() {
		kept, asks := &drawer{}, &counted{Signer: signs.Signer}
		run := func(name string, key crypto.Signer) error {
			node, err := vault.NewNode(vault.NodeOptions{Network: s.network, Signer: vault.Signer{Name: name, Key: signs}, Member: member, Directory: GinkgoT().TempDir(), Now: s.clock, ReadHourly: &vault.ReadHourly{Key: key, Kept: kept}})
			if err != nil {
				return err
			}
			_, err = node.Sync(ctx)
			return err
		}
		for range 3 {
			Expect(run(id, asks)).To(Succeed())
		}
		Expect(asks.times).To(Equal(1))
		s.ahead += vault.ReadingHour
		Expect(run(id, asks)).To(Succeed())
		Expect(asks.times).To(Equal(2))
		// Only the ledger knows that this is not the member's key.
		other := &counted{Signer: s.signers["partner/admin-1"].Key}
		Expect(run(id, other)).NotTo(Succeed())
		Expect(other.times).To(Equal(1))
		Expect(signs.times).To(BeZero())
	})

	// claims reads acme's ledger as id, with a reading key that somebody made.
	claims := func(reading *vault.Reading, key crypto.Signer) error {
		GinkgoHelper()
		r := must(http.NewRequest(http.MethodGet, s.servers["acme"].URL+"/v1/ledger/entries?from=0", nil))
		at := s.clock().Unix()
		hash := sha256.Sum256(fmt.Appendf(nil, "telltale vault reader v1\ntelltale vault reader v1\n%s\n%s %s\n%d\n", ledger.Origin(ledger.Test, "acme"), r.Method, r.URL.RequestURI(), at))
		who := map[string]any{"by": id, "at": at, "member": member, "reading": reading, "signature": must(key.Sign(rand.Reader, hash[:], crypto.SHA256))}
		r.Header.Set("Telltale-Vault-Reader", base64.StdEncoding.EncodeToString(must(json.Marshal(who))))
		response := must(http.DefaultClient.Do(r))
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode == http.StatusOK {
			return nil
		}
		return errors.New(string(must(io.ReadAll(response.Body))))
	}

	It("has its owner sign once for every ledger, and again when the hour ends", func() {
		for range 5 {
			must(node.Sync(ctx))
		}
		Expect(signs.times).To(Equal(1))
		s.ahead += vault.ReadingHour - time.Minute
		must(node.Sync(ctx))
		Expect(signs.times).To(Equal(2))
	})

	It("ends without asking its owner, for who reads quietly", func() {
		kept, asks := &drawer{}, &counted{Signer: signs.Signer}
		run := func(quiet bool) error {
			node := must(vault.NewNode(vault.NodeOptions{Network: s.network, Signer: vault.Signer{Name: id, Key: signs}, Member: member, Directory: GinkgoT().TempDir(), Now: s.clock, ReadHourly: &vault.ReadHourly{Key: asks, Kept: kept, Quiet: quiet}}))
			_, err := node.Sync(ctx)
			return err
		}
		Expect(run(true)).To(MatchError(vault.ErrReadingOver))
		Expect(asks.times).To(BeZero())
		Expect(run(false)).To(Succeed())
		Expect(run(true)).To(Succeed())
		s.ahead += vault.ReadingHour - time.Minute
		Expect(run(true)).To(MatchError(vault.ErrReadingOver), "the next one would begin another hour")
		s.ahead += time.Hour
		Expect(run(true)).To(MatchError(vault.ErrReadingOver))
		Expect(asks.times).To(Equal(1))
		Expect(signs.times).To(BeZero())
	})

	It("reads on while its owner's key is away, until the hour ends", func() {
		Expect(reads("partner")).To(Succeed())
		signs.err = errors.New("KMS is away")
		s.ahead += vault.ReadingHour - time.Minute
		Expect(reads("partner")).To(Succeed())
		s.ahead += time.Minute
		Expect(reads("partner")).To(MatchError(ContainSubstring("KMS is away")))
		signs.err = nil
		Expect(reads("partner")).To(Succeed())
	})

	It("ends at once when its owner is suspended", func() {
		Expect(reads("partner")).To(Succeed())
		Expect(client.Suspend(ctx, s.node("partner/admin-1", nil), id, "lost")).To(Succeed())
		Expect(reads("partner")).To(MatchError(ContainSubstring(id + " is suspended: lost")))
	})

	It("ends when its owner is enrolled with another key", func() {
		Expect(reads("partner")).To(Succeed())
		s.now = s.clock()
		s.join(ctx, s.member(id, "carol"))
		Expect(reads("partner")).To(MatchError(ContainSubstring("let this key read")))
	})

	It("signs no statement", func() {
		Expect(reads("partner")).To(Succeed())
		signs.err = errors.New("KMS is away")
		_, err := node.State(ctx, vault.KindRequest, []string{"partner"}, map[string]string{})
		Expect(err).To(MatchError(ContainSubstring("KMS is away")))
	})

	DescribeTable("is refused", func(why string, make func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer)) {
		err := claims(make(s.signers[id], must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))))
		if why == "" {
			Expect(err).NotTo(HaveOccurred())
			return
		}
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("never as it should be", "", func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(own, origin, key.Public(), s.clock(), vault.ReadingHour)), key
		}),
		Entry("for longer than an hour", "is for 1h0m0s at most", func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(own, origin, key.Public(), s.clock(), vault.ReadingHour+time.Second)), key
		}),
		Entry("for less than nothing", "at most", func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(own, origin, key.Public(), s.clock(), -time.Second)), key
		}),
		Entry("after its hour", "is over", func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(own, origin, key.Public(), s.clock().Add(-vault.ReadingHour), vault.ReadingHour)), key
		}),
		Entry("before its hour", "not of now", func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(own, origin, key.Public(), s.clock().Add(10*time.Minute), vault.ReadingHour)), key
		}),
		Entry("with an end that was moved", "let this key read", func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			reading := must(vault.NewReading(own, origin, key.Public(), s.clock(), time.Minute))
			reading.Until += 60
			return reading, key
		}),
		Entry("from another member", "let this key read", func(_ vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(vault.Signer{Name: id, Key: s.signers["partner/admin-1"].Key}, origin, key.Public(), s.clock(), vault.ReadingHour)), key
		}),
		Entry("under the name of another", "let this key read", func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(vault.Signer{Name: "partner/admin-1", Key: own.Key}, origin, key.Public(), s.clock(), vault.ReadingHour)), key
		}),
		Entry("from a production network", "let this key read", func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(own, ledger.Origin(ledger.Production, "partner"), key.Public(), s.clock(), vault.ReadingHour)), key
		}),
		Entry("with a request that its owner signed", "nothing shows that this is "+id, func(own vault.Signer, key *ecdsa.PrivateKey) (*vault.Reading, crypto.Signer) {
			return must(vault.NewReading(own, origin, key.Public(), s.clock(), vault.ReadingHour)), own.Key
		}),
	)
})
