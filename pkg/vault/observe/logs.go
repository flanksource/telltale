package observe

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	trailtypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/flanksource/telltale/pkg/vault"
)

type requestRecord = vault.Record[vault.Request]

const (
	// digestAge is how old the last digest can be. CloudTrail writes one an hour.
	digestAge = 2 * time.Hour
	// digestsRead is how far back the chain is followed each time.
	digestsRead = 48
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
	Parameters json.RawMessage     `json:"requestParameters"`
	Resources  []map[string]string `json:"resources"`
	Additional struct {
		Recipient map[string]any `json:"recipient"`
	} `json:"additionalEventData"`
}

// about reports whether an event names any of some resources.
func (e event) about(resources ...string) bool {
	return slices.ContainsFunc(resources, func(name string) bool {
		return strings.Contains(unescape(string(e.Parameters)), name) || slices.ContainsFunc(e.Resources, func(r map[string]string) bool { return r["ARN"] == name })
	})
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

// lookup gives the events of one name, for as long as CloudTrail has them.
func (t *target) lookup(ctx context.Context, name string) (events []event, err error) {
	pages := cloudtrail.NewLookupEventsPaginator(cloudtrail.NewFromConfig(t.config), &cloudtrail.LookupEventsInput{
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

// logs checks that the trail records everything, and that what it wrote is all
// there.
func (o *Observer) logs(ctx context.Context, t *target) error {
	client, name := cloudtrail.NewFromConfig(t.config), t.member.AWS.Trail
	answer, err := client.GetTrail(ctx, &cloudtrail.GetTrailInput{Name: &name})
	if err != nil {
		return err
	}
	trail := answer.Trail
	switch {
	case trail == nil || aws.ToString(trail.S3BucketName) != t.member.AWS.Bucket:
		return fmt.Errorf("the trail does not write to bucket %s", t.member.AWS.Bucket)
	case !aws.ToBool(trail.IsMultiRegionTrail):
		return errors.New("the trail does not cover every region")
	case !aws.ToBool(trail.LogFileValidationEnabled):
		return errors.New("the trail does not sign what it writes")
	}
	status, err := client.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: &name})
	if err != nil {
		return err
	}
	if !aws.ToBool(status.IsLogging) {
		return errors.New("the trail is stopped")
	}
	if problem := aws.ToString(status.LatestDeliveryError) + aws.ToString(status.LatestDigestDeliveryError); problem != "" {
		return fmt.Errorf("the trail cannot write: %s", problem)
	}
	if err := selects(ctx, client, name); err != nil {
		return err
	}
	if err := t.unchanged(ctx, []string{lastPart(name)}, "StopLogging", "DeleteTrail", "UpdateTrail", "PutEventSelectors"); err != nil {
		return err
	}
	return o.digests(ctx, t, client, lastPart(name))
}

func selects(ctx context.Context, client *cloudtrail.Client, name string) error {
	selectors, err := client.GetEventSelectors(ctx, &cloudtrail.GetEventSelectorsInput{TrailName: &name})
	if err != nil {
		return err
	}
	if len(selectors.AdvancedEventSelectors) > 0 {
		return errors.New("the trail has advanced event selectors, which this version cannot check")
	}
	for _, s := range selectors.EventSelectors {
		if aws.ToBool(s.IncludeManagementEvents) && s.ReadWriteType == trailtypes.ReadWriteTypeAll {
			if len(s.ExcludeManagementEventSources) > 0 {
				return fmt.Errorf("the trail leaves out the events of %s", strings.Join(s.ExcludeManagementEventSources, ", "))
			}
			return nil
		}
	}
	return errors.New("the trail does not record all management events")
}

type digest struct {
	End               time.Time `json:"digestEndTime"`
	Bucket            string    `json:"digestS3Bucket"`
	Object            string    `json:"digestS3Object"`
	Fingerprint       string    `json:"digestPublicKeyFingerprint"`
	PreviousObject    string    `json:"previousDigestS3Object"`
	PreviousHash      string    `json:"previousDigestHashValue"`
	PreviousSignature string    `json:"previousDigestSignature"`

	hash, signature string
}

// digests follows the chain of signed digests back from the last one. One that
// is missing, changed or restarted breaks it.
func (o *Observer) digests(ctx context.Context, t *target, client *cloudtrail.Client, trail string) error {
	place := t.member.AWS
	store := s3.NewFromConfig(t.config)
	prefix := "AWSLogs/" + place.Account + "/CloudTrail-Digest/" + place.Region + "/"
	var names []string
	pages := s3.NewListObjectsV2Paginator(store, &s3.ListObjectsV2Input{Bucket: &place.Bucket, Prefix: &prefix})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, object := range page.Contents {
			if strings.Contains(aws.ToString(object.Key), "_"+trail+"_") {
				names = append(names, *object.Key)
			}
		}
	}
	if len(names) == 0 {
		return errors.New("the trail has no digests")
	}
	keys, err := digestKeys(ctx, client, o.Node.Now())
	if err != nil {
		return err
	}
	slices.Sort(names)
	name := names[len(names)-1]
	var later *digest
	for range digestsRead {
		d, err := readDigest(ctx, store, place.Bucket, name, keys)
		if err != nil {
			return fmt.Errorf("digest %s: %w", lastPart(name), err)
		}
		if later == nil && o.Node.Now().Sub(d.End) > digestAge {
			return fmt.Errorf("the last digest is of %s", d.End.Format(time.RFC3339))
		}
		if later != nil && (d.hash != later.PreviousHash || d.signature != later.PreviousSignature) {
			return fmt.Errorf("digest %s is not the one that the next was made after", lastPart(name))
		}
		if d.End.Before(t.member.Since) {
			return nil
		}
		if d.PreviousObject == "" {
			return fmt.Errorf("the chain of digests began again at %s, after the vault enrolled", d.End.Format(time.RFC3339))
		}
		later, name = d, d.PreviousObject
	}
	return nil
}

func digestKeys(ctx context.Context, client *cloudtrail.Client, now time.Time) (map[string]*rsa.PublicKey, error) {
	since := now.Add(-(digestsRead + 1) * time.Hour)
	answer, err := client.ListPublicKeys(ctx, &cloudtrail.ListPublicKeysInput{StartTime: &since, EndTime: &now})
	if err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, listed := range answer.PublicKeyList {
		key, err := x509.ParsePKCS1PublicKey(listed.Value)
		if err != nil {
			return nil, fmt.Errorf("a key of CloudTrail: %w", err)
		}
		keys[aws.ToString(listed.Fingerprint)] = key
	}
	return keys, nil
}

func readDigest(ctx context.Context, store *s3.Client, bucket, name string, keys map[string]*rsa.PublicKey) (*digest, error) {
	object, err := store.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &name})
	if err != nil {
		return nil, err
	}
	defer func() { _ = object.Body.Close() }()
	packed, err := io.ReadAll(io.LimitReader(object.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	reader, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, err
	}
	text, err := io.ReadAll(io.LimitReader(reader, 64<<20))
	if err != nil {
		return nil, err
	}
	d := &digest{signature: object.Metadata["signature"]}
	if err := json.Unmarshal(text, d); err != nil {
		return nil, err
	}
	if d.Bucket != bucket || d.Object != name {
		return nil, errors.New("it was written somewhere else")
	}
	hash := sha256.Sum256(text)
	d.hash = hex.EncodeToString(hash[:])
	previous := d.PreviousSignature
	if previous == "" {
		previous = "null"
	}
	signature, err := hex.DecodeString(d.signature)
	if err != nil || keys[d.Fingerprint] == nil {
		return nil, errors.New("it is not signed with a key of CloudTrail")
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%s/%s\n%s\n%s", d.End.UTC().Format(time.RFC3339), bucket, name, d.hash, previous))
	if err := rsa.VerifyPKCS1v15(keys[d.Fingerprint], crypto.SHA256, sum[:], signature); err != nil {
		return nil, errors.New("its signature is wrong")
	}
	return d, nil
}

// canaries reads the probe, which has to show up in the log, and then looks for
// reads of the secrets that nobody ever reads.
func (o *Observer) canaries(ctx context.Context, t *target) error {
	mark := newProbe()
	o.mu.Lock()
	if o.probes == nil {
		o.probes = map[string][]string{}
	}
	o.probes[t.member.ID()] = append(o.probes[t.member.ID()], mark)
	marks := slices.Clone(o.probes[t.member.ID()])
	o.mu.Unlock()
	_, err := secretsmanager.NewFromConfig(t.config).GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &t.member.AWS.Probe}, func(options *secretsmanager.Options) { options.AppID = mark })
	if err != nil {
		return fmt.Errorf("read the probe: %w", err)
	}
	deadline := time.Now().Add(o.ProbeWait)
	for {
		events, err := t.lookup(ctx, "GetSecretValue")
		if err != nil {
			return err
		}
		if err := t.tripped(events); err != nil {
			return err
		}
		if t.probed(events, marks) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the log does not show the probe that was read %s ago", o.ProbeWait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// probed finds the latest probe in the log. Until then, it shows everything.
func (t *target) probed(events []event, marks []string) bool {
	for _, e := range events {
		if e.At.After(t.covers) && slices.ContainsFunc(marks, func(mark string) bool { return strings.Contains(e.Agent, mark) }) {
			t.covers = e.At
		}
	}
	return !t.covers.IsZero() && time.Since(t.covers) <= t.trust.Age()
}

func (t *target) tripped(events []event) error {
	for _, e := range events {
		for _, canary := range t.member.AWS.Canaries {
			if !e.At.After(t.member.Since) || !e.about(canary) {
				continue
			}
			if t.state.Tripped[t.member.ID()+" "+e.ID] {
				continue
			}
			t.trips = append(t.trips, vault.Trip{Vault: t.member.ID(), Canary: canary, Event: e.ID, Who: e.Identity.ARN, When: e.At})
		}
	}
	if len(t.trips) > 0 {
		return fmt.Errorf("%s used canary %s", t.trips[0].Who, t.trips[0].Canary)
	}
	return nil
}
