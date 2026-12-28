package awsfront

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// digestKey is the one of a region, as AWS has it.
func (f *Front) digestKey(region string) (*rsa.PrivateKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key := f.digests[region]; key != nil {
		return key, nil
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err == nil {
		f.digests[region] = key
	}
	return key, err
}

func fingerprint(key *rsa.PrivateKey) string {
	sum := md5.Sum(x509.MarshalPKCS1PublicKey(&key.PublicKey))
	return hex.EncodeToString(sum[:])
}

func (f *Front) listPublicKeys(w http.ResponseWriter, c *call) {
	key, err := f.digestKey(c.region)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	answer(w, map[string]any{"PublicKeyList": []map[string]any{{
		"Value": x509.MarshalPKCS1PublicKey(&key.PublicKey), "Fingerprint": fingerprint(key),
		"ValidityStartTime": float64(time.Now().AddDate(-1, 0, 0).Unix()), "ValidityEndTime": float64(time.Now().AddDate(0, 1, 0).Unix()),
	}}})
}

// chain is the last digest of a trail in a region, and which events its log
// files have.
type chain struct {
	object, hash, signature string
	end, until              time.Time
	delivered               map[string]bool
}

// Trail is where digests go. Region is whose calls they are of, and Home where
// the trail was made. Without one it is that of the package.
type Trail struct{ Account, Name, Bucket, Region, Home string }

func (t Trail) region() string { return cmp.Or(t.Region, Region) }

func (t Trail) key() string { return t.Account + " " + t.Name + " " + t.region() }

func (f *Front) chain(t Trail) chain {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.chains[t.key()]; c != nil {
		return *c
	}
	return chain{delivered: map[string]bool{}}
}

var errAlreadyCovered = errors.New("digest interval already covered")

// Digest writes the calls until a time to a log file, unless they are to come
// later, and then the signed digest of an hour that ends at that time.
func (f *Front) Digest(ctx context.Context, t Trail, end time.Time) (object string, err error) {
	f.writing.Lock()
	defer f.writing.Unlock()
	end = end.UTC().Truncate(time.Second)
	previous := f.chain(t)
	if !end.After(previous.end) {
		return "", fmt.Errorf("%w: the last digest is of %s, which is not before %s", errAlreadyCovered, previous.end, end)
	}
	files, ids, err := f.deliver(ctx, t, previous, end)
	if err != nil {
		return "", err
	}
	key, err := f.digestKey(t.region())
	if err != nil {
		return "", err
	}
	object = fmt.Sprintf("AWSLogs/%s/CloudTrail-Digest/%s/%s/%s_CloudTrail-Digest_%s_%s_%s_%s.json.gz", t.Account, t.region(), end.Format("2006/01/02"), t.Account, t.region(), t.Name, cmp.Or(t.Home, Region), end.Format("20060102T150405Z"))
	digest := map[string]any{
		"awsAccountId": t.Account, "digestStartTime": end.Add(-time.Hour).Format(time.RFC3339), "digestEndTime": end.Format(time.RFC3339), "digestS3Bucket": t.Bucket, "digestS3Object": object,
		"digestPublicKeyFingerprint": fingerprint(key), "digestSignatureAlgorithm": "SHA256withRSA", "logFiles": files,
		"previousDigestS3Bucket": nil, "previousDigestS3Object": nil, "previousDigestHashValue": nil, "previousDigestHashAlgorithm": nil, "previousDigestSignature": nil,
	}
	last := "null"
	if previous.object != "" {
		last = previous.signature
		digest["previousDigestS3Bucket"], digest["previousDigestS3Object"] = t.Bucket, previous.object
		digest["previousDigestHashValue"], digest["previousDigestHashAlgorithm"], digest["previousDigestSignature"] = previous.hash, "SHA-256", previous.signature
	}
	text, err := json.Marshal(digest)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(text)
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%s/%s\n%x\n%s", end.Format(time.RFC3339), t.Bucket, object, hash, last))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	if err := f.put(ctx, t, object, text, map[string]string{"signature": hex.EncodeToString(signature), "signature-algorithm": "SHA256withRSA"}); err != nil {
		return "", err
	}
	f.extend(t, &chain{object: object, hash: hex.EncodeToString(hash[:]), signature: hex.EncodeToString(signature), end: end, until: previous.until, delivered: previous.delivered}, ids)
	return object, nil
}

// extend makes a digest the last of its trail, with the events of its log file.
func (f *Front) extend(t Trail, next *chain, ids []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if until := next.end.Add(-f.delay); !f.silent && until.After(next.until) {
		next.until = until
	}
	for _, id := range ids {
		next.delivered[id] = true
	}
	f.chains[t.key()] = next
}

