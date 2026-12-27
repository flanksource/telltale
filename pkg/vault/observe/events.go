package observe

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	trailtypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"

	"github.com/flanksource/telltale/pkg/vault/policy"
)

// event is what CloudTrail has of one call.
type event struct {
	ID        string    `json:"eventID"`
	Name      string    `json:"eventName"`
	At        time.Time `json:"eventTime"`
	Agent     string    `json:"userAgent"`
	ErrorCode string    `json:"errorCode"`
	Identity  struct {
		ARN string `json:"arn"`
	} `json:"userIdentity"`
	Parameters json.RawMessage `json:"requestParameters"`
	Resources  []struct {
		ARN string `json:"ARN"`
	} `json:"resources"`
	Additional struct {
		Recipient map[string]any `json:"recipient"`
	} `json:"additionalEventData"`
}

// about reports whether an event names any of some resources, exactly.
func (e event) about(names ...string) bool {
	var parameters any
	// It was decoded with the event, so it is JSON.
	_ = json.Unmarshal(e.Parameters, &parameters)
	for _, r := range e.Resources {
		if slices.Contains(names, r.ARN) {
			return true
		}
	}
	return mentions(parameters, names)
}

func mentions(value any, names []string) bool {
	switch value := value.(type) {
	case string:
		return slices.Contains(names, value) || slices.Contains(names, unescape(value))
	case []any:
		return slices.ContainsFunc(value, func(item any) bool { return mentions(item, names) })
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Values(value)), func(item any) bool { return mentions(item, names) })
	}
	return false
}

// measured reports whether the attestation of a KMS call had measurements. The
// log leaves out some registers, but the key's policy checks each of them.
func (e event) measured(pcrs map[string]string) bool {
	prefix, seen := "attestationDocumentNitroTPMPCR", 0
	if pcrs["0"] != "" {
		prefix = "attestationDocumentEnclavePCR"
	}
	for index, want := range pcrs {
		got, logged := e.Additional.Recipient[prefix+index].(string)
		if !logged {
			continue
		}
		if !strings.EqualFold(got, want) {
			return false
		}
		seen++
	}
	return seen > 0
}

// global is the region where AWS logs the calls to IAM, wherever they come from.
const global = "us-east-1"

// watch is calls that matter: in one region, by their names, and on what. A
// watch on nothing is of every resource.
type watch struct {
	region string
	names  []string
	on     []string
}

func (w watch) has(e event) bool {
	return slices.Contains(w.names, e.Name) && (len(w.on) == 0 || e.about(w.on...))
}

// changes are what a check must not find since the vault enrolled.
func (t *target) changes(check string) []watch {
	place := t.member.AWS
	switch check {
	case policy.CheckMeasurements:
		// Of every machine, since the vault can move to another one.
		return []watch{{region: place.Region, names: []string{"ModifyInstanceMetadataOptions", "ModifyInstanceAttribute"}}}
	case policy.CheckKeyPolicy:
		return []watch{
			{region: regionOf(place.Key), names: []string{"PutKeyPolicy", "CreateGrant", "ReplicateKey", "DisableKey", "ScheduleKeyDeletion"}, on: []string{place.Key, lastPart(place.Key)}},
			{region: global, names: []string{"UpdateAssumeRolePolicy", "PutRolePolicy", "AttachRolePolicy"}, on: []string{place.Role, lastPart(place.Role)}},
		}
	case policy.CheckWORM:
		return []watch{{region: place.Region, names: []string{"PutBucketObjectLockConfiguration"}, on: []string{place.Bucket}}}
	case policy.CheckLogs:
		return []watch{{region: regionOf(place.Trail), names: []string{"StopLogging", "DeleteTrail", "UpdateTrail", "PutEventSelectors"}, on: []string{place.Trail, lastPart(place.Trail)}}}
	}
	return nil
}

