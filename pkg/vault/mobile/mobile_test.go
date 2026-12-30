package mobile_test

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/mobile"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/sample"
)

func TestMobile(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault on a phone")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

// phone has the keys that an app would, and counts how often it uses them.
type phone struct {
	identity mobile.Identity
	member   vault.Member
	sign     *ecdsa.PrivateKey
	share    *ecdh.PrivateKey
	read     *ecdsa.PrivateKey
	uses     map[mobile.Key]int
	refuses  error
}

func newPhone(directory string) *phone {
	GinkgoHelper()
	p := &phone{sign: must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)), share: must(ecdh.P256().GenerateKey(rand.Reader)), read: must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)), uses: map[mobile.Key]int{}}
	organization, name, _ := strings.Cut(sample.Phone, "/")
	p.member = vault.Member{Organization: organization, Name: name, Role: vault.RoleDevice, Person: "alice", SignKey: must(vault.Point(p.sign.Public())), ShareKey: p.share.PublicKey().Bytes()}
	p.identity = mobile.Identity{Name: sample.Phone, SignKey: p.member.SignKey, ShareKey: p.member.ShareKey, ReadKey: must(vault.Point(p.read.Public())), Network: filepath.Join(directory, "network.yaml"), Member: filepath.Join(directory, "signed.json"), Directory: filepath.Join(directory, "phone")}
	return p
}

func (p *phone) use(key mobile.Key, in []byte) ([]byte, error) {
	p.uses[key]++
	if key == mobile.ReadKey {
		return p.read.Sign(rand.Reader, in, crypto.SHA256)
	}
	if p.refuses != nil {
		return nil, p.refuses
	}
	if key != mobile.ShareKey {
		return p.sign.Sign(rand.Reader, in, crypto.SHA256)
	}
	peer, err := ecdh.P256().NewPublicKey(in)
	if err != nil {
		return nil, err
	}
	return p.share.ECDH(peer)
}

// do gives the value, or the error as the app shows it.
func (p *phone) do(op, id, reason string) (map[string]any, error) {
	GinkgoHelper()
	request := must(json.Marshal(mobile.Request{Op: op, Identity: p.identity, ID: id, Reason: reason, Enrol: &p.member}))
	var answer struct {
		Value any    `json:"value"`
		Error string `json:"error"`
	}
	Expect(json.Unmarshal(mobile.Do(context.Background(), request, p.use), &answer)).To(Succeed())
	if answer.Error != "" {
		return nil, errors.New(answer.Error)
	}
	if value, isObject := answer.Value.(map[string]any); isObject {
		return value, nil
	}
	return map[string]any{"value": answer.Value}, nil
}

