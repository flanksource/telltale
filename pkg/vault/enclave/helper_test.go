package enclave_test

import (
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/enclave"
)

func TestEnclave(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Secure Enclave")
}

var _ = Describe("telltale-enclave", func() {
	var folder string
	// says is a helper that keeps what it was asked, and gives one answer.
	says := func(name, answer string, status string) string {
		GinkgoHelper()
		path := filepath.Join(folder, name)
		Expect(os.WriteFile(path, []byte("#!/bin/sh\nIFS= read -r line\nprintf '%s' \"$line\" > \""+folder+"/asked\"\nprintf '%s' '"+answer+"'\nexit "+status+"\n"), 0o700)).To(Succeed())
		return path
	}

	BeforeEach(func() {
		folder = GinkgoT().TempDir()
		GinkgoT().Setenv("PATH", folder)
		GinkgoT().Setenv("TELLTALE_ENCLAVE", "")
	})

	DescribeTable("says what to do when the Mac refuses", func(code enclave.Code, advice string) {
		GinkgoT().Setenv("TELLTALE_ENCLAVE", says("helper", `{"code":"`+string(code)+`","message":"what macOS said"}`, "1"))
		Expect(enclave.Check(enclave.Person)).To(MatchError(And(ContainSubstring(advice), Not(ContainSubstring("exit status")))))
	},
		Entry(nil, enclave.Cancelled, "was cancelled"),
		Entry(nil, enclave.Locked, "unlock this Mac first"),
		Entry(nil, enclave.NoEnclave, "--in keychain"),
		Entry(nil, enclave.NoFinger, "add a finger in System Settings"),
		Entry(nil, enclave.NotRecognized, "try again"),
		Entry(nil, enclave.FingersChanged, "make new keys"),
		Entry(nil, enclave.Unusable, "of another Mac or damaged"),
		Entry(nil, enclave.BadRequest, "of another version than telltale"),
		Entry("something new", enclave.Code("other"), "what macOS said"),
	)

	It("says what a helper printed that answers with nothing", func() {
		path := says("helper", "", "3")
		GinkgoT().Setenv("TELLTALE_ENCLAVE", path)
		Expect(enclave.Check(enclave.Person)).To(MatchError(And(ContainSubstring(path), ContainSubstring("exit status 3"))))
	})

	It("is the one that the environment names, and no other", func() {
		says("telltale-enclave", "{}", "0")
		GinkgoT().Setenv("TELLTALE_ENCLAVE", filepath.Join(folder, "gone"))
		_, err := enclave.Find()
		Expect(err).To(MatchError(And(ContainSubstring("TELLTALE_ENCLAVE"), ContainSubstring("gone"))))
	})

	It("stays for everything that one touch is for, and starts again for the next", func() {
		log := filepath.Join(folder, "log")
		path := filepath.Join(folder, "stays")
		Expect(os.WriteFile(path, []byte("#!/bin/sh\necho \"start $1\" >> \""+log+"\"\nwhile IFS= read -r line; do\n  case \"$line\" in\n  *refused*) echo refused >> \""+log+"\"; echo '{\"code\":\"cancelled\"}';;\n  *) echo used >> \""+log+"\"; echo '{\"signature\":\"c2lnbmVk\",\"secret\":\"c2VjcmV0\"}';;\n  esac\ndone\n"), 0o700)).To(Succeed())
		GinkgoT().Setenv("TELLTALE_ENCLAVE", path)
		private, err := ecdh.P256().GenerateKey(rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		touch := &enclave.Touch{}
		key := enclave.Key{Blob: []byte("blob"), Public: private.PublicKey().Bytes(), Reason: "approve", Touch: touch}
		signer, err := enclave.NewSigner(key)
		Expect(err).NotTo(HaveOccurred())
		share, err := enclave.NewExchanger(key)
		Expect(err).NotTo(HaveOccurred())
		signs := func() error {
			_, err := signer.Sign(rand.Reader, make([]byte, 32), crypto.SHA256)
			return err
		}

		Expect(share.ECDH(private.PublicKey())).To(Equal([]byte("secret")))
		signer.Reason = "refused"
		Expect(signs()).To(MatchError(&enclave.Error{Code: enclave.Cancelled}))
		signer.Reason = "approve"
		Expect(signs()).To(Succeed())
		Expect(touch.Close()).To(Succeed())
		Expect(signs()).To(Succeed())
		Expect(touch.Close()).To(Succeed())
		said, err := os.ReadFile(log)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(said)).To(Equal("start serve\nused\nrefused\nused\nstart serve\nused\n"))
	})

	It("is found again after it moved, since no key has its path", func() {
		sign, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		point, err := vault.Point(sign.Public())
		Expect(err).NotTo(HaveOccurred())
		// As earlier versions wrote it.
		old, err := json.Marshal(map[string]any{"helper": "/gone/telltale-enclave", "blob": []byte("blob"), "public": point})
		Expect(err).NotTo(HaveOccurred())
		file := filepath.Join(folder, "key.json")
		Expect(os.WriteFile(file, old, 0o600)).To(Succeed())
		key, err := enclave.Load(file, "sign a draft")
		Expect(err).NotTo(HaveOccurred())
		key.Fingers = []byte("fingers")
		signer, err := enclave.NewSigner(key)
		Expect(err).NotTo(HaveOccurred())

		GinkgoT().Setenv("TELLTALE_ENCLAVE", says("moved", `{"signature":"c2lnbmVk"}`, "0"))
		Expect(signer.Sign(rand.Reader, make([]byte, 32), crypto.SHA256)).To(Equal([]byte("signed")))
		asked, err := os.ReadFile(filepath.Join(folder, "asked"))
		Expect(err).NotTo(HaveOccurred())
		Expect(asked).To(MatchJSON(`{"op":"sign","key":"YmxvYg==","fingers":"ZmluZ2Vycw==","digest":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","reason":"sign a draft"}`))
		written, err := json.Marshal(key)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(written)).NotTo(ContainSubstring("helper"))
	})
})
