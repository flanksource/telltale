package provision_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/oauth2"
	"gopkg.in/yaml.v3"

	cloudazure "github.com/flanksource/commons-db/cloud/azure"

	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/provision"
)

func TestProvision(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault provisioning")
}

const releasePolicy = `{"version": "1.0.0", "anyOf": [{"authority": "https://sharedweu.weu.attest.azure.net", "allOf": [{"claim": "x-ms-azurevm-attested-pcr-values.pcr4", "equals": "cGNyNA=="}]}]}`

type token struct{}

func (token) Token(context.Context, string) (*oauth2.Token, error) {
	return &oauth2.Token{AccessToken: "t"}, nil
}

var _ = Describe("what a vault needs", func() {
	var p *policy.VaultPolicy
	BeforeEach(func() {
		data, err := os.ReadFile("../../../examples/vault/partner-deploy.yaml")
		Expect(err).NotTo(HaveOccurred())
		p, err = policy.Decode(data)
		Expect(err).NotTo(HaveOccurred())
	})

	It("is what every trust asks that applies to it", func() {
		first := p.Spec.Trust[0].Measurements[0]
		second := policy.Measurement{Release: "v2", PCRs: map[string]string{"7": strings.Repeat("77", 48)}}
		p.Spec.Trust[0].Measurements = append(p.Spec.Trust[0].Measurements, second)
		strict := p.Spec.Trust[0]
		strict.Name, strict.MinRetention, strict.Measurements = "strict", "8761h", []policy.Measurement{second}
		p.Spec.Trust, p.Spec.Executors.Trust = append(p.Spec.Trust, strict), "strict"

		Expect(provision.Needs("acme-aws-2", p)).To(Equal(&provision.Need{Releases: []policy.Measurement{first, second}, Days: 365}))
		Expect(provision.Needs("acme-aws-1", p)).To(Equal(&provision.Need{Releases: []policy.Measurement{second}, Days: 366}))

		p.Spec.Trust[1].Measurements = []policy.Measurement{{Release: "v3", PCRs: map[string]string{"7": strings.Repeat("78", 48)}}}
		_, err := provision.Needs("acme-aws-1", p)
		Expect(err).To(MatchError(ContainSubstring("no release in common")))
	})

	It("is nothing in AWS for a vault in a cluster", func() {
		p.Spec.Trust[0].Platform = policy.Kubernetes
		p.Spec.Trust[0].Checks = policy.InCluster
		_, err := provision.Needs("acme-aws-1", p)
		Expect(err).To(MatchError(ContainSubstring("trust hardened-cloud is for a vault on kubernetes, and this makes only what one on aws-nitro needs")))
		Expect(provision.Vaults(p)).To(BeEmpty())
	})

	It("is what every policy asks that names the vault", func() {
		other := *p
		other.Spec.Trust = []policy.Trust{p.Spec.Trust[0]}
		other.Spec.Trust[0].MinRetention = "17520h"
		second := policy.Measurement{Release: "v2", PCRs: map[string]string{"7": strings.Repeat("77", 48)}}
		other.Spec.Trust[0].Measurements = append([]policy.Measurement{second}, other.Spec.Trust[0].Measurements...)
		Expect(provision.Needs("acme-aws-1", p, &other)).To(Equal(&provision.Need{Releases: p.Spec.Trust[0].Measurements, Days: 730}))
	})

	It("is nothing that the policy leaves open", func() {
		_, err := provision.Needs("acme-aws-9", p)
		Expect(err).To(MatchError(ContainSubstring("no cloud vault acme-aws-9")))
		p.Spec.Trust[0].Checks = []string{policy.CheckIdentity, policy.CheckMeasurements}
		_, err = provision.Needs("acme-aws-1", p)
		Expect(err).To(MatchError(ContainSubstring("how long to keep the logs")))
	})

	It("lets only accepted releases use the key in AWS, and records everything", func() {
		enclave := map[string]string{"0": strings.Repeat("00", 47) + "01"}
		body, err := provision.AWS{Need: &provision.Need{Days: 400, Releases: []policy.Measurement{{PCRs: map[string]string{"4": "aa", "12": "bb"}}, {PCRs: enclave}}}}.Template()
		Expect(err).NotTo(HaveOccurred())
		Expect(len(body)).To(BeNumerically("<", 51200))
		var template struct {
			Resources map[string]struct {
				Type       string
				Properties struct {
					PolicyDocument, AssumeRolePolicyDocument struct{ Statement []map[string]any }
					KeyPolicy                                struct {
						Statement []struct {
							Sid       string
							Action    any
							Condition map[string]map[string]string
						}
					}
					ObjectLockConfiguration                                map[string]any
					IsLogging, IsMultiRegionTrail, EnableLogFileValidation bool
					EventSelectors                                         []map[string]any
				}
			}
		}
		var decoded any
		Expect(yaml.Unmarshal([]byte(body), &decoded)).To(Succeed())
		text, err := json.Marshal(decoded)
		Expect(err).NotTo(HaveOccurred())
		Expect(json.Unmarshal(text, &template)).To(Succeed())
		signing := template.Resources["SigningKey"].Properties.KeyPolicy.Statement
		Expect(signing).To(HaveLen(2))
		Expect(signing[0].Action).NotTo(ContainElement(Or(Equal("kms:*"), Equal("kms:Sign"), Equal("kms:CreateGrant"))))
		Expect(signing[1].Action).To(ConsistOf("kms:Sign", "kms:GetPublicKey"))
		statements := template.Resources["Key"].Properties.KeyPolicy.Statement
		Expect(statements).To(HaveLen(3))
		for _, action := range statements[0].Action.([]any) {
			Expect(action).NotTo(Or(ContainSubstring("Derive"), Equal("kms:*"), ContainSubstring("Grant")))
		}
		Expect(statements[1].Condition).To(Equal(map[string]map[string]string{"StringEqualsIgnoreCase": {"kms:RecipientAttestation:NitroTPMPCR4": "aa", "kms:RecipientAttestation:NitroTPMPCR12": "bb"}}))
		Expect(statements[2].Condition).To(Equal(map[string]map[string]string{"StringEqualsIgnoreCase": {"kms:RecipientAttestation:PCR0": enclave["0"]}}))
		Expect(template.Resources["Logs"].Properties.ObjectLockConfiguration["Rule"]).To(Equal(map[string]any{"DefaultRetention": map[string]any{"Mode": "COMPLIANCE", "Days": float64(400)}}))
		trust := func(role string) any {
			return template.Resources[role].Properties.AssumeRolePolicyDocument.Statement[0]["Principal"]
		}
		Expect(trust("VaultRole")).To(Equal(map[string]any{"Service": "ec2.amazonaws.com"}))
		Expect(trust("ObserverRole")).To(Equal(map[string]any{"AWS": "VaultRole.Arn"}))
		// Action by what it is allowed on. A list is joined.
		allowed := func(resource string) map[string]string {
			actions := map[string]string{}
			for _, statement := range template.Resources[resource].Properties.PolicyDocument.Statement {
				Expect(statement["Effect"]).To(Or(Equal("Allow"), Equal("Deny")))
				actions[fmt.Sprint(statement["Effect"], " ", statement["Action"])] = fmt.Sprint(statement["Resource"], " ", statement["Condition"])
			}
			return actions
		}
		const trailARN = "arn:${AWS::Partition}:cloudtrail:${AWS::Region}:${AWS::AccountId}:trail/${AWS::StackName}"
		Expect(allowed("VaultPermissions")).To(Equal(map[string]string{
			"Allow [sts:GetWebIdentityToken sts:TagGetWebIdentityToken]": "* <nil>",
			"Allow sts:AssumeRole": "ObserverRole.Arn <nil>",
		}))
		Expect(allowed("ObserverPermissions")).To(Equal(map[string]string{
			"Allow [ec2:DescribeInstances cloudtrail:LookupEvents cloudtrail:ListPublicKeys]":    "* <nil>",
			"Allow ec2:DescribeInstanceAttribute":                                                "* map[ArnEquals:map[ec2:InstanceProfile:InstanceProfile.Arn]]",
			"Allow [cloudtrail:GetTrail cloudtrail:GetTrailStatus cloudtrail:GetEventSelectors]": trailARN + " <nil>",
			"Allow [kms:DescribeKey kms:GetKeyPolicy kms:GetPublicKey kms:ListGrants]":           "Key.Arn <nil>",
			"Allow [s3:GetBucketObjectLockConfiguration s3:ListBucket]":                          "Logs.Arn <nil>",
			"Allow s3:GetObject":                  "[${Logs.Arn}/AWSLogs/${AWS::AccountId}/CloudTrail/* ${Logs.Arn}/AWSLogs/${AWS::AccountId}/CloudTrail-Digest/*] <nil>",
			"Allow secretsmanager:GetSecretValue": "Probe <nil>",
		}))
		Expect(allowed("LogsPolicy")).To(Equal(map[string]string{
			"Allow s3:GetBucketAcl": "Logs.Arn map[StringEquals:map[aws:SourceArn:" + trailARN + "]]",
			"Allow s3:PutObject":    "${Logs.Arn}/AWSLogs/${AWS::AccountId}/* map[StringEquals:map[aws:SourceArn:" + trailARN + " s3:x-amz-acl:bucket-owner-full-control]]",
			"Deny s3:*":             "[Logs.Arn ${Logs.Arn}/*] map[Bool:map[aws:SecureTransport:false]]",
		}))
		trail := template.Resources["Trail"].Properties
		Expect([]bool{trail.IsLogging, trail.IsMultiRegionTrail, trail.EnableLogFileValidation}).To(Equal([]bool{true, true, true}))
		Expect(trail.EventSelectors).To(Equal([]map[string]any{{"ReadWriteType": "All", "IncludeManagementEvents": true}}))
	})
})