// deliver writes a log file of what no other has yet, and gives how a digest
// lists it.
func (f *Front) deliver(ctx context.Context, t Trail, previous chain, end time.Time) (files []map[string]any, ids []string, err error) {
	files = []map[string]any{}
	pending, err := f.pending(ctx, t, previous, end)
	if err != nil || len(pending) == 0 {
		return files, nil, err
	}
	records := []json.RawMessage{}
	for _, e := range pending {
		records, ids = append(records, json.RawMessage(e.CloudTrailEvent)), append(ids, e.EventId)
	}
	text, err := json.Marshal(map[string]any{"Records": records})
	if err != nil {
		return nil, nil, err
	}
	object := fmt.Sprintf("AWSLogs/%s/CloudTrail/%s/%s/%s_CloudTrail_%s_%s_%s.json.gz", t.Account, t.region(), end.Format("2006/01/02"), t.Account, t.region(), end.Format("20060102T1504Z"), rand.Text()[:16])
	hash := sha256.Sum256(text)
	files = append(files, map[string]any{"s3Bucket": t.Bucket, "s3Object": object, "hashValue": hex.EncodeToString(hash[:]), "hashAlgorithm": "SHA-256"})
	return files, ids, f.put(ctx, t, object, text, nil)
}

func (f *Front) pending(ctx context.Context, t Trail, previous chain, end time.Time) ([]Event, error) {
	f.mu.Lock()
	events, delay, silent := slices.Clone(f.events[t.Account]), f.delay, f.silent
	f.mu.Unlock()
	if silent {
		return nil, nil
	}
	events = slices.DeleteFunc(events, func(e Event) bool { return e.region != t.region() })
	input := map[string]any{"EndTime": seconds(end)}
	if !previous.until.IsZero() {
		input["StartTime"] = seconds(previous.until.Add(-5 * time.Second))
	}
	for more := true; more; {
		body, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var page found
		if err := f.ask(ctx, t.Account, t.region(), "com.amazonaws.cloudtrail.v20131101.CloudTrail_20131101.LookupEvents", body, &page); err != nil {
			return nil, err
		}
		events, input["NextToken"], more = append(events, page.Events...), page.NextToken, page.NextToken != nil
	}
	until := seconds(end.Add(-delay))
	return slices.DeleteFunc(events, func(e Event) bool { return previous.delivered[e.EventId] || e.EventTime > until || e.ofData() }), nil
}

// ofData reports whether an event is one that a trail leaves out unless it is
// asked for them.
func (e Event) ofData() bool {
	return e.EventSource == "s3.amazonaws.com" && (strings.Contains(e.EventName, "Object") && !strings.Contains(e.EventName, "Bucket"))
}

func (f *Front) put(ctx context.Context, t Trail, object string, text []byte, metadata map[string]string) error {
	var packed bytes.Buffer
	writer := gzip.NewWriter(&packed)
	if _, err := writer.Write(text); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	_, err := f.S3(t.Account).PutObject(ctx, &s3.PutObjectInput{Bucket: &t.Bucket, Key: &object, Body: bytes.NewReader(packed.Bytes()), Metadata: metadata})
	return err
}

func (f *Front) deliverDue(ctx context.Context, t Trail, end time.Time) error {
	_, err := f.Digest(ctx, t, end)
	// A manual digest can cover this tick while the writer waits for the lock.
	if errors.Is(err, errAlreadyCovered) {
		return nil
	}
	return err
}

// Deliver writes the digest of a trail again and again, as AWS does each hour.
// Stop ends that, and says if one could not be written.
func (f *Front) Deliver(t Trail, every time.Duration) (stop func() error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				done <- nil
				return
			case <-time.After(every):
			}
			if err := f.deliverDue(ctx, t, time.Now()); err != nil && ctx.Err() == nil {
				done <- fmt.Errorf("digests of %s: %w", t.Name, err)
				return
			}
		}
	}()
	return func() error {
		cancel()
		return <-done
	}
}

// Withhold takes a digest or a log file away, as when it was deleted or has not
// come yet, until back is called.
func (f *Front) Withhold(ctx context.Context, t Trail, object string) (back func() error, err error) {
	store := f.S3(t.Account)
	marker, err := store.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &t.Bucket, Key: &object})
	if err != nil {
		return nil, err
	}
	if marker.VersionId == nil {
		return nil, errors.New("the bucket keeps no versions, so the object is gone for good")
	}
	return func() error {
		_, err := store.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &t.Bucket, Key: &object, VersionId: marker.VersionId})
		return err
	}, nil
}
