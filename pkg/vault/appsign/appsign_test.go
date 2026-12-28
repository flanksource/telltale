package appsign

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	macho "github.com/blacktop/go-macho"
	"github.com/blacktop/go-macho/pkg/codesign"
	"github.com/blacktop/go-macho/pkg/codesign/types"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"howett.net/plist"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

func TestAppSign(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Signing apps") }

const infoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>main</string>
<key>CFBundleIdentifier</key><string>com.example.app</string>
<key>CFBundlePackageType</key><string>APPL</string>
</dict></plist>`

const sealed = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>files</key><dict/>
<key>files2</key><dict>
<key>MacOS/helper</key><dict><key>cdhash</key><data>AAAA</data><key>requirement</key><string>cdhash H"00"</string></dict>
</dict>
<key>rules</key><dict><key>^Resources/</key><true/></dict>
<key>rules2</key><dict>
<key>^.*</key><true/>
<key>^Info\.plist$</key><dict><key>omit</key><true/><key>weight</key><real>20</real></dict>
<key>^MacOS/</key><dict><key>nested</key><true/><key>weight</key><real>10</real></dict>
</dict>
</dict></plist>`

// certificates are a chain like Apple's for a Developer ID, of keys made here.
func certificates(team ...string) (chain []byte, key *rsa.PrivateKey) {
	GinkgoHelper()
	exists := func(last ...int) []pkix.Extension {
		return []pkix.Extension{{Id: append(asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6}, last...), Value: []byte{5, 0}}}
	}
	issue := func(name string, parent *x509.Certificate, by *rsa.PrivateKey, extensions []pkix.Extension, ca bool) (*x509.Certificate, *rsa.PrivateKey) {
		made, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name, OrganizationalUnit: team}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: ca, BasicConstraintsValid: true, ExtraExtensions: extensions, KeyUsage: x509.KeyUsageDigitalSignature}
		if ca {
			template.KeyUsage = x509.KeyUsageCertSign
		} else {
			template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}
		}
		if parent == nil {
			parent, by = template, made
		}
		der, err := x509.CreateCertificate(rand.Reader, template, parent, made.Public(), by)
		Expect(err).NotTo(HaveOccurred())
		certificate, err := x509.ParseCertificate(der)
		Expect(err).NotTo(HaveOccurred())
		return certificate, made
	}
	root, rootKey := issue("Test root", nil, nil, nil, true)
	ca, caKey := issue("Test CA", root, rootKey, exists(2, 6), true)
	leaf, leafKey := issue("Test application", ca, caKey, exists(1, 13), false)
	for _, c := range []*x509.Certificate{leaf, ca, root} {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return chain, leafKey
}

// built is a program for each architecture, which takes long enough to make once.
var built = sync.OnceValues(func() (programs [][]byte, err error) {
	folder, err := os.MkdirTemp("", "appsign")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(folder)) }()
	source := filepath.Join(folder, "main.go")
	if err := os.WriteFile(source, []byte("package main\n\nfunc main() { println(\"ran\") }\n"), 0o600); err != nil {
		return nil, err
	}
	for _, architecture := range []string{"amd64", "arm64"} {
		output := filepath.Join(folder, architecture)
		build := exec.Command("go", "build", "-o", output, source) //nolint:gosec // a program of this test
		build.Env = append(os.Environ(), "GOOS=darwin", "CGO_ENABLED=0", "GOWORK=off", "GOARCH="+architecture)
		if said, err := build.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("%w: %s", err, said)
		}
		data, err := os.ReadFile(output) //nolint:gosec // made here
		if err != nil {
			return nil, err
		}
		programs = append(programs, data)
	}
	return programs, nil
})

// newProgram is one for both architectures, that was signed ad hoc.
func newProgram(id string, info []byte, flags types.CDFlag) []byte {
	GinkgoHelper()
	programs, err := built()
	Expect(err).NotTo(HaveOccurred())
	var slices []slice
	for _, data := range programs {
		file, err := macho.NewFile(bytes.NewReader(data))
		Expect(err).NotTo(HaveOccurred())
		Expect(file.CodeSign(&codesign.Config{ID: id, Flags: flags, InfoPlist: info})).To(Succeed())
		var signed bytes.Buffer
		Expect(file.SaveBuffer(&signed)).To(Succeed())
		slices = append(slices, slice{cpu: file.CPU, subCPU: file.SubCPU, data: signed.Bytes()})
	}
	return joinSlices(slices)
}

