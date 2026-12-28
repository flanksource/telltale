package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
)

const examplePolicy = "../../examples/vault/partner-deploy.yaml"

func runVault(ctx context.Context, args ...string) (stdout, stderr string, err error) {
	var out, notes bytes.Buffer
	cmd := newVaultCommand()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&notes)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err = cmd.ExecuteContext(ctx)
	return out.String(), notes.String(), err
}

var _ = Describe("telltale vault aws init", func() {
	const (
		stack  = "arn:aws:cloudformation:eu-west-1:123456789012:stack/telltale-vault-acme-aws-1/1"
		public = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEaxfR8uEsQkf4vOblY6RA8ncDfYEt6zOg9KE5RdiYwpZP40Li/hp/m47n60p8D54WK84zV2sxXs7LtkBoN79R9Q=="
	)
	var (
		asked  []string
		exists bool
		broken bool
		token  string
	)
	args := []string{"aws", "init", examplePolicy, "--vault", "acme-aws-1", "--organization", "acme", "--region", "eu-west-1"}

	BeforeEach(func() {
		asked, exists, broken = nil, false, false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.ParseForm()).To(Succeed())
			action := r.Form.Get("Action")
			if target := r.Header.Get("X-Amz-Target"); target != "" {
				action = target
			}
			asked = append(asked, action)
			refuse := func(code, message string) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`<E><Error><Code>` + code + `</Code><Message>` + message + `</Message></Error></E>`))
			}
			answer := ""
			switch action {
			case "GetCallerIdentity":
				answer = `<GetCallerIdentityResult><Account>123456789012</Account></GetCallerIdentityResult>`
			case "GetOutboundWebIdentityFederationInfo":
				refuse("FeatureDisabled", "off")
				return
			case "EnableOutboundWebIdentityFederation":
				answer = `<EnableOutboundWebIdentityFederationResult><IssuerIdentifier>https://issuer</IssuerIdentifier></EnableOutboundWebIdentityFederationResult>`
			case "DescribeStacks":
				if !exists {
					refuse("ValidationError", "Stack with id x does not exist")
					return
				}
				answer = `<DescribeStacksResult><Stacks><member><StackId>` + stack + `</StackId><StackName>telltale-vault-acme-aws-1</StackName><StackStatus>CREATE_COMPLETE</StackStatus><Outputs>`
				for _, name := range []string{"Role", "InstanceProfile", "ObserverRole", "Key", "SigningKey", "Trail", "Bucket", "Canary", "Probe"} {
					answer += `<member><OutputKey>` + name + `</OutputKey><OutputValue>the-` + name + `</OutputValue></member>`
				}
				answer += `</Outputs></member></Stacks></DescribeStacksResult>`
			case "CreateChangeSet":
				answer = `<CreateChangeSetResult><Id>change</Id><StackId>` + stack + `</StackId></CreateChangeSetResult>`
			case "DescribeChangeSet":
				answer = `<DescribeChangeSetResult><Status>CREATE_COMPLETE</Status><Changes><member><ResourceChange><Action>Add</Action><LogicalResourceId>Key</LogicalResourceId><ResourceType>AWS::KMS::Key</ResourceType></ResourceChange></member></Changes></DescribeChangeSetResult>`
			case "ExecuteChangeSet":
				if broken {
					refuse("InvalidChangeSetStatus", "it cannot be executed")
					return
				}
				token, exists = r.Form.Get("ClientRequestToken"), true
			case "DescribeStackEvents":
				answer = `<DescribeStackEventsResult><StackEvents><member><ClientRequestToken>` + token + `</ClientRequestToken><PhysicalResourceId>` + stack + `</PhysicalResourceId><ResourceStatus>CREATE_COMPLETE</ResourceStatus></member></StackEvents></DescribeStackEventsResult>`
			case "TrentService.GetPublicKey":
				_, _ = w.Write([]byte(`{"PublicKey":"` + public + `"}`))
				return
			}
			_, _ = w.Write([]byte(`<R>` + answer + `</R>`))
		}))
		DeferCleanup(server.Close)
		for name, value := range map[string]string{"AWS_ENDPOINT_URL": server.URL, "AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "test", "AWS_SESSION_TOKEN": "", "AWS_PROFILE": "", "AWS_CONFIG_FILE": os.DevNull, "AWS_SHARED_CREDENTIALS_FILE": os.DevNull} {
			GinkgoT().Setenv(name, value)
		}
	})

	It("only shows what it would do, until it is told to", func(ctx SpecContext) {
		stdout, stderr, err := runVault(ctx, args...)
		Expect(err).NotTo(HaveOccurred())
		Expect(stdout).To(ContainSubstring("AWS::KMS::Key"))
		Expect(stderr).To(And(ContainSubstring("account 123456789012, region eu-west-1"), ContainSubstring("365 days"), ContainSubstring("identity tokens"), ContainSubstring("Nothing was changed"),
			ContainSubstring("Rule: {DefaultRetention: {Mode: COMPLIANCE, Days: 365}}"), ContainSubstring("→ AWS cloudformation CreateChangeSet\n    Capabilities.member.1: CAPABILITY_IAM\n"), ContainSubstring("→ AWS sts GetCallerIdentity")))
		Expect(asked).To(ContainElement("DeleteChangeSet"))
		Expect(asked).NotTo(ContainElement("ExecuteChangeSet"))
		Expect(asked).NotTo(ContainElement("EnableOutboundWebIdentityFederation"))
	})

	It("makes it, and prints what the vault is enrolled with", func(ctx SpecContext) {
		stdout, stderr, err := runVault(ctx, append(args, "--apply", "--account", "123456789012")...)
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).To(And(ContainSubstring("the-InstanceProfile"), ContainSubstring("→ AWS cloudformation ExecuteChangeSet\n    ChangeSetName: change\n"), ContainSubstring("→ AWS kms GetPublicKey\n    KeyId: the-Key"), ContainSubstring("key: {awsKMS: {keyID: the-SigningKey, region: eu-west-1}}")))
		var member vault.Member
		Expect(yaml.Unmarshal([]byte(stdout[strings.Index(stdout, "aws:"):]), &member)).To(Succeed())
		Expect(member.ShareKey).To(HaveLen(65))
		Expect(member.SignKey).To(HaveLen(65))
		member.ShareKey, member.SignKey = nil, nil
		Expect(member).To(Equal(vault.Member{Organization: "acme", Name: "acme-aws-1", Role: vault.RoleVault, AWS: &vault.AWS{
			Account: "123456789012", Region: "eu-west-1", Issuer: "https://issuer", Role: "the-Role", ObserverRole: "the-ObserverRole", Key: "the-Key",
			Trail: "the-Trail", Bucket: "the-Bucket", Canaries: []string{"the-Canary"}, Probe: "the-Probe"}}))
	})

	It("makes nothing in an account that was not named, or is another", func(ctx SpecContext) {
		_, _, err := runVault(ctx, append(args, "--apply")...)
		Expect(err).To(MatchError(ContainSubstring("--account")))
		Expect(asked).To(BeEmpty())
		_, _, err = runVault(ctx, append(args, "--apply", "--account", "999999999999")...)
		Expect(err).To(MatchError(ContainSubstring("signed in to account 123456789012, not to 999999999999")))
		Expect(asked).To(ContainElement("DeleteChangeSet"))
		Expect(asked).NotTo(ContainElement("ExecuteChangeSet"))
	})

	It("asks in a terminal for what it needs, and for the account before it makes anything", func() {
		shown := inTerminalWith(newVaultCommand(), []string{"--identity", filepath.Join(GinkgoT().TempDir(), "none.yaml"), "aws", "init"},
			turn{"File with a VaultPolicy", "nowhere.yaml"}, turn{"no such file", examplePolicy}, turn{"Does another policy", "n"}, turn{"Which vault?", "1"}, turn{"Whose vault is it?", "1"}, turn{"AWS region", "eu-west-1"},
			turn{"To make this, type the account ID", "123456789012"})
		Expect(shown.err).NotTo(HaveOccurred(), shown.text)
		seen, _, _ := strings.Cut(shown.text, "To make this, type")
		Expect(seen).To(And(ContainSubstring("AWS::KMS::Key│"), ContainSubstring("── CloudFormation template of telltale-vault-acme-aws-1 ──")))
		Expect(shown.stdout).To(And(HavePrefix("aws:"), ContainSubstring("name: acme-aws-1"), ContainSubstring("organization: acme")))
		Expect(shown.text).To(ContainSubstring("vault aws init " + examplePolicy + " --account 123456789012 --apply"))
		Expect(asked).To(ContainElement("ExecuteChangeSet"))
	})

	DescribeTable("makes nothing in a terminal without the right account", func(typed string, outcome types.GomegaMatcher) {
		shown := inTerminalWith(newVaultCommand(), args, turn{"To make this, type the account ID", typed})
		Expect(shown.err).To(outcome)
		Expect(asked).To(ContainElement("DeleteChangeSet"))
		Expect(asked).NotTo(ContainElement("ExecuteChangeSet"))
	},
		Entry("when it is another", "999999999999", MatchError(ContainSubstring("the account ID is 123456789012, not 999999999999"))),
		Entry("when there is none", "", Succeed()),
	)

	It("leaves the account's identity tokens off when the stack fails", func(ctx SpecContext) {
		broken = true
		_, _, err := runVault(ctx, append(args, "--apply", "--account", "123456789012")...)
		Expect(err).To(HaveOccurred())
		Expect(asked).To(ContainElement("DeleteChangeSet"))
		Expect(asked).NotTo(ContainElement("EnableOutboundWebIdentityFederation"))
	})

	It("asks AWS nothing for a vault that the policy does not have", func(ctx SpecContext) {
		_, _, err := runVault(ctx, "aws", "init", examplePolicy, "--vault", "nobody", "--organization", "acme", "--region", "eu-west-1")
		Expect(err).To(MatchError(ContainSubstring("no cloud vault nobody")))
		Expect(asked).To(BeEmpty())
	})
})

