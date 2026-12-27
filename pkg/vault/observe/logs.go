package observe

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	trailtypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

type requestRecord = vault.Record[vault.Request]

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
	until, err := o.read(ctx, t)
	if err := errors.Join(t.unchanged(ctx, policy.CheckLogs), err); err != nil {
		return err
	}
	if t.covers = until.Add(-t.delivery); t.covers.After(t.seen) {
		t.covers = t.seen
	}
	return nil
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

// canaries looks for reads of the secrets that nobody ever reads.
func (t *target) canaries(ctx context.Context) error {
	for _, canary := range t.member.AWS.Canaries {
		if !fullSecret.MatchString(canary) {
			return fmt.Errorf("canary %s is not the full ARN of a secret, so its reads cannot be found", canary)
		}
		events, err := t.find(ctx, reads(canary))
		if err != nil {
			return err
		}
		for _, e := range events {
			if !t.state.Tripped[t.member.ID()+" "+e.ID] {
				t.trips = append(t.trips, vault.Trip{Vault: t.member.ID(), Canary: canary, Event: e.ID, Who: e.Identity.ARN, When: e.At})
			}
		}
	}
	if len(t.trips) > 0 {
		return fmt.Errorf("%s used canary %s", t.trips[0].Who, t.trips[0].Canary)
	}
	return nil
}

// probe reads the secret that is there for it, and waits until the log shows
// that, or an earlier read that is recent enough. Until then, the log says
// nothing of now.
func (o *Observer) probe(ctx context.Context, t *target) error {
	mark := newProbe()
	marks, oldest := o.marks(t, mark)
	_, err := secretsmanager.NewFromConfig(t.config).GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &t.member.AWS.Probe}, func(options *secretsmanager.Options) { options.AppID = mark })
	if err != nil {
		return fmt.Errorf("read the probe: %w", err)
	}
	deadline := time.Now().Add(o.ProbeWait)
	for {
		events, err := t.lookup(ctx, t.member.AWS.Region, "GetSecretValue", oldest.Add(-time.Minute))
		if err != nil {
			return err
		}
		if slices.ContainsFunc(events, func(e event) bool {
			return o.Node.Now().Sub(e.At) <= t.trust.Age() && slices.ContainsFunc(marks, func(mark string) bool { return strings.Contains(e.Agent, mark) })
		}) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the log does not show the probe that was read %s ago", o.ProbeWait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(5*time.Second, max(o.ProbeWait/6, 100*time.Millisecond))):
		}
	}
}

// marks adds one to those that can still show that the log is recent, and gives
// them and when the oldest was used.
func (o *Observer) marks(t *target, mark string) (marks []string, oldest time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.probes == nil {
		o.probes = map[string]map[string]time.Time{}
	}
	key, now := t.member.ID()+" "+t.trust.MaxAge, o.Node.Now()
	if o.probes[key] == nil {
		o.probes[key] = map[string]time.Time{}
	}
	o.probes[key][mark] = now
	oldest = now
	for mark, at := range o.probes[key] {
		if now.Sub(at) > t.trust.Age() {
			delete(o.probes[key], mark)
			continue
		}
		if marks = append(marks, mark); at.Before(oldest) {
			oldest = at
		}
	}
	return marks, oldest
}
