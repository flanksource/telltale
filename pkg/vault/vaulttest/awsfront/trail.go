package awsfront

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/golang-jwt/jwt/v5"
)

// Event is one that LookupEvents gives.
type Event struct {
	EventId         string
	EventName       string
	EventSource     string
	EventTime       float64
	Username        string
	ReadOnly        string
	Resources       []map[string]string
	CloudTrailEvent string
}

func (f *Front) record(c *call, source, name string, detail map[string]any) {
	now := time.Now().UTC()
	id := rand.Text()
	full := map[string]any{"eventVersion": "1.11", "eventID": id, "eventName": name, "eventSource": source, "eventTime": now.Format(time.RFC3339), "awsRegion": Region,
		"userAgent": c.agent, "userIdentity": map[string]any{"arn": c.session.role, "accountId": c.session.account}, "eventType": "AwsApiCall", "recipientAccountId": c.session.account}
	maps.Copy(full, detail)
	text, _ := json.Marshal(full)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events[c.session.account] = append(f.events[c.session.account], Event{EventId: id, EventName: name, EventSource: source, EventTime: float64(now.UnixMilli()) / 1000, ReadOnly: "true", CloudTrailEvent: string(text)})
}

// recordChange logs the calls that change something and that MiniStack leaves
// out of its log, or has under a name that CloudTrail does not use.
func (f *Front) recordChange(c *call, r *http.Request) {
	name, parameters := "", map[string]any{}
	if action, isTrail := strings.CutPrefix(c.action, "cloudtrail:"); isTrail {
		name = action
		_ = json.Unmarshal(c.body, &parameters)
	} else if c.form != nil {
		name = c.action
		for key, values := range c.form {
			parameters[key] = values[0]
		}
	} else if r.Method == http.MethodPut && r.URL.Query().Has("object-lock") {
		name = "PutBucketObjectLockConfiguration"
		parameters["bucketName"] = strings.Trim(r.URL.Path, "/")
	}
	for _, reads := range []string{"Get", "List", "Describe", "Lookup"} {
		if strings.HasPrefix(name, reads) {
			return
		}
	}
	if name != "" {
		f.record(c, c.service+".amazonaws.com", name, map[string]any{"requestParameters": parameters})
	}
}

type lookup struct {
	LookupAttributes []struct{ AttributeKey, AttributeValue string }
	StartTime        *float64
	EndTime          *float64
	MaxResults       *int
	NextToken        *string
}

// lookupEvents adds the front's own events to MiniStack's, and holds back those
// that CloudTrail would not show yet.
func (f *Front) lookupEvents(w http.ResponseWriter, r *http.Request, c *call) {
	var input lookup
	if err := json.Unmarshal(c.body, &input); err != nil {
		f.refuse(w, c, "ValidationException", err.Error())
		return
	}
	var output struct {
		Events    []Event
		NextToken *string `json:",omitempty"`
	}
	if err := f.ask(r.Context(), c.session.account, r.Header.Get("X-Amz-Target"), c.body, &output); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	f.mu.Lock()
	if input.NextToken == nil {
		for _, event := range f.events[c.session.account] {
			if input.has(event) {
				output.Events = append(output.Events, event)
			}
		}
	}
	shown := float64(time.Now().Add(-f.delay).UnixMilli()) / 1000
	silent := f.silent
	f.mu.Unlock()
	output.Events = slices.DeleteFunc(output.Events, func(e Event) bool { return silent || e.EventTime > shown })
	slices.SortStableFunc(output.Events, func(a, b Event) int { return int(b.EventTime*1000) - int(a.EventTime*1000) })
	answer(w, output)
}

func (l lookup) has(e Event) bool {
	if l.StartTime != nil && e.EventTime < *l.StartTime || l.EndTime != nil && e.EventTime > *l.EndTime {
		return false
	}
	for _, attribute := range l.LookupAttributes {
		value := map[string]string{"EventName": e.EventName, "EventSource": e.EventSource, "EventId": e.EventId, "ReadOnly": e.ReadOnly}[attribute.AttributeKey]
		if value != attribute.AttributeValue {
			return false
		}
	}
	return true
}

func (f *Front) fingerprint() string {
	sum := md5.Sum(x509.MarshalPKCS1PublicKey(&f.digests.PublicKey))
	return hex.EncodeToString(sum[:])
}

func (f *Front) listPublicKeys(w http.ResponseWriter) {
	answer(w, map[string]any{"PublicKeyList": []map[string]any{{
		"Value": x509.MarshalPKCS1PublicKey(&f.digests.PublicKey), "Fingerprint": f.fingerprint(),
		"ValidityStartTime": float64(time.Now().AddDate(0, -1, 0).Unix()), "ValidityEndTime": float64(time.Now().AddDate(0, 1, 0).Unix()),
	}}})
}

// chain is the last digest of a trail.
type chain struct{ object, hash, signature string }

// Trail is where digests go.
type Trail struct{ Account, Name, Bucket string }