func newApp(flags types.CDFlag) string {
	GinkgoHelper()
	app := filepath.Join(GinkgoT().TempDir(), "Example.app")
	for _, folder := range []string{"MacOS", "_CodeSignature"} {
		Expect(os.MkdirAll(filepath.Join(app, "Contents", folder), 0o750)).To(Succeed())
	}
	write := func(name string, data []byte, mode os.FileMode) {
		Expect(os.WriteFile(filepath.Join(app, "Contents", name), data, mode)).To(Succeed())
	}
	write("Info.plist", []byte(infoPlist), 0o600)
	write("_CodeSignature/CodeResources", []byte(sealed), 0o600)
	write("MacOS/helper", newProgram("helper", nil, flags), 0o700)
	write("MacOS/main", newProgram("com.example.app", []byte(infoPlist), flags), 0o700)
	return app
}

// approve signs as the vault does, once enough people agreed.
func approve(list string, key *rsa.PrivateKey) *sign.Signatures {
	GinkgoHelper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	Expect(err).NotTo(HaveOccurred())
	secret := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	result, err := operation.Do(context.Background(), &sign.Batch{}, operation.Use{Secret: secret, Input: map[string]any{"digests": list}})
	Expect(err).NotTo(HaveOccurred())
	return result.(*sign.Signatures)
}

func contents(app string) map[string]string {
	GinkgoHelper()
	files := map[string]string{}
	for _, name := range []string{"MacOS/main", "MacOS/helper", "_CodeSignature/CodeResources"} {
		data, err := os.ReadFile(filepath.Join(app, "Contents", name))
		Expect(err).NotTo(HaveOccurred())
		files[name] = string(data)
	}
	return files
}