var _ = Describe("Azure", func() {
	DescribeTable("refuses a release policy that lets anybody have the key", func(text string) {
		_, err := provision.ParseReleasePolicy([]byte(text))
		Expect(err).To(HaveOccurred())
	},
		Entry("no JSON", `version: 1`),
		Entry("no rules", `{"version":"1.0.0"}`),
		Entry("no claims", `{"version":"1.0.0","anyOf":[{"authority":"https://a.attest.azure.net"}]}`),
		Entry("no authority", `{"version":"1.0.0","anyOf":[{"allOf":[{"claim":"secureboot","equals":true}]}]}`),
		Entry("no https", `{"version":"1.0.0","anyOf":[{"authority":"http://a","allOf":[{"claim":"secureboot","equals":true}]}]}`),
	)

	It("sends the template with what the vault needs", func(ctx SpecContext) {
		var asked []string
		kept := base64.URLEncoding.EncodeToString([]byte(releasePolicy))
		var body struct {
			Location   string
			Properties struct {
				Template   struct{ Parameters map[string]any }
				Parameters map[string]struct{ Value any }
			}
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			asked = append(asked, r.Method+" "+r.URL.Path)
			Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
			if strings.HasSuffix(r.URL.Path, "/whatIf") {
				_, _ = w.Write([]byte(`{"status":"Succeeded","properties":{"changes":[{"resourceId":"/r","changeType":"Create"}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"properties":{"provisioningState":"Succeeded","outputs":{"key":{"value":"https://k"},"releasePolicy":{"value":"` + kept + `"}}}}`))
		}))
		DeferCleanup(server.Close)
		client, err := cloudazure.NewResourceManagerClient(cloudazure.ResourceManagerOptions{SubscriptionID: "s", Credential: token{}, Endpoint: server.URL})
		Expect(err).NotTo(HaveOccurred())
		release, err := provision.ParseReleasePolicy([]byte(releasePolicy))
		Expect(err).NotTo(HaveOccurred())
		a := provision.Azure{Client: client, ResourceGroup: "vault", Location: "westeurope", Need: &provision.Need{Days: 365}, Release: release}

		Expect(a.Plan(ctx)).To(Equal([]cloudazure.TemplateChange{{ResourceID: "/r", Type: "Create"}}))
		Expect(a.Apply(ctx)).To(HaveKeyWithValue("key", "https://k"))
		Expect(asked).To(Equal([]string{"POST /subscriptions/s/providers/Microsoft.Resources/deployments/vault/whatIf", "PUT /subscriptions/s/providers/Microsoft.Resources/deployments/vault"}))
		Expect(body.Location).To(Equal("westeurope"))
		given := body.Properties.Parameters
		Expect([]any{given["days"].Value, given["retentionState"].Value, given["resourceGroupName"].Value, given["location"].Value}).To(Equal([]any{float64(365), "Unlocked", "vault", "westeurope"}))
		decoded, err := base64.RawURLEncoding.DecodeString(given["releasePolicy"].Value.(string))
		Expect(err).NotTo(HaveOccurred())
		Expect(decoded).To(MatchJSON(releasePolicy))
		for name := range body.Properties.Template.Parameters {
			Expect(given).To(HaveKey(name))
		}

		a.Lock = true
		Expect(a.Apply(ctx)).NotTo(BeNil())
		Expect(body.Properties.Parameters["retentionState"].Value).To(Equal("Locked"))

		kept = base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(releasePolicy, "pcr4", "pcr7", 1)))
		_, err = a.Apply(ctx)
		Expect(err).To(MatchError(ContainSubstring("released by another policy")))
	})

	It("has the template that was compiled from this Bicep", func() {
		sums, err := os.ReadFile("azure.sha256")
		Expect(err).NotTo(HaveOccurred())
		var now strings.Builder
		for _, name := range []string{"azure.bicep", "azure-vault.bicep", "azure.json"} {
			data, err := os.ReadFile(name)
			Expect(err).NotTo(HaveOccurred())
			_, _ = fmt.Fprintf(&now, "%x  %s\n", sha256.Sum256(data), name)
		}
		Expect(now.String()).To(Equal(string(sums)), `run "task vault:azure"`)
	})

	It("has the template that its Bicep compiles to", func(ctx SpecContext) {
		if _, err := exec.LookPath("bicep"); err != nil {
			Skip("bicep is not installed")
		}
		compiled, err := cloudazure.CompileBicep(ctx, "bicep", "azure.bicep")
		Expect(err).NotTo(HaveOccurred())
		embedded, err := os.ReadFile("azure.json")
		Expect(err).NotTo(HaveOccurred())
		Expect(withoutGenerator(embedded)).To(Equal(withoutGenerator(compiled)), `run "task vault:azure"`)
	})
})

