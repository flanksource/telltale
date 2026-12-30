package cli

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/flanksource/clicky"
	"github.com/flanksource/commons-db/secret/keeper"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/keychain"
	"github.com/flanksource/telltale/pkg/vault/service"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/keychaintest"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

// writes hands on what a command says while it still runs.
type writes func(string)

func (w writes) Write(text []byte) (int, error) { w(string(text)); return len(text), nil }

func mustJSON(value any) []byte {
	GinkgoHelper()
	data, err := json.Marshal(value)
	Expect(err).NotTo(HaveOccurred())
	return data
}

var _ = Describe("telltale vault", func() {
	ctx := context.Background()
	var (
		directory string
		o         *network.Organization
	)
	write := func(name string, value any) string {
		GinkgoHelper()
		data, isRaw := value.([]byte)
		if !isRaw {
			var err error
			data, err = yaml.Marshal(value)
			Expect(err).NotTo(HaveOccurred())
		}
		path := filepath.Join(directory, name)
		Expect(os.WriteFile(path, data, 0o600)).To(Succeed())
		return path
	}
	try := func(identity, input string, args ...string) (string, error) {
		var output bytes.Buffer
		cmd := newVaultCommand()
		cmd.SetArgs(append([]string{"--identity", filepath.Join(directory, identity)}, args...))
		cmd.SetIn(strings.NewReader(input))
		cmd.SetOut(&output)
		cmd.SetErr(GinkgoWriter)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		err := cmd.ExecuteContext(ctx)
		return output.String(), err
	}
	run := func(identity, input string, args ...string) string {
		GinkgoHelper()
		output, err := try(identity, input, args...)
		Expect(err).NotTo(HaveOccurred(), strings.Join(args, " "))
		return output
	}

	BeforeEach(func() {
		directory = GinkgoT().TempDir()
		before := keychain.Items
		DeferCleanup(func() { keychain.Items = before })
		keychain.Items = keychaintest.Folder(filepath.Join(directory, "keychain"))
		o = network.Start(ctx, "acme")
		der, err := x509.MarshalPKCS8PrivateKey(o.Key)
		Expect(err).NotTo(HaveOccurred())
		write("admin.yaml", service.Person{Identity: service.Identity{Name: "acme/admin", Key: service.Key{Insecure: &service.InsecureKey{File: write("admin.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))}}, Network: write("network.yaml", o.Network), Directory: filepath.Join(directory, "admin")}})
	})

	It("never asks for a finger with --no-touch", func() {
		uses := filepath.Join(directory, "uses")
		point, err := vault.Point(o.Key.Public())
		Expect(err).NotTo(HaveOccurred())
		share, err := ecdh.P256().GenerateKey(rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		GinkgoT().Setenv("TELLTALE_ENCLAVE", write("helper", []byte("#!/bin/sh\nwhile IFS= read -r line; do echo \"$line\" >> '"+uses+"'; echo '{\"code\":\"cancelled\"}'; done\n")))
		Expect(os.Chmod(filepath.Join(directory, "helper"), 0o700)).To(Succeed())
		key := write("enclave.json", mustJSON(enclave.Pair{Sign: enclave.Key{Blob: []byte("sign"), Public: point}, Share: enclave.Key{Blob: []byte("share"), Public: share.PublicKey().Bytes()}}))
		write("mac.yaml", service.Person{Identity: service.Identity{Name: "acme/admin", Key: service.Key{Enclave: &service.EnclaveKey{File: key}}, Network: filepath.Join(directory, "network.yaml"), Directory: filepath.Join(directory, "mac")}})
		Expect(os.Mkdir(filepath.Join(directory, "mac"), 0o700)).To(Succeed())

		_, err = try("mac.yaml", "", "log", "--no-touch")
		Expect(err).To(MatchError(vault.ErrReadingOver))
		exit, has := errors.AsType[*ExitError](err)
		Expect(has).To(BeTrue())
		Expect(exit.Code).To(Equal(NeedsTouch))
		Expect(uses).NotTo(BeAnExistingFile(), "it does not even start the helper")
		_, err = try("mac.yaml", "", "log")
		Expect(err).To(MatchError(ContainSubstring("your finger was cancelled")))
		Expect(uses).To(BeAnExistingFile())
		Expect(run("admin.yaml", "", "log", "--no-touch")).To(ContainSubstring("waiting: []"), "other keys need no finger")
	})

	It("begins an organization that others can add", func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		point, err := vault.Point(key.Public())
		Expect(err).NotTo(HaveOccurred())
		genesis := write("genesis.yaml", vault.Genesis{Organization: "partner", Need: 1, Admins: []vault.Admin{{Name: "root", Key: point}}})
		seed := filepath.Join(directory, "partner.seed")
		args := []string{"init", genesis, "--url", "https://ledger.example", "--seed", seed}
		path := write("partner.yaml", []byte(run("admin.yaml", "", args...)))
		begun, err := vault.LoadNetwork(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(begun.Everybody()).To(Equal([]string{"partner"}))
		again := write("again.yaml", []byte(run("admin.yaml", "", args...)))
		second, err := vault.LoadNetwork(again)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Organizations[0].Ledger.Key).To(Equal(begun.Organizations[0].Ledger.Key), "the seed is kept")
	})

	It("adds an administrator without a hub, who then removes the first one", func() {
		path := write("shown.yaml", []byte(run("admin.yaml", "", "network", "show")))
		Expect(os.Mkdir(filepath.Join(directory, "carla"), 0o700)).To(Succeed())
		prepare := []string{"admins", "prepare", path, "--name", "acme/carla", "--person", "carla", "--in", "keychain"}
		prepared := write("carla.yaml", []byte(run("carla/me.yaml", "", prepare...)))
		_, err := try("carla/me.yaml", "", prepare...)
		Expect(err).To(MatchError(ContainSubstring("is there already")))

		_, err = try("admin.yaml", "", "admins", "add", "carla", "--person", "mallory", "--from", prepared)
		Expect(err).To(MatchError(ContainSubstring("is of carla, person carla")))
		run("admin.yaml", "", "record", write("add.json", []byte(run("admin.yaml", "", "admins", "add", "carla", "--person", "carla", "--from", prepared))))
		_, err = try("admin.yaml", "", "admins", "remove", "admin")
		Expect(err).To(MatchError(ContainSubstring("another administrator has to remove you")))

		run("carla/me.yaml", "", "record", write("remove.json", []byte(run("carla/me.yaml", "", "admins", "remove", "admin", "--reason", "left"))))
		var now vault.Administrators
		Expect(yaml.Unmarshal([]byte(run("carla/me.yaml", "", "admins")), &now)).To(Succeed())
		Expect(now.Admins).To(HaveExactElements(HaveField("Name", "carla")))
		Expect([]any{now.Revision, now.Need, now.Reason}).To(Equal([]any{2, 1, "left"}))
		_, err = try("admin.yaml", "", "admins")
		Expect(err).To(MatchError(ContainSubstring("nobody knows acme/admin")))

		later := write("later.yaml", []byte(run("carla/me.yaml", "", "network", "show")))
		known, err := vault.LoadNetwork(later)
		Expect(err).NotTo(HaveOccurred())
		Expect(known.Organizations[0].Administrators).To(HaveLen(2), "for a partner who comes later")
	})

	It("lets an administrator join by three words at a hub", func(ctx SpecContext) {
		h, err := hub.New(ctx, hub.Options{Directory: GinkgoT().TempDir(), Key: keeper.NewLocal([32]byte{1}), Organizations: []string{o.Organizations[0].Ledger.Genesis}, Client: http.DefaultClient, Interval: 50 * time.Millisecond})
		Expect(err).NotTo(HaveOccurred())
		server := httptest.NewServer(h)
		running, stop := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan struct{})
		go func() { defer close(done); h.Run(running) }()
		DeferCleanup(func() { server.Close(); stop(); <-done; Expect(h.Close()).To(Succeed()) })
		run("admin.yaml", "", "hub", "connect", server.URL)

		_, err = try("admin.yaml", "", "admins", "add", "carla", "--person", "carla", "--need", "3")
		Expect(err).To(MatchError(ContainSubstring("3 people cannot have to sign where there are 2")), "before anybody is invited")
		Expect(os.Mkdir(filepath.Join(directory, "carla"), 0o700)).To(Succeed())
		joined := make(chan error, 1)
		var said string
		cmd := newVaultCommand()
		cmd.SetArgs([]string{"--identity", filepath.Join(directory, "admin.yaml"), "admins", "add", "carla", "--person", "carla"})
		cmd.SetIn(strings.NewReader("yes\n"))
		cmd.SetOut(GinkgoWriter)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetErr(writes(func(text string) {
			said += text
			if _, link, found := strings.Cut(text, "Link:"); found {
				link, _, _ = strings.Cut(strings.TrimSpace(link), "\n")
				go func() {
					_, err := try("carla/me.yaml", "", "join", link, "--administrator", "--in", "keychain", "--every", "50ms")
					joined <- err
				}()
			}
		}))
		Expect(cmd.ExecuteContext(ctx)).To(Succeed())
		Eventually(ctx, joined).WithTimeout(20 * time.Second).Should(Receive(BeNil()))
		Expect(said).To(And(ContainSubstring("joined as acme/carla"), ContainSubstring("Any administrator can remove the others")))
		Expect(filepath.Join(directory, "carla", "joining.json")).NotTo(BeAnExistingFile())
		run("carla/me.yaml", "", "admins", "remove", "admin", "--share")
		Expect(run("carla/me.yaml", "", "admins")).To(And(ContainSubstring("name: carla"), Not(ContainSubstring("name: admin"))))
	})

	It("enrols a device whose keys it made, shares a secret and asks for its use", func() {
		var made service.Made
		Expect(yaml.Unmarshal([]byte(run("admin.yaml", "", "keys", "--in", "keychain", filepath.Join(directory, "alice"))), &made)).To(Succeed())
		_, err := try("admin.yaml", "", "keys", "--in", "keychain", filepath.Join(directory, "alice"))
		Expect(err).To(MatchError(ContainSubstring("already")), "keys are never replaced")

		alice := vault.Member{Organization: "acme", Name: "alice-iphone", Role: vault.RoleDevice, Person: "alice", SignKey: made.SignKey, ShareKey: made.ShareKey}
		alice.Device = o.Attest(alice, vault.Simulated)
		share, err := ecdh.P256().GenerateKey(rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		arn := func(service, rest string) string { return "arn:aws:" + service + ":us-east-1:111111111111:" + rest }
		cloud := vault.Member{Organization: "acme", Name: "acme-aws-1", Role: vault.RoleVault, URL: "http://127.0.0.1:1", SignKey: made.ShareKey, ShareKey: share.PublicKey().Bytes(), AWS: &vault.AWS{Account: "111111111111", Region: "us-east-1", Issuer: "https://issuer.example",
			Role: arn("iam", "role/vault"), ObserverRole: arn("iam", "role/observer"), Key: arn("kms", "key/1"), Trail: arn("cloudtrail", "trail/vault"), Bucket: "logs", Canaries: []string{arn("secretsmanager", "secret:a")}, Probe: arn("secretsmanager", "secret:b")}}
		for _, member := range []vault.Member{alice, cloud} {
			draft := write("draft.json", []byte(run("admin.yaml", "", "enrol", write("member.yaml", member))))
			run("admin.yaml", "", "record", draft)
			_, err := try("admin.yaml", "", "sign", draft)
			Expect(err).NotTo(HaveOccurred())
		}

		text, err := os.ReadFile("../../examples/vault/partner-deploy.yaml")
		Expect(err).NotTo(HaveOccurred())
		document := strings.NewReplacer("[acme, partner]", "[acme]", "    - {name: partner-people, need: 1, members: [carol-iphone, dan-mac]}\n", "", "[alice-iphone, alice-mac, bob-iphone]", "[alice-iphone]",
			"need: 2, members: [acme-aws-1, acme-aws-2, partner-aws]", "need: 1, members: [acme-aws-1]", "  witnesses: {need: 1, members: [acme-aws-1, partner-aws]}\n", "", "[acme-aws-1, partner-aws]", "[acme-aws-1]", "{need: 2, independent: 1}", "{need: 1, independent: 0}").Replace(string(text))
		path := write("policy.yaml", []byte(document))
		run("admin.yaml", "", "policy", "validate", path)
		run("admin.yaml", "", "record", write("policy.json", []byte(run("admin.yaml", "", "policy", "apply", path))))
		run("admin.yaml", "", "record", write("put.json", []byte(run("admin.yaml", "the key", "put", "github-app-key"))))
		_, err = try("admin.yaml", "", "put", "github-app-key")
		Expect(err).To(MatchError(ContainSubstring("there is no secret on stdin")))

		_, err = try("admin.yaml", "", "request", "github-app-key", "github-token", "--input", "repository=deploy", "--reason", "deploy v1.4.0", "--wait", "10ms")
		Expect(err).To(MatchError(ContainSubstring("there is no result yet: ask again with telltale vault result")))
		overview := run("admin.yaml", "", "log")
		Expect(overview).To(And(ContainSubstring("github-app-key: 1"), ContainSubstring("reason: deploy v1.4.0"), Not(ContainSubstring("ignored"))))
		var state struct{ Open []struct{ ID string } }
		Expect(yaml.Unmarshal([]byte(overview), &state)).To(Succeed())
		Expect(run("admin.yaml", "", "show", state.Open[0].ID)).To(ContainSubstring("problem: the executor has not offered to do it"))
		Expect(run("admin.yaml", "", "show", state.Open[0].ID)).To(And(ContainSubstring("policy: partner-deploy, revision 1"), ContainSubstring("kind: issue")))
		_, err = try("admin.yaml", "", "result", state.Open[0].ID)
		Expect(err).To(MatchError(client.ErrNoResult), "it kept the key")
		_, err = try("admin.yaml", "", "result", "../admin")
		Expect(err).To(MatchError(ContainSubstring("is not a request")))
		_, err = try("admin.yaml", "", "request", "github-app-key", "github-token", "--input", "repository=deploy", "--input-file", "repository="+path)
		Expect(err).To(MatchError(ContainSubstring("repository is given twice")))
		_, err = try("admin.yaml", "", "request", "github-app-key", "github-token", "--input-file", "repository="+filepath.Join(directory, "missing"))
		Expect(err).To(MatchError(os.ErrNotExist))
		asJSON := func(value any, args ...string) {
			GinkgoHelper()
			saved := *clicky.Flags
			defer func() { *clicky.Flags = saved; clicky.UseFormatter(saved.FormatOptions) }()
			var output bytes.Buffer
			root := NewRoot("test")
			root.SetOut(&output)
			root.SetArgs(append([]string{"vault", "--identity", filepath.Join(directory, "admin.yaml"), "--json"}, args...))
			Expect(root.ExecuteContext(ctx)).To(Succeed())
			Expect(json.Unmarshal(output.Bytes(), value)).To(Succeed(), output.String())
		}
		var overall client.Overall
		asJSON(&overall, "log")
		Expect(overall.Secrets).To(Equal(map[string]int{"github-app-key": 1}))
		Expect(overall.Open).To(HaveLen(1))
		var shown client.Shown
		asJSON(&shown, "show", state.Open[0].ID)
		Expect(shown.Problem).To(Equal("the executor has not offered to do it"))
		Expect([]any{shown.ID, shown.Operation, shown.Input, shown.Reason, shown.Expires}).To(Equal([]any{state.Open[0].ID, "github-token", map[string]any{"repository": "deploy"}, "deploy v1.4.0", overall.Open[0].Expires}))
		_, err = try("admin.yaml", "", "approve", state.Open[0].ID)
		Expect(err).To(MatchError("acme/admin has no key for shares"))
		run("admin.yaml", "", "refuse", state.Open[0].ID, "--reason", "not today")
		Expect(run("admin.yaml", "", "show", state.Open[0].ID)).To(ContainSubstring("acme/admin: not today"))
		_, err = try("admin.yaml", "", "suspend", "acme/alice-iphnoe", "--reason", "lost")
		Expect(err).To(MatchError(ContainSubstring("acme/alice-iphnoe is not enrolled")))
		run("admin.yaml", "", "suspend", "acme/alice-iphone", "--reason", "lost")
	})
})
