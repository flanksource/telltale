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
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	// digestAge is how old the last digest can be. CloudTrail writes one an hour.
	digestAge = 2 * time.Hour
	// largest is how much of a file is read, unpacked. CloudTrail begins a new
	// one long before.
	largest = 512 << 20
)

// digest is what CloudTrail signs of an hour: its log files, and the digest
// before it.
type digest struct {
	End               time.Time `json:"digestEndTime"`
	Bucket            string    `json:"digestS3Bucket"`
	Object            string    `json:"digestS3Object"`
	Fingerprint       string    `json:"digestPublicKeyFingerprint"`
	PreviousObject    string    `json:"previousDigestS3Object"`
	PreviousHash      string    `json:"previousDigestHashValue"`
	PreviousSignature string    `json:"previousDigestSignature"`
	Files             []logFile `json:"logFiles"`

	hash, signature string
}

type logFile struct {
	Bucket    string `json:"s3Bucket"`
	Object    string `json:"s3Object"`
	Hash      string `json:"hashValue"`
	Algorithm string `json:"hashAlgorithm"`
}

func (d *digest) checkpoint() checkpoint {
	return checkpoint{Object: d.Object, Hash: d.hash, Signature: d.signature, End: d.End}
}

// chain is the digests of one region.
type chain struct {
	*target
	region string
	store  *s3.Client
	prefix string
	name   *regexp.Regexp
	keys   map[string]*rsa.PublicKey
}

// read goes on through the log files of every region that matters, and gives
// until when it has read all of them.
func (o *Observer) read(ctx context.Context, t *target) (until time.Time, err error) {
	var errs []error
	for _, region := range t.regions() {
		place := t.member.AWS
		c := &chain{target: t, region: region, store: s3.NewFromConfig(t.config), prefix: "AWSLogs/" + place.Account + "/CloudTrail-Digest/" + region + "/"}
		c.name = regexp.MustCompile("/" + regexp.QuoteMeta(place.Account+"_CloudTrail-Digest_"+region+"_"+lastPart(place.Trail)+"_"+regionOf(place.Trail)+"_") + `(\d{8}T\d{6}Z)\.json\.gz$`)
		end, err := c.follow(ctx, o.Node.Now())
		if err != nil {
			errs = append(errs, fmt.Errorf("the log of %s: %w", region, err))
			continue
		}
		if until.IsZero() || end.Before(until) {
			until = end
		}
	}
	return until, errors.Join(errs...)
}

// follow verifies each digest since the last one that was, with its log files,
// and remembers each as soon as it is. One that is missing, changed or restarted
// breaks the chain.
func (c *chain) follow(ctx context.Context, now time.Time) (time.Time, error) {
	last, names, err := c.resume(ctx, now)
	if err != nil {
		return time.Time{}, err
	}
	for _, name := range names {
		next, err := c.after(ctx, last, name)
		if err != nil {
			return time.Time{}, err
		}
		for _, file := range next.Files {
			if err := c.events(ctx, file); err != nil {
				return time.Time{}, fmt.Errorf("log file %s: %w", lastPart(file.Object), err)
			}
		}
		if err := c.advance(next); err != nil {
			return time.Time{}, err
		}
		last = next
	}
	if now.Sub(last.End) > digestAge {
		return time.Time{}, fmt.Errorf("the last digest is of %s", last.End.Format(time.RFC3339))
	}
	return last.End, nil
}

func (c *chain) advance(d *digest) error {
	c.history.Digests[c.region], c.history.changed = d.checkpoint(), true
	return c.history.save()
}