// withoutGenerator is a compiled template less the versions of Bicep that its
// modules were compiled with, as another version makes the same template.
func withoutGenerator(template []byte) any {
	GinkgoHelper()
	var root any
	Expect(json.Unmarshal(template, &root)).To(Succeed())
	var strip func(any)
	strip = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			delete(node, "_generator")
			for _, child := range node {
				strip(child)
			}
		case []any:
			for _, child := range node {
				strip(child)
			}
		}
	}
	strip(root)
	return root
}

var _ = Describe("the vaults of policies", func() {
	named := func(executors ...string) *policy.VaultPolicy {
		return &policy.VaultPolicy{Spec: policy.Spec{
			Groups:    []policy.Group{{Members: []string{"a-phone", "z-cloud"}}},
			Trust:     []policy.Trust{{Name: "hard", Checks: []string{policy.CheckWORM}}},
			Vaults:    "hard",
			Executors: policy.Executors{Trust: "hard", Members: executors},
		}}
	}
	It("are those that every policy has, with the ones that are surely in the cloud first", func() {
		Expect(provision.Vaults(named("z-cloud", "only-here"), named("z-cloud"))).To(Equal([]string{"z-cloud", "a-phone"}))
		Expect(provision.Vaults()).To(BeEmpty())
	})
})
