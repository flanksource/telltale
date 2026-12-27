package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// measurements checks what runs, and that nobody can get into it.
func (o *Observer) measurements(ctx context.Context, t *target) error {
	if !accepted(t.trust, t.document.Matches) {
		return errors.New("the vault does not run a release that the policy accepts")
	}
	client, id := ec2.NewFromConfig(t.config), t.document.Instance()
	described, err := client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{id}})
	if err != nil {
		return err
	}
	if len(described.Reservations) != 1 || len(described.Reservations[0].Instances) != 1 {
		return fmt.Errorf("AWS does not know instance %s", id)
	}
	instance := described.Reservations[0].Instances[0]
	if name := aws.ToString(instance.KeyName); name != "" {
		return fmt.Errorf("the instance has the SSH key %s", name)
	}
	if instance.MetadataOptions == nil || instance.MetadataOptions.HttpTokens != ec2types.HttpTokensStateRequired {
		return errors.New("the instance does not require IMDSv2")
	}
	attribute, err := client.DescribeInstanceAttribute(ctx, &ec2.DescribeInstanceAttributeInput{InstanceId: &id, Attribute: ec2types.InstanceAttributeNameUserData})
	if err != nil {
		return err
	}
	if attribute.UserData != nil && aws.ToString(attribute.UserData.Value) != "" {
		return errors.New("the instance has user data, which its measurements do not cover")
	}
	return t.unchanged(ctx, policy.CheckMeasurements, id)
}

type oneOrMore []string

func (o *oneOrMore) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		return json.Unmarshal(data, (*[]string)(o))
	}
	*o = []string{""}
	return json.Unmarshal(data, &(*o)[0])
}

type statement struct {
	Sid       string
	Effect    string
	Action    oneOrMore
	NotAction oneOrMore
	Condition map[string]map[string]oneOrMore
}

// keyPolicy checks that KMS itself refuses everybody but an accepted release,
// and that every use of the key was by one, for a request in a ledger.
func (o *Observer) keyPolicy(ctx context.Context, t *target) error {
	client, key := kms.NewFromConfig(t.config), t.member.AWS.Key
	described, err := client.DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: &key})
	if err != nil {
		return err
	}
	if described.KeyMetadata == nil || described.KeyMetadata.KeyState != kmstypes.KeyStateEnabled || described.KeyMetadata.Origin != kmstypes.OriginTypeAwsKms {
		return errors.New("the key is not enabled, or was not made in KMS")
	}
	if aws.ToBool(described.KeyMetadata.MultiRegion) {
		return errors.New("the key can be copied to other regions, where another policy is for it")
	}
	public, err := attest.ReadKMSKey(ctx, client, key)
	if err != nil {
		return err
	}
	if !bytes.Equal(public.Bytes(), t.member.ShareKey) {
		return errors.New("the key in KMS is not the one that the vault was enrolled with")
	}
	answer, err := client.GetKeyPolicy(ctx, &kms.GetKeyPolicyInput{KeyId: &key})
	if err != nil {
		return err
	}
	var document struct{ Statement []statement }
	if err := json.Unmarshal([]byte(aws.ToString(answer.Policy)), &document); err != nil {
		return fmt.Errorf("the key policy: %w", err)
	}
	for i, s := range document.Statement {
		if s.Effect != "Deny" && s.derives() && !accepted(t.trust, s.requires) {
			return fmt.Errorf("statement %d of the key policy (%s) allows key agreement without the measurements of an accepted release", i+1, s.Sid)
		}
	}
	if err := grants(ctx, client, key); err != nil {
		return err
	}
	if err := t.unchanged(ctx, policy.CheckKeyPolicy); err != nil {
		return err
	}
	return t.uses(ctx)
}

func grants(ctx context.Context, client *kms.Client, key string) error {
	pages := kms.NewListGrantsPaginator(client, &kms.ListGrantsInput{KeyId: &key})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, grant := range page.Grants {
			if slices.Contains(grant.Operations, kmstypes.GrantOperationDeriveSharedSecret) {
				return fmt.Errorf("grant %s allows key agreement without attestation", aws.ToString(grant.GrantId))
			}
		}
		if page.Truncated && aws.ToString(page.NextMarker) == "" {
			return errors.New("KMS says that there are more grants, and not where")
		}
	}
	return nil
}