var _ = Describe("a phone", func() {
	var (
		ctx       context.Context
		directory string
		network   *sample.Network
		p         *phone
	)
	write := func(path string, data []byte) {
		GinkgoHelper()
		Expect(os.WriteFile(path, data, 0o600)).To(Succeed())
	}
	BeforeEach(func() {
		ctx, directory = context.Background(), GinkgoT().TempDir()
		network = sample.Start(ctx, directory)
		DeferCleanup(network.Close)
		p = newPhone(directory)
		write(p.identity.Network, must(yaml.Marshal(network.Network)))
		write(p.identity.Member, must(json.Marshal(network.Enrol(ctx, p.member))))
	})

	It("has Apple vouch for exactly its member", func() {
		answer, err := p.do("attest", "", "")
		Expect(err).NotTo(HaveOccurred())
		Expect(answer["value"]).To(Equal(base64.StdEncoding.EncodeToString(must(p.member.ClientDataHash()))))
		Expect(p.uses).To(BeEmpty())
	})

	It("joins what its administrators signed", func() {
		joined, err := p.do("join", "", "")
		Expect(err).NotTo(HaveOccurred())
		Expect(joined).To(Equal(map[string]any{"environment": "test", "organizations": []any{"acme", "partner"}}))
	})

	It("does not join with what was signed for others", func() {
		other := newPhone(directory)
		_, err := other.do("join", "", "")
		Expect(err).To(MatchError("administrators signed other keys for acme/alice-iphone than this phone has"))
		p.identity.Name = "acme/bob-iphone"
		_, err = p.do("join", "", "")
		Expect(err).To(MatchError("administrators signed acme/alice-iphone, and this phone is acme/bob-iphone"))
	})

	It("does not join with a changed enrolment", func() {
		text := string(must(os.ReadFile(p.identity.Member)))
		var draft map[string]any
		Expect(json.Unmarshal([]byte(text), &draft)).To(Succeed())
		signed := draft["signed"].(map[string]any)
		payload := must(base64.StdEncoding.DecodeString(signed["payload"].(string)))
		signed["payload"] = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(payload), `"person":"alice"`, `"person":"mallory"`, 1)))
		write(p.identity.Member, must(json.Marshal(draft)))
		_, err := p.do("join", "", "")
		Expect(err).To(MatchError("the signature of acme/admin is wrong"))
	})

	It("says what it does not know", func() {
		_, err := p.do("open", "", "")
		Expect(err).To(MatchError(`there is no operation "open"`))
	})

	Context("with a secret to protect", func() {
		BeforeEach(func() {
			network.Protect(ctx, must(os.ReadFile("../../../examples/vault/partner-deploy.yaml")))
		})

		It("approves a request, and uses the key for shares once, only then", func() {
			id := network.Request(ctx, "deploy", true)
			network.Observe(ctx)
			overview, err := p.do("log", "", "")
			Expect(err).NotTo(HaveOccurred())
			Expect(overview["open"]).To(HaveLen(1))
			Expect(overview["waiting"]).To(Equal([]any{id}))
			shown, err := p.do("show", id, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(shown).To(And(HaveKeyWithValue("id", id), Not(HaveKey("problem"))))
			Expect(p.uses).To(And(HaveKeyWithValue(mobile.HourKey, 1), Not(HaveKey(mobile.ShareKey)), Not(HaveKey(mobile.SignKey))))

			_, err = p.do("approve", id, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(p.uses).To(And(HaveKeyWithValue(mobile.HourKey, 1), HaveKeyWithValue(mobile.ShareKey, 1), HaveKeyWithValue(mobile.SignKey, 1)))
			Expect(network.Opened()).To(Equal([]string{"alice-iphone"}))
			Expect(network.State(ctx).Releases).To(HaveLen(1))
			overview = must(p.do("log", "", ""))
			Expect(overview["open"]).To(HaveLen(1), "the vault has not acted yet")
			Expect(overview["waiting"]).To(BeEmpty())
		})

		It("records nothing when somebody does not show their face", func() {
			id := network.Request(ctx, "deploy", true)
			network.Observe(ctx)
			must(p.do("show", id, ""))
			p.refuses = errors.New("Face ID was cancelled")
			_, err := p.do("approve", id, "")
			Expect(err).To(MatchError(ContainSubstring("Face ID was cancelled")))
			Expect(network.State(ctx).Releases).To(BeEmpty())
			Expect(network.Opened()).To(BeEmpty())
		})

		DescribeTable("does not ask for a face when it can't approve", func(repository string, accepted bool, problem string) {
			id := network.Request(ctx, repository, accepted)
			network.Observe(ctx)
			shown, err := p.do("show", id, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(shown).To(HaveKeyWithValue("problem", problem))
			_, err = p.do("approve", id, "")
			Expect(err).To(MatchError(problem))
			Expect(p.uses[mobile.ShareKey]).To(BeZero())
			Expect(network.State(ctx).Releases).To(BeEmpty())
		},
			Entry("since Cedar refuses it", "payroll", true, "no rule of operation github-token permits it"),
			Entry("since the vault runs another release", "deploy", false, "acme/acme-aws-1 does not run a release that the policy accepts"),
		)

		It("reads nothing without a face, and asks again for a damaged or foreign hour", func() {
			p.refuses = errors.New("Face ID was cancelled")
			_, err := p.do("log", "", "")
			Expect(err).To(MatchError(ContainSubstring("Face ID was cancelled")))
			p.refuses = nil
			must(p.do("log", "", ""))
			Expect(p.uses[mobile.HourKey]).To(Equal(2))
			write(filepath.Join(p.identity.Directory, "reading.json"), []byte("{"))
			must(p.do("log", "", ""))
			Expect(p.uses[mobile.HourKey]).To(Equal(3))
			p.read = must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
			p.identity.ReadKey = must(vault.Point(p.read.Public()))
			must(p.do("log", "", ""))
			Expect(p.uses[mobile.HourKey]).To(Equal(4))
		})

		It("refuses a request without the key for shares", func() {
			id := network.Request(ctx, "deploy", true)
			_, err := p.do("refuse", id, "not during the freeze")
			Expect(err).NotTo(HaveOccurred())
			refusals := network.State(ctx).Refusals
			Expect(refusals).To(HaveLen(1))
			Expect(refusals[0].By + ": " + refusals[0].Body.Reason).To(Equal("acme/alice-iphone: not during the freeze"))
			Expect(p.uses[mobile.ShareKey]).To(BeZero())
			Expect(must(p.do("log", "", ""))).To(And(HaveKeyWithValue("open", HaveLen(1)), HaveKeyWithValue("waiting", BeEmpty())))
		})

		It("has nothing waiting once somebody else of its group agreed", func() {
			id := network.Request(ctx, "deploy", true)
			network.Observe(ctx)
			Expect(must(p.do("log", "", ""))).To(HaveKeyWithValue("waiting", Equal([]any{id})))
			network.Agree(ctx, "acme/bob-iphone", id)
			Expect(must(p.do("log", "", ""))).To(And(HaveKeyWithValue("open", HaveLen(1)), HaveKeyWithValue("waiting", BeEmpty())))
		})

		It("cannot suspend anybody, since it is no administrator", func() {
			_, err := p.do("suspend", "acme/bob-iphone", "lost")
			Expect(err).To(MatchError(ContainSubstring("a suspend is for administrators, and acme/alice-iphone is none")))
		})
	})
})
