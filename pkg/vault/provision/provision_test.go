package provision_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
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

		Expect(provision.Needs(p, "acme-aws-2")).To(Equal(&provision.Need{Releases: []policy.Measurement{first, second}, Days: 365}))
		Expect(provision.Needs(p, "acme-aws-1")).To(Equal(&provision.Need{Releases: []policy.Measurement{second}, Days: 366}))

		p.Spec.Trust[1].Measurements = []policy.Measurement{{Release: "v3", PCRs: map[string]string{"7": strings.Repeat("78", 48)}}}
		_, err := provision.Needs(p, "acme-aws-1")
		Expect(err).To(MatchError(ContainSubstring("no release in common")))
	})

	It("is nothing that the policy leaves open", func() {
		_, err := provision.Needs(p, "acme-aws-9")
		Expect(err).To(MatchError(ContainSubstring("no cloud vault acme-aws-9")))
		p.Spec.Trust[0].Checks = []string{policy.CheckIdentity, policy.CheckMeasurements}
		_, err = provision.Needs(p, "acme-aws-1")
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
					KeyPolicy struct {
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
		statements := template.Resources["Key"].Properties.KeyPolicy.Statement
		Expect(statements).To(HaveLen(3))
		for _, action := range statements[0].Action.([]any) {
			Expect(action).NotTo(Or(ContainSubstring("Derive"), Equal("kms:*"), ContainSubstring("Grant")))
		}
		Expect(statements[1].Condition).To(Equal(map[string]map[string]string{"StringEqualsIgnoreCase": {"kms:RecipientAttestation:NitroTPMPCR4": "aa", "kms:RecipientAttestation:NitroTPMPCR12": "bb"}}))
		Expect(statements[2].Condition).To(Equal(map[string]map[string]string{"StringEqualsIgnoreCase": {"kms:RecipientAttestation:PCR0": enclave["0"]}}))
		Expect(template.Resources["Logs"].Properties.ObjectLockConfiguration["Rule"]).To(Equal(map[string]any{"DefaultRetention": map[string]any{"Mode": "COMPLIANCE", "Days": float64(400)}}))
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
			_, _ = w.Write([]byte(`{"properties":{"provisioningState":"Succeeded","outputs":{"key":{"value":"https://k"}}}}`))
		}))
		DeferCleanup(server.Close)
		client, err := cloudazure.NewResourceManagerClient(cloudazure.ResourceManagerOptions{SubscriptionID: "s", Credential: token{}, Endpoint: server.URL})
		Expect(err).NotTo(HaveOccurred())
		release, err := provision.ParseReleasePolicy([]byte(releasePolicy))
		Expect(err).NotTo(HaveOccurred())
		a := provision.Azure{Client: client, ResourceGroup: "vault", Location: "westeurope", Need: &provision.Need{Days: 365}, Release: release}

		Expect(a.Plan(ctx)).To(Equal([]cloudazure.TemplateChange{{ResourceID: "/r", Type: "Create"}}))
		Expect(a.Apply(ctx)).To(Equal(map[string]any{"key": "https://k"}))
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
	})

	It("has the template that its Bicep compiles to", func(ctx SpecContext) {
		if _, err := exec.LookPath("bicep"); err != nil {
			Skip("bicep is not installed")
		}
		compiled, err := cloudazure.CompileBicep(ctx, "bicep", "azure.bicep")
		Expect(err).NotTo(HaveOccurred())
		embedded, err := os.ReadFile("azure.json")
		Expect(err).NotTo(HaveOccurred())
		Expect(embedded).To(MatchJSON(compiled), `run "task vault:azure"`)
	})
})
