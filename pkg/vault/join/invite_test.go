package join_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

// box carries messages in memory, and can change them on the way.
type box struct {
	messages map[join.Message]chan []byte
	change   func(join.Message, []byte) []byte
	seen     *bytes.Buffer
}

func newBox() *box {
	return &box{messages: map[join.Message]chan []byte{join.Hello: make(chan []byte, 1), join.Welcome: make(chan []byte, 1), join.Answer: make(chan []byte, 1)}, seen: &bytes.Buffer{}}
}

func (b *box) Send(_ context.Context, m join.Message, body []byte) error {
	if b.change != nil {
		body = b.change(m, body)
	}
	b.seen.Write(body)
	b.messages[m] <- body
	return nil
}

func (b *box) Receive(ctx context.Context, m join.Message) ([]byte, error) {
	select {
	case body := <-b.messages[m]:
		return body, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var _ = Describe("joining by three words", func() {
	var o *network.Organization
	var place join.Place
	var invitation join.Invitation
	var words join.Words
	var made *vault.Member
	BeforeEach(func(ctx context.Context) {
		o = network.Start(ctx, "acme")
		trust := o.Organizations[0].Ledger
		place = join.Place{Hub: "https://hub.example.com", Ledger: trust.Origin, Genesis: trust.Genesis}
		invitation = join.Invitation{Organization: "acme", Name: "alice-iphone", Person: "alice", Network: *o.Network}
		words, made = join.Words{"harbor", "violin", "copper"}, nil
	})

	makes := func(change func(*vault.Member)) func(context.Context, join.Invitation) (*vault.Member, error) {
		return func(_ context.Context, i join.Invitation) (*vault.Member, error) {
			sign, share := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)), must(ecdh.P256().GenerateKey(rand.Reader))
			m := vault.Member{Organization: i.Organization, Name: i.Name, Role: vault.RoleDevice, Person: i.Person, SignKey: must(vault.Point(sign.Public())), ShareKey: share.PublicKey().Bytes()}
			if change != nil {
				change(&m)
			}
			m.Device = o.Attest(m, vault.Simulated)
			made = &m
			return &m, nil
		}
	}

	type outcome struct {
		member            *vault.Member
		joined            *join.Invitation
		onAdmin, onDevice error
	}
	meet := func(ctx context.Context, b *box, theirs join.Place, typed join.Words, keys func(context.Context, join.Invitation) (*vault.Member, error)) (got outcome) {
		// Whoever gives up would leave the other waiting.
		ctx, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			got.joined, got.onDevice = join.Join(ctx, b, theirs, typed, keys)
			if got.onDevice != nil {
				stop()
			}
		}()
		got.member, got.onAdmin = join.Invite(ctx, b, place, words, invitation, time.Now)
		if got.onAdmin != nil {
			stop()
		}
		<-done
		return got
	}

	It("gives the device its network, and the administrator its keys", func(ctx context.Context) {
		b := newBox()
		got := meet(ctx, b, place, words, makes(nil))
		Expect(errors.Join(got.onAdmin, got.onDevice)).NotTo(HaveOccurred())
		Expect(got.member).To(Equal(made))
		Expect(*got.joined).To(Equal(invitation))
		for _, private := range []string{"alice", "violin", "copper", place.Genesis} {
			Expect(b.seen.String()).NotTo(ContainSubstring(private))
		}
	})

	It("tells neither side anything if the words are wrong", func(ctx context.Context) {
		got := meet(ctx, newBox(), place, join.Words{"harbor", "violin", "orbit"}, makes(nil))
		Expect(got.onDevice).To(MatchError(join.ErrWords))
		Expect(got.onAdmin).To(HaveOccurred())
		Expect([]any{got.member, got.joined, made}).To(HaveEach(BeNil()))
	})

	It("makes no keys for another vault than the domain names", func(ctx context.Context) {
		other := place
		other.Genesis = strings.Repeat("0", 64)
		got := meet(ctx, newBox(), other, words, makes(nil))
		Expect(got.onDevice).To(MatchError(join.ErrWords))
		Expect(made).To(BeNil())
	})

	DescribeTable("notices a message that was changed", func(ctx context.Context, which join.Message, field string) {
		b := newBox()
		b.change = func(m join.Message, body []byte) []byte {
			if m != which {
				return body
			}
			at := bytes.Index(body, []byte(`"`+field+`":"`)) + len(field) + 8
			body = bytes.Clone(body)
			if body[at]++; body[at] == '[' || body[at] == '{' || body[at] == ':' || body[at] == ',' {
				body[at] = 'A'
			}
			return body
		}
		got := meet(ctx, b, place, words, makes(nil))
		Expect(got.onAdmin).To(HaveOccurred())
	},
		Entry("the session", join.Hello, "session"),
		Entry("the device's share", join.Hello, "point"),
		Entry("the administrator's share", join.Welcome, "point"),
		Entry("the administrator's tag", join.Welcome, "tag"),
		Entry("the network", join.Welcome, "sealed"),
		Entry("the device's tag", join.Answer, "tag"),
		Entry("the device's keys", join.Answer, "sealed"),
	)

	DescribeTable("refuses a device that is not who was invited", func(ctx context.Context, change func(*vault.Member), why string) {
		Expect(meet(ctx, newBox(), place, words, makes(change)).onAdmin).To(MatchError(ContainSubstring(why)))
	},
		Entry("of another name", func(m *vault.Member) { m.Name = "admin-iphone" }, "was invited"),
		Entry("of another person", func(m *vault.Member) { m.Person = "mallory" }, "was invited"),
		Entry("of another role", func(m *vault.Member) { m.Role = vault.RoleHub }, "was invited"),
		Entry("with one key for both", func(m *vault.Member) { m.ShareKey = m.SignKey }, "two keys are the same"),
	)

	It("refuses keys that no app vouches for", func(ctx context.Context) {
		got := meet(ctx, newBox(), place, words, func(ctx context.Context, i join.Invitation) (*vault.Member, error) {
			m, err := makes(nil)(ctx, i)
			m.ShareKey = must(ecdh.P256().GenerateKey(rand.Reader)).PublicKey().Bytes()
			return m, err
		})
		Expect(got.onAdmin).To(MatchError(ContainSubstring("another challenge")))
	})

	It("reads words as people type them, and links as phones scan them", func() {
		Expect(join.ParseWords("  Harbor VIOLIN\tcopper ")).To(Equal(words))
		_, err := join.ParseWords("harbor violin coper")
		Expect(err).To(MatchError(`"coper" is not a word of any invite`))
		_, err = join.ParseWords("harbor violin")
		Expect(err).To(MatchError("an invite has 3 words, not 2"))
		for range 100 {
			w := must(join.NewWords())
			Expect(join.ParseWords(w.String())).To(Equal(w))
		}
		p, w, err := join.ParseLink(join.Link(place, words))
		Expect(err).NotTo(HaveOccurred())
		Expect([]any{p, w}).To(Equal([]any{place, words}))
		_, _, err = join.ParseLink("https://example.com/join")
		Expect(err).To(MatchError("that is not an invite to a vault"))
	})
})