func (t *target) agreements() watch {
	key := t.member.AWS.Key
	return watch{region: regionOf(key), names: []string{"DeriveSharedSecret"}, on: []string{key, lastPart(key)}}
}

// fullSecret is an ARN with the six characters that AWS adds to a name.
var fullSecret = regexp.MustCompile(`^arn:[^:]+:secretsmanager:[^:]+:[^:]+:secret:.+-[A-Za-z0-9]{6}$`)

// reads are those of a secret, by each of the ways to ask for one: its ARN, that
// without the characters that AWS added, and its name.
func reads(secret string) watch {
	partial := secret[:max(0, len(secret)-len("-XXXXXX"))]
	_, name, _ := strings.Cut(partial, ":secret:")
	return watch{region: regionOf(secret), names: []string{"GetSecretValue"}, on: []string{secret, partial, name}}
}

func (t *target) watches() (all []watch) {
	for _, check := range policy.Checks {
		all = append(all, t.changes(check)...)
	}
	all = append(all, t.agreements())
	for _, canary := range t.member.AWS.Canaries {
		all = append(all, reads(canary))
	}
	return all
}

// regions are those whose logs have something that matters.
func (t *target) regions() []string {
	names := []string{t.member.AWS.Region}
	for _, w := range t.watches() {
		names = append(names, w.region)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func regionOf(arn string) string {
	parts := strings.SplitN(arn, ":", 5)
	if len(parts) < 5 {
		return ""
	}
	return parts[3]
}

// keep remembers an event that matters. One that AWS refused changed nothing,
// but nobody has a reason even to try a canary.
func (t *target) keep(e event) error {
	if e.ErrorCode != "" && e.Name != "GetSecretValue" || !e.At.After(t.first) || !slices.ContainsFunc(t.watches(), func(w watch) bool { return w.has(e) }) {
		return nil
	}
	if e.ID == "" {
		return fmt.Errorf("a %s in the log has no ID", e.Name)
	}
	t.history.add(e)
	return nil
}

// find gives the calls of a watch since the vault was enrolled at first, the
// oldest first: those in the log files that were read, now or before, and those
// that CloudTrail has since.
func (t *target) find(ctx context.Context, w watch) (events []event, err error) {
	for _, name := range w.names {
		looked := w.region + " " + name
		since := t.first
		if read, known := t.history.Digests[w.region]; known && t.history.Looked[looked] {
			// The log files have what is older.
			since = read.End.Add(-t.delivery)
		}
		recent, err := t.lookup(ctx, w.region, name, since)
		if err != nil {
			return nil, err
		}
		for _, e := range recent {
			if err := t.keep(e); err != nil {
				return nil, err
			}
		}
		if !t.history.Looked[looked] {
			t.history.Looked[looked], t.history.changed = true, true
		}
	}
	for _, e := range t.history.Events {
		if w.has(e) {
			events = append(events, e)
		}
	}
	slices.SortFunc(events, func(a, b event) int { return cmp.Or(a.At.Compare(b.At), strings.Compare(a.ID, b.ID)) })
	return events, nil
}

func (t *target) in(region string) aws.Config {
	config := t.config.Copy()
	config.Region = region
	return config
}

// lookup asks CloudTrail for the events of one name since a time. It forgets
// them after 90 days.
func (t *target) lookup(ctx context.Context, region, name string, since time.Time) (events []event, err error) {
	pages := cloudtrail.NewLookupEventsPaginator(cloudtrail.NewFromConfig(t.in(region)), &cloudtrail.LookupEventsInput{StartTime: &since,
		LookupAttributes: []trailtypes.LookupAttribute{{AttributeKey: trailtypes.LookupAttributeKeyEventName, AttributeValue: &name}}})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, found := range page.Events {
			var e event
			if err := json.Unmarshal([]byte(aws.ToString(found.CloudTrailEvent)), &e); err != nil {
				return nil, fmt.Errorf("an event of CloudTrail: %w", err)
			}
			events = append(events, e)
		}
	}
	return events, nil
}