func (s statement) derives() bool {
	return len(s.NotAction) > 0 || slices.ContainsFunc(s.Action, func(pattern string) bool {
		return wildcard(strings.ToLower(pattern), "kms:derivesharedsecret")
	})
}

// wildcard matches IAM's * and ?.
func wildcard(pattern, value string) bool {
	if pattern == "" {
		return value == ""
	}
	if pattern[0] == '*' {
		return wildcard(pattern[1:], value) || value != "" && wildcard(pattern, value[1:])
	}
	return value != "" && (pattern[0] == '?' || pattern[0] == value[0]) && wildcard(pattern[1:], value[1:])
}

// requires reports whether a statement holds only for a release's measurements.
func (s statement) requires(pcrs map[string]string) bool {
	prefix := "kms:recipientattestation:nitrotpmpcr"
	if pcrs["0"] != "" {
		prefix = "kms:recipientattestation:pcr"
	}
	found := map[string]string{}
	for operator, conditions := range s.Condition {
		if operator != "StringEqualsIgnoreCase" && operator != "StringEquals" {
			continue
		}
		for name, values := range conditions {
			if index, isPCR := strings.CutPrefix(strings.ToLower(name), prefix); isPCR && len(values) == 1 {
				found[index] = strings.ToLower(values[0])
			}
		}
	}
	for index, want := range pcrs {
		if found[index] != strings.ToLower(want) {
			return false
		}
	}
	return len(pcrs) > 0
}

// uses checks every key agreement that the log shows since the vault enrolled.
// One that is newer than the state is for the next time, since the state would
// not have its request.
func (t *target) uses(ctx context.Context) error {
	events, err := t.find(ctx, t.agreements())
	if err != nil {
		return err
	}
	for _, e := range events {
		if !e.At.After(t.member.Since) || e.At.After(t.seen) {
			continue
		}
		if !accepted(t.trust, e.measured) {
			return fmt.Errorf("at %s the key was used by something that is no accepted release", e.At.Format(time.RFC3339))
		}
		if !slices.ContainsFunc(slices.Collect(maps.Values(t.state.Requests)), func(r *requestRecord) bool {
			return !e.At.Before(r.At.Add(-time.Minute)) && !e.At.After(r.Body.Expires.Add(time.Minute))
		}) {
			return fmt.Errorf("at %s the key was used, and no ledger has a request for that", e.At.Format(time.RFC3339))
		}
	}
	return nil
}

// worm checks that nobody can delete the logs, not even the account's owner.
func (o *Observer) worm(ctx context.Context, t *target) error {
	bucket := t.member.AWS.Bucket
	answer, err := s3.NewFromConfig(t.config).GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{Bucket: &bucket})
	if err != nil {
		return err
	}
	lock := answer.ObjectLockConfiguration
	if lock == nil || lock.ObjectLockEnabled != s3types.ObjectLockEnabledEnabled || lock.Rule == nil || lock.Rule.DefaultRetention == nil {
		return fmt.Errorf("bucket %s does not lock its objects", bucket)
	}
	kept := lock.Rule.DefaultRetention
	if kept.Mode != s3types.ObjectLockRetentionModeCompliance {
		return fmt.Errorf("bucket %s is in %s mode, which administrators can bypass", bucket, kept.Mode)
	}
	days := time.Duration(aws.ToInt32(kept.Days)) + 365*time.Duration(aws.ToInt32(kept.Years))
	if days*24*time.Hour < t.trust.Retention() {
		return fmt.Errorf("bucket %s keeps logs for %d days, and the policy needs %s", bucket, days, t.trust.MinRetention)
	}
	return t.unchanged(ctx, policy.CheckWORM)
}

// unchanged checks that the log shows no change that matters for a check since
// the vault enrolled. With names it is only of those.
func (t *target) unchanged(ctx context.Context, check string, names ...string) error {
	for _, w := range t.changes(check) {
		events, err := t.find(ctx, w)
		if err != nil {
			return err
		}
		for _, e := range events {
			if e.At.After(t.member.Since) && (len(names) == 0 || e.about(names...)) {
				return fmt.Errorf("%s changed it with %s at %s: enrol the vault again to accept that", e.Identity.ARN, e.Name, e.At.Format(time.RFC3339))
			}
		}
	}
	return nil
}

func unescape(value string) string {
	if plain, err := url.PathUnescape(value); err == nil {
		return plain
	}
	return value
}
