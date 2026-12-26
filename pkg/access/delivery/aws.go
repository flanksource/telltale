package delivery

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

const (
	audienceSTS = "sts.amazonaws.com"
	// shortest is the least that AWS takes, in seconds.
	shortest  = "900"
	maxAnswer = 64 << 10
	// maxSessionName is AWS's.
	maxSessionName = 64
)

var (
	regionName = regexp.MustCompile(`^[a-z0-9-]+$`)
	// unnameable is what AWS takes no part of in the name of a session.
	unnameable = regexp.MustCompile(`[^\w+=,.@-]+`)
	// domains are those of the partitions on the internet.
	domains = map[string]string{"aws": "amazonaws.com", "aws-us-gov": "amazonaws.com", "aws-cn": "amazonaws.com.cn"}
)

// assume makes a session of an IAM role that ends with the token.
func (d *Delivery) assume(ctx context.Context, role access.AWS, token issuer.Token, session string) (*api.AWS, error) {
	partition := strings.SplitN(role.Role, ":", 3)[1]
	domain, known := domains[partition]
	switch {
	case !known:
		return nil, fmt.Errorf("aws: the partition %s is not one that this broker can reach", partition)
	case !regionName.MatchString(role.Region):
		return nil, fmt.Errorf("aws: %q is not a region", role.Region)
	}
	policy, err := ending(role.SessionPolicy, token.Until)
	if err != nil {
		return nil, fmt.Errorf("aws: the session policy: %w", err)
	}
	signed, err := d.Issuer.Sign(token)
	if err != nil {
		return nil, err
	}
	form := url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {"2011-06-15"}, "RoleArn": {role.Role}, "RoleSessionName": {session},
		"WebIdentityToken": {signed}, "DurationSeconds": {shortest}, "Policy": {policy}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://sts."+role.Region+"."+domain+"/", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	answer, err := d.Transport.RoundTrip(r)
	if err != nil {
		return nil, fmt.Errorf("ask AWS for a session: %w", err)
	}
	defer func() { _ = answer.Body.Close() }()
	var told struct {
		ID      string `xml:"AssumeRoleWithWebIdentityResult>Credentials>AccessKeyId"`
		Secret  string `xml:"AssumeRoleWithWebIdentityResult>Credentials>SecretAccessKey"`
		Session string `xml:"AssumeRoleWithWebIdentityResult>Credentials>SessionToken"`
		Code    string `xml:"Error>Code"`
		Message string `xml:"Error>Message"`
	}
	malformed := xml.NewDecoder(io.LimitReader(answer.Body, maxAnswer)).Decode(&told)
	switch {
	case told.Code != "":
		return nil, fmt.Errorf("AWS refused a session of %s: %s: %s", role.Role, told.Code, told.Message)
	case answer.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("AWS gave no session of %s: it answered %d", role.Role, answer.StatusCode)
	case malformed != nil:
		return nil, fmt.Errorf("read the answer of AWS: %w", malformed)
	case told.ID == "" || told.Secret == "" || told.Session == "":
		return nil, errors.New("the answer of AWS lacks a credential")
	}
	return &api.AWS{AccessKeyID: told.ID, SecretAccessKey: told.Secret, SessionToken: told.Session, Region: role.Region}, nil
}

// ending adds to a session policy that nothing is allowed after a moment. AWS
// has no session shorter than 15 minutes, and a grant can have less left.
func ending(policy string, until time.Time) (string, error) {
	if policy == "" {
		policy = `{"Version":"2012-10-17","Statement":{"Effect":"Allow","Action":"*","Resource":"*"}}`
	}
	var document map[string]jsontext.Value
	if err := json.Unmarshal([]byte(policy), &document); err != nil {
		return "", err
	}
	var statements []jsontext.Value
	switch written := document["Statement"]; written.Kind() {
	case '[':
		if err := json.Unmarshal(written, &statements); err != nil {
			return "", err
		}
	case '{':
		statements = []jsontext.Value{written}
	default:
		return "", errors.New("it has no Statement")
	}
	over := `{"Effect":"Deny","Action":"*","Resource":"*","Condition":{"DateGreaterThanEquals":{"aws:CurrentTime":"` + until.UTC().Format(time.RFC3339) + `"}}}`
	joined, err := json.Marshal(append(statements, jsontext.Value(over)))
	if err != nil {
		return "", err
	}
	document["Statement"] = joined
	text, err := json.Marshal(document, json.Deterministic(true))
	return string(text), err
}

// sessionName is who AWS says in its own log that it was.
func sessionName(caller *identity.Caller) string {
	name, _ := caller.Claims["email"].(string)
	if name == "" {
		name = caller.Subject
	}
	name = unnameable.ReplaceAllString(strings.ToLower(name), "-")
	return name[:min(len(name), maxSessionName)]
}