var _ = Describe("signing an app with the vault", Ordered, func() {
	const runtimeFlags = types.ADHOC | types.RUNTIME
	var (
		chain []byte
		key   *rsa.PrivateKey
		app   string
	)
	BeforeAll(func() { chain, key = certificates("TEAM123456") })
	BeforeEach(func() { app = newApp(runtimeFlags) })

	prepare := func() (*Request, string) {
		GinkgoHelper()
		request, err := Prepare(app, chain, time.Now())
		Expect(err).NotTo(HaveOccurred())
		return request, request.Digests
	}

	It("signs every program of it with one list", func(ctx context.Context) {
		before := contents(app)
		request, list := prepare()
		digests, err := policy.ParseDigests(list)
		Expect(err).NotTo(HaveOccurred())
		var names []string
		for _, d := range digests {
			names = append(names, d.Name)
		}
		Expect(names).To(Equal([]string{"MacOS/helper (x86_64)", "MacOS/helper (arm64)", "MacOS/main (x86_64)", "MacOS/main (arm64)"}))
		Expect(contents(app)).To(Equal(before), "it only looks before somebody agreed")

		Expect(request.Finish(ctx, app, approve(list, key), nil)).To(Succeed())

		signed := contents(app)
		var resources struct {
			Files2 map[string]struct {
				CDHash      []byte `plist:"cdhash"`
				Requirement string `plist:"requirement"`
			} `plist:"files2"`
		}
		_, err = plist.Unmarshal([]byte(signed["_CodeSignature/CodeResources"]), &resources)
		Expect(err).NotTo(HaveOccurred())
		fat, err := macho.NewFatFile(bytes.NewReader([]byte(signed["MacOS/helper"])))
		Expect(err).NotTo(HaveOccurred())
		first := fat.Arches[0].CodeSignature().CodeDirectories[0]
		Expect(first).To(HaveField("ID", "helper"))
		Expect(first).To(HaveField("TeamID", "TEAM123456"))
		Expect(first.Header.Flags).To(Equal(types.RUNTIME))
		Expect(first.CDHash).To(HavePrefix(hex.EncodeToString(resources.Files2["MacOS/helper"].CDHash)))
		Expect(resources.Files2["MacOS/helper"].CDHash).To(HaveLen(20))
		Expect(resources.Files2["MacOS/helper"].Requirement).To(And(ContainSubstring(`identifier`), ContainSubstring(`TEAM123456`)))

		if runtime.GOOS != "darwin" {
			return
		}
		output, err := exec.Command("codesign", "--verify", "--deep", "--strict", "--verbose=4", app).CombinedOutput() //nolint:gosec // an app of this test
		Expect(err).NotTo(HaveOccurred(), string(output))
		Expect(string(output)).To(ContainSubstring("satisfies its Designated Requirement"))
	})

	It("signs a program that macOS runs", func() {
		if runtime.GOOS != "darwin" {
			Skip("only macOS runs it")
		}
		// macOS runs a program with a team only if Apple issued the certificate.
		noTeam, key := certificates()
		at := time.Now()
		certificates, err := readChain(noTeam, at)
		Expect(err).To(MatchError(ContainSubstring("is not a Developer ID")))
		Expect(certificates).To(BeNil())
		for block, rest := pem.Decode(noTeam); block != nil; block, rest = pem.Decode(rest) {
			c, err := x509.ParseCertificate(block.Bytes)
			Expect(err).NotTo(HaveOccurred())
			certificates = append(certificates, c)
		}
		data, err := os.ReadFile(filepath.Join(app, "Contents", "MacOS", "helper"))
		Expect(err).NotTo(HaveOccurred())
		signed, _, err := program{name: "helper", data: data}.sign(certificates, func(_ string, codeDirectory []byte) ([]byte, error) {
			attributes, err := signedAttributes(codeDirectory, at)
			Expect(err).NotTo(HaveOccurred())
			digest := sha256.Sum256(attributes)
			signature, err := key.Sign(rand.Reader, digest[:], crypto.SHA256)
			Expect(err).NotTo(HaveOccurred())
			return detached(certificates, attributes, signature, nil)
		})
		Expect(err).NotTo(HaveOccurred())
		path := filepath.Join(GinkgoT().TempDir(), "helper")
		Expect(os.WriteFile(path, signed, 0o700)).To(Succeed()) //nolint:gosec // it has to run
		output, err := exec.Command(path).CombinedOutput()      //nolint:gosec // a program of this test
		Expect(err).NotTo(HaveOccurred(), string(output))
		Expect(string(output)).To(Equal("ran\n"))
	})

	DescribeTable("leaves the app as it was", func(ctx context.Context, change func(*sign.Signatures), message string) {
		request, list := prepare()
		signed := approve(list, key)
		change(signed)
		before := contents(app)
		Expect(request.Finish(ctx, app, signed, nil)).To(MatchError(ContainSubstring(message)))
		Expect(contents(app)).To(Equal(before))
	},
		Entry("with a signature missing", func(s *sign.Signatures) { s.Signatures = s.Signatures[:3] }, "MacOS/main (arm64): there is no signature"),
		Entry("with one too many", func(s *sign.Signatures) {
			s.Signatures = append(s.Signatures, sign.Named{Name: "other"})
		}, "5 signatures"),
		Entry("with two swapped", func(s *sign.Signatures) {
			s.Signatures[0].Signature, s.Signatures[1].Signature = s.Signatures[1].Signature, s.Signatures[0].Signature
		}, "MacOS/helper (x86_64): the signature is not by the key of the certificate"),
		Entry("with those of another key", func(s *sign.Signatures) {
			_, other := certificates("TEAM123456")
			digest, err := hex.DecodeString(s.Signatures[3].SHA256)
			Expect(err).NotTo(HaveOccurred())
			s.Signatures[3].Signature, err = other.Sign(rand.Reader, digest, crypto.SHA256)
			Expect(err).NotTo(HaveOccurred())
		}, "MacOS/main (arm64): the signature is not by the key of the certificate"),
	)

	It("does not sign an app that changed after somebody agreed", func(ctx context.Context) {
		request, list := prepare()
		changed := newProgram("changed", nil, runtimeFlags)
		Expect(os.WriteFile(filepath.Join(app, "Contents", "MacOS", "helper"), changed, 0o600)).To(Succeed())
		Expect(request.Finish(ctx, app, approve(list, key), nil)).To(MatchError(ContainSubstring("MacOS/helper (x86_64): it changed after it was prepared")))
	})

	It("needs the hardened runtime", func() {
		_, err := Prepare(newApp(types.ADHOC), chain, time.Now())
		Expect(err).To(MatchError(ContainSubstring("hardened runtime")))
	})

	DescribeTable("needs a Developer ID certificate that is valid", func(certificates func() []byte, at time.Duration, message string) {
		_, err := Prepare(app, certificates(), time.Now().Add(at))
		Expect(err).To(MatchError(ContainSubstring(message)))
	},
		Entry("and not over", func() []byte { return chain }, 2*time.Hour, "is not valid at"),
		Entry("with those that issued it", func() []byte {
			block, _ := pem.Decode(chain)
			return pem.EncodeToMemory(block)
		}, time.Duration(0), "up to the root"),
		Entry("and is one", func() []byte { return nil }, time.Duration(0), "no certificate"),
	)

	It("puts in the time that the server gave", func(ctx context.Context) {
		request, list := prepare()
		var asked [][]byte
		stamp := func(_ context.Context, signature []byte) ([]byte, error) {
			asked = append(asked, signature)
			return asn1.Marshal(struct{ Token string }{"stamped"})
		}
		signed := approve(list, key)
		Expect(request.Finish(ctx, app, signed, stamp)).To(Succeed())
		Expect(asked).To(HaveLen(4))
		Expect(asked[0]).To(Equal(signed.Signatures[0].Signature))
		Expect(contents(app)["MacOS/main"]).To(ContainSubstring("stamped"))
	})
})