// resume gives the last digest that was verified, or the last one before the
// vault enrolled, and the names of those after it.
func (c *chain) resume(ctx context.Context, now time.Time) (*digest, []string, error) {
	known, resumes := c.history.Digests[c.region]
	names, err := c.list(ctx, known.Object)
	if err != nil {
		return nil, nil, err
	}
	name, since := known.Object, known.End
	if !resumes {
		before := 0
		for before < len(names) && !c.time(names[before]).After(c.member.Since) {
			before++
		}
		if len(names) == 0 {
			return nil, nil, errors.New("the trail has no digests")
		}
		if before == 0 {
			return nil, nil, fmt.Errorf("the chain of digests began at %s, after the vault enrolled", c.time(names[0]).Format(time.RFC3339))
		}
		name, names = names[before-1], names[before:]
		since = c.time(name)
	}
	if c.keys, err = digestKeys(ctx, cloudtrail.NewFromConfig(c.in(c.region)), since.Add(-time.Hour), now); err != nil {
		return nil, nil, err
	}
	d, err := c.digest(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	if resumes && (d.hash != known.Hash || d.signature != known.Signature) {
		return nil, nil, fmt.Errorf("digest %s is not as it was when it was verified", lastPart(name))
	}
	if !resumes {
		err = c.advance(d)
	}
	return d, names, err
}

// after reads the digest that has to follow another one.
func (c *chain) after(ctx context.Context, last *digest, name string) (*digest, error) {
	next, err := c.digest(ctx, name)
	if err != nil {
		return nil, err
	}
	switch {
	case next.PreviousObject == "":
		return nil, fmt.Errorf("the chain of digests began again at %s, after the vault enrolled", next.End.Format(time.RFC3339))
	case next.PreviousObject != last.Object:
		if _, err := c.digest(ctx, next.PreviousObject); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("digest %s was made after %s, and not after %s", lastPart(name), lastPart(next.PreviousObject), lastPart(last.Object))
	case next.PreviousHash != last.hash || next.PreviousSignature != last.signature:
		return nil, fmt.Errorf("digest %s is not the one that the next was made after", lastPart(last.Object))
	}
	return next, nil
}

// list gives the names of the trail's digests after one, in order.
func (c *chain) list(ctx context.Context, after string) (names []string, err error) {
	input := &s3.ListObjectsV2Input{Bucket: &c.member.AWS.Bucket, Prefix: &c.prefix}
	if after != "" {
		input.StartAfter = &after
	}
	pages := s3.NewListObjectsV2Paginator(c.store, input)
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, object := range page.Contents {
			if c.name.MatchString(aws.ToString(object.Key)) {
				names = append(names, *object.Key)
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

// time is what the name of a digest says of its end.
func (c *chain) time(name string) time.Time {
	at, _ := time.Parse("20060102T150405Z", c.name.FindStringSubmatch(name)[1])
	return at
}

func digestKeys(ctx context.Context, client *cloudtrail.Client, since, until time.Time) (map[string]*rsa.PublicKey, error) {
	keys := map[string]*rsa.PublicKey{}
	pages := cloudtrail.NewListPublicKeysPaginator(client, &cloudtrail.ListPublicKeysInput{StartTime: &since, EndTime: &until})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, listed := range page.PublicKeyList {
			key, err := x509.ParsePKCS1PublicKey(listed.Value)
			if err != nil {
				return nil, fmt.Errorf("a key of CloudTrail: %w", err)
			}
			keys[aws.ToString(listed.Fingerprint)] = key
		}
	}
	return keys, nil
}

// digest reads one and checks that CloudTrail signed it for its place.
func (c *chain) digest(ctx context.Context, name string) (*digest, error) {
	d, err := c.readDigest(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("digest %s: %w", lastPart(name), err)
	}
	return d, nil
}

func (c *chain) readDigest(ctx context.Context, name string) (*digest, error) {
	bucket := c.member.AWS.Bucket
	text, metadata, err := c.unpack(ctx, name)
	if err != nil {
		return nil, err
	}
	d := &digest{signature: metadata["signature"]}
	if err := json.Unmarshal(text, d); err != nil {
		return nil, err
	}
	if d.Bucket != bucket || d.Object != name || !c.name.MatchString(name) || !c.time(name).Equal(d.End) {
		return nil, errors.New("it was written somewhere else")
	}
	hash := sha256.Sum256(text)
	d.hash = hex.EncodeToString(hash[:])
	previous := d.PreviousSignature
	if previous == "" {
		previous = "null"
	}
	signature, err := hex.DecodeString(d.signature)
	if err != nil || c.keys[d.Fingerprint] == nil {
		return nil, errors.New("it is not signed with a key of CloudTrail")
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%s/%s\n%s\n%s", d.End.UTC().Format(time.RFC3339), bucket, name, d.hash, previous))
	if err := rsa.VerifyPKCS1v15(c.keys[d.Fingerprint], crypto.SHA256, sum[:], signature); err != nil {
		return nil, errors.New("its signature is wrong")
	}
	return d, nil
}

func (c *chain) unpack(ctx context.Context, name string) (text []byte, metadata map[string]string, err error) {
	object, err := c.store.GetObject(ctx, &s3.GetObjectInput{Bucket: &c.member.AWS.Bucket, Key: &name})
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = object.Body.Close() }()
	reader, err := gzip.NewReader(object.Body)
	if err != nil {
		return nil, nil, err
	}
	text, err = io.ReadAll(io.LimitReader(reader, largest+1))
	if err == nil && len(text) > largest {
		err = fmt.Errorf("it is larger than %d bytes", largest)
	}
	return text, object.Metadata, err
}

// events checks that a log file is as its digest says, and keeps what matters
// of it.
func (c *chain) events(ctx context.Context, file logFile) error {
	if file.Bucket != c.member.AWS.Bucket || file.Algorithm != "SHA-256" {
		return fmt.Errorf("it is in bucket %s with a %s hash, which cannot be checked", file.Bucket, file.Algorithm)
	}
	text, _, err := c.unpack(ctx, file.Object)
	if err != nil {
		return err
	}
	if hash := sha256.Sum256(text); !strings.EqualFold(hex.EncodeToString(hash[:]), file.Hash) {
		return errors.New("it is not as it was when CloudTrail wrote it")
	}
	var log struct{ Records []json.RawMessage }
	if err := json.NewDecoder(bytes.NewReader(text)).Decode(&log); err != nil {
		return err
	}
	watches := c.watches()
	for _, record := range log.Records {
		var named struct {
			Name string `json:"eventName"`
		}
		if err := json.Unmarshal(record, &named); err != nil {
			return err
		}
		if !slices.ContainsFunc(watches, func(w watch) bool { return slices.Contains(w.names, named.Name) }) {
			continue
		}
		var e event
		if err := json.Unmarshal(record, &e); err != nil {
			return fmt.Errorf("a %s: %w", named.Name, err)
		}
		if err := c.keep(e); err != nil {
			return err
		}
	}
	return nil
}
