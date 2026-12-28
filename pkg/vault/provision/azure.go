package provision

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"time"

	"golang.org/x/oauth2"

	cloudazure "github.com/flanksource/commons-db/cloud/azure"
	"github.com/flanksource/commons/http/middlewares/azuread"
)

// azureTemplate is azure.bicep, compiled by "task vault:azure".
//
//go:embed azure.json
var azureTemplate []byte

// azureBicep and azureVaultBicep are what azureTemplate was compiled from.
//
//go:embed azure.bicep
var azureBicep string

//go:embed azure-vault.bicep
var azureVaultBicep string

// AzureSource are the files that say what is made, for a person to read.
func AzureSource() []Source {
	return []Source{{Name: "azure.bicep", Text: azureBicep}, {Name: "azure-vault.bicep", Text: azureVaultBicep}}
}

// Source is a file of a template.
type Source struct{ Name, Text string }

// Azure is a vault's part of an Azure subscription. Vaults can't run there yet: no
// observer checks what this makes.
type Azure struct {
	Client        *cloudazure.ResourceManagerClient
	ResourceGroup string
	Location      string
	Need          *Need
	// Release is what a machine has to prove before it gets the key, in the format of
	// Secure Key Release. The policy's measurements are of AWS.
	Release ReleasePolicy
	// Lock takes from everybody the ability to delete logs early, for good. Azure
	// wants the retention to be there first.
	Lock bool
}

// ReleasePolicy is a Secure Key Release policy.
type ReleasePolicy json.RawMessage

type releaseRule struct {
	Authority string            `json:"authority"`
	AnyOf     []json.RawMessage `json:"anyOf"`
	AllOf     []json.RawMessage `json:"allOf"`
}

// ParseReleasePolicy reads one, and refuses one that releases the key to anybody.
func ParseReleasePolicy(data []byte) (ReleasePolicy, error) {
	var parsed struct {
		Version string        `json:"version"`
		AnyOf   []releaseRule `json:"anyOf"`
		AllOf   []releaseRule `json:"allOf"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("the release policy: %w", err)
	}
	rules := append(parsed.AnyOf, parsed.AllOf...)
	if parsed.Version == "" || len(rules) == 0 {
		return nil, errors.New("the release policy needs a version, and rules in anyOf or allOf")
	}
	for i, rule := range rules {
		if !strings.HasPrefix(rule.Authority, "https://") || len(rule.AnyOf)+len(rule.AllOf) == 0 {
			return nil, fmt.Errorf("rule %d of the release policy needs an https authority, and claims in anyOf or allOf", i+1)
		}
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return nil, err
	}
	return compact.Bytes(), nil
}

// Parameters are the values that the template gets.
func (a Azure) Parameters() map[string]any {
	state := "Unlocked"
	if a.Lock {
		state = "Locked"
	}
	return map[string]any{
		"resourceGroupName": a.ResourceGroup, "location": a.Location, "days": a.Need.Days, "retentionState": state,
		"releasePolicy": base64.RawURLEncoding.EncodeToString(a.Release),
	}
}

func (a Azure) deployment() cloudazure.Deployment {
	return cloudazure.Deployment{Name: a.ResourceGroup, Location: a.Location, Template: azureTemplate, Parameters: a.Parameters()}
}

// Plan has Azure work out what would change, and changes nothing.
func (a Azure) Plan(ctx context.Context) ([]cloudazure.TemplateChange, error) {
	return a.Client.WhatIf(ctx, a.deployment())
}

// Apply makes it, and gives the outputs of azure.bicep. Azure never changes a key that
// is there, so it is an error when that has another release policy.
func (a Azure) Apply(ctx context.Context) (map[string]any, error) {
	result, err := a.Client.Deploy(ctx, a.deployment())
	if err != nil {
		return nil, err
	}
	given, _ := result.Outputs["releasePolicy"].(string)
	if !a.Release.is(given) {
		return nil, fmt.Errorf("the key %v is released by another policy than the one given, and Azure does not change that: use another resource group for a new key", result.Outputs["key"])
	}
	return result.Outputs, nil
}

// is reports whether Azure's copy of a policy, in base64url, says the same.
func (r ReleasePolicy) is(encoded string) bool {
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil {
		return false
	}
	var ours, theirs any
	return json.Unmarshal(r, &ours) == nil && json.Unmarshal(data, &theirs) == nil && reflect.DeepEqual(ours, theirs)
}

// AzureCredential is that of the environment, of the workload, or else of whoever
// signed in with "az login".
func AzureCredential() azuread.Credential {
	return azuread.Chain{
		{Name: "environment client secret", Credential: azuread.Env()},
		{Name: "workload identity", Credential: azuread.WorkloadIdentityEnv()},
		{Name: "az login", Credential: azureCLI("az")},
	}
}

// azureCLI is the path of the az program.
type azureCLI string

func (a azureCLI) Token(ctx context.Context, scope string) (*oauth2.Token, error) {
	command := exec.CommandContext(ctx, string(a), "account", "get-access-token", "--scope", scope, "--output", "json") //nolint:gosec // a constant
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	var got struct {
		AccessToken string `json:"accessToken"`
		ExpiresOn   int64  `json:"expires_on"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.AccessToken == "" || got.ExpiresOn == 0 {
		return nil, errors.New("az gave no token that expires")
	}
	return &oauth2.Token{AccessToken: got.AccessToken, TokenType: "Bearer", Expiry: time.Unix(got.ExpiresOn, 0)}, nil
}