var _ = Describe("telltale vault azure init", func() {
	It("shows what it would do, and makes it when told to", func(ctx SpecContext) {
		const rules = `{"version":"1.0.0","anyOf":[{"authority":"https://a.attest.azure.net","allOf":[{"claim":"secureboot","equals":true}]}]}`
		release := filepath.Join(GinkgoT().TempDir(), "release.json")
		Expect(os.WriteFile(release, []byte(rules), 0o600)).To(Succeed())
		// It stands in for az, so that the command signs in.
		bin := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(bin, "az"), []byte("#!/bin/sh\necho '{\"accessToken\":\"t\",\"expires_on\":4102444800}'\n"), 0o700)).To(Succeed()) //nolint:gosec // it has to run
		GinkgoT().Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		for _, name := range []string{"AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "AZURE_FEDERATED_TOKEN_FILE"} {
			GinkgoT().Setenv(name, "")
		}
		var methods []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer t"))
			methods = append(methods, r.Method)
			if r.Method == http.MethodPost {
				_, _ = w.Write([]byte(`{"status":"Succeeded","properties":{"changes":[{"resourceId":"/new","changeType":"Create"},{"resourceId":"/other","changeType":"Ignore"}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"properties":{"provisioningState":"Succeeded","outputs":{"key":{"value":"https://k"},"releasePolicy":{"value":"` + base64.RawURLEncoding.EncodeToString([]byte(rules)) + `"}}}}`))
		}))
		DeferCleanup(server.Close)
		args := []string{"azure", "init", examplePolicy, "--vault", "acme-aws-1", "--subscription", "s", "--location", "westeurope", "--release-policy", release, "--endpoint", server.URL}

		stdout, stderr, err := runVault(ctx, args...)
		Expect(err).NotTo(HaveOccurred())
		Expect(stdout).To(And(ContainSubstring("/new"), Not(ContainSubstring("/other"))))
		Expect(stderr).To(And(ContainSubstring("365 days"), ContainSubstring("Nothing was changed"), ContainSubstring("resource canary 'secrets'"), ContainSubstring(`"days":365`), ContainSubstring(`"claim":"secureboot"`), ContainSubstring("What-If")))
		Expect(methods).To(Equal([]string{"POST"}))

		shown := inTerminalWith(newVaultCommand(), []string{"azure", "init", "--endpoint", server.URL}, turn{"File with a VaultPolicy", examplePolicy}, turn{"Does another policy", ""}, turn{"Which vault?", ""},
			turn{"ID of the Azure subscription", "s"}, turn{"Azure region", "westeurope"}, turn{"Secure Key Release policy", release}, turn{"Make this?", ""})
		Expect(shown.err).NotTo(HaveOccurred(), shown.text)
		Expect(shown.text).To(ContainSubstring("Nothing was changed"))
		shown = inTerminalWith(newVaultCommand(), append(args, "--lock"), turn{"type the subscription ID", "another"})
		Expect(shown.err).To(MatchError(ContainSubstring("the subscription ID is s, not another")))
		Expect(methods).To(Equal([]string{"POST", "POST", "POST"}))
		methods = methods[:1]

		stdout, stderr, err = runVault(ctx, append(args, "--apply")...)
		Expect(err).NotTo(HaveOccurred())
		Expect(stdout).To(ContainSubstring("key: https://k"))
		Expect(stderr).To(ContainSubstring("can't run in Azure yet"))
		Expect(methods).To(Equal([]string{"POST", "POST", "PUT"}))
	})
})