// Digest writes the signed digest of an hour that ends at a time.
func (f *Front) Digest(ctx context.Context, t Trail, end time.Time) (object string, err error) {
	end = end.UTC().Truncate(time.Second)
	object = fmt.Sprintf("AWSLogs/%s/CloudTrail-Digest/%s/%s/%s_CloudTrail-Digest_%s_%s_%s_%s.json.gz", t.Account, Region, end.Format("2006/01/02"), t.Account, Region, t.Name, Region, end.Format("20060102T150405Z"))
	digest := map[string]any{
		"awsAccountId": t.Account, "digestStartTime": end.Add(-time.Hour).Format(time.RFC3339), "digestEndTime": end.Format(time.RFC3339), "digestS3Bucket": t.Bucket, "digestS3Object": object,
		"digestPublicKeyFingerprint": f.fingerprint(), "digestSignatureAlgorithm": "SHA256withRSA", "logFiles": []any{},
		"previousDigestS3Bucket": nil, "previousDigestS3Object": nil, "previousDigestHashValue": nil, "previousDigestHashAlgorithm": nil, "previousDigestSignature": nil,
	}
	f.mu.Lock()
	previous := f.chains[t.Account+t.Name]
	f.mu.Unlock()
	last := "null"
	if previous != nil {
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
	signature, err := rsa.SignPKCS1v15(rand.Reader, f.digests, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	var packed bytes.Buffer
	writer := gzip.NewWriter(&packed)
	if _, err := writer.Write(text); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	_, err = f.S3(t.Account).PutObject(ctx, &s3.PutObjectInput{Bucket: &t.Bucket, Key: &object, Body: bytes.NewReader(packed.Bytes()),
		Metadata: map[string]string{"signature": hex.EncodeToString(signature), "signature-algorithm": "SHA256withRSA"}})
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chains[t.Account+t.Name] = &chain{object: object, hash: hex.EncodeToString(hash[:]), signature: hex.EncodeToString(signature)}
	return object, nil
}

// S3 is a client that acts as an account.
func (f *Front) S3(account string) *s3.Client {
	return s3.New(s3.Options{Region: Region, BaseEndpoint: &f.URL, UsePathStyle: true, Credentials: credentials.NewStaticCredentialsProvider(account, "test", "")})
}

// Config is an SDK configuration that acts as an account.
func (f *Front) Config(account string) aws.Config {
	return aws.Config{Region: Region, BaseEndpoint: &f.URL, Credentials: credentials.NewStaticCredentialsProvider(account, "test", "")}
}

// WebRoot is the certificate of the issuer's server in PEM.
func (f *Front) WebRoot() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.web.Certificate().Raw})
}

func (f *Front) serveKeys(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		answer(w, map[string]string{"issuer": f.Issuer, "jwks_uri": f.Issuer + "/.well-known/jwks.json"})
	case "/.well-known/jwks.json":
		point, err := f.tokens.PublicKey.Bytes()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		encode := base64.RawURLEncoding.EncodeToString
		answer(w, map[string]any{"keys": []map[string]string{{"kty": "EC", "kid": "front", "use": "sig", "alg": "ES384", "crv": "P-384", "x": encode(point[1:49]), "y": encode(point[49:])}}})
	default:
		http.NotFound(w, r)
	}
}

// identityToken is GetWebIdentityToken with the claims that AWS documents.
func (f *Front) identityToken(w http.ResponseWriter, c *call) {
	f.mu.Lock()
	federated := f.federated[c.session.account]
	f.mu.Unlock()
	if !federated {
		f.refuse(w, c, "OutboundWebIdentityFederationDisabledException", "outbound federation is off")
		return
	}
	now := time.Now()
	about := map[string]any{"aws_account": c.session.account, "source_region": Region, "principal_id": c.session.role}
	if m := c.session.machine; m != nil {
		about["ec2_source_instance_arn"] = fmt.Sprintf("arn:aws:ec2:%s:%s:instance/%s", Region, m.Account, m.ID)
		about["ec2_role_delivery"] = "2.0"
	}
	tags := map[string]string{}
	for i := 1; c.form.Has(fmt.Sprintf("Tags.member.%d.Key", i)); i++ {
		tags[c.form.Get(fmt.Sprintf("Tags.member.%d.Key", i))] = c.form.Get(fmt.Sprintf("Tags.member.%d.Value", i))
	}
	about["request_tags"] = tags
	token := jwt.NewWithClaims(jwt.SigningMethodES384, jwt.MapClaims{
		"iss": f.Issuer, "aud": c.form.Get("Audience.member.1"), "sub": c.session.role, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "jti": rand.Text(), "https://sts.amazonaws.com/": about,
	})
	token.Header["kid"] = "front"
	signed, err := token.SignedString(f.tokens)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	_, _ = fmt.Fprintf(w, `<GetWebIdentityTokenResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetWebIdentityTokenResult><WebIdentityToken>%s</WebIdentityToken><Expiration>%s</Expiration></GetWebIdentityTokenResult></GetWebIdentityTokenResponse>`,
		signed, strings.Replace(now.Add(5*time.Minute).UTC().Format(time.RFC3339), "+00:00", "Z", 1))
}
