package aws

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

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

const (
	// shortest is the least that AWS takes, in seconds.
	shortest  = "900"
	maxAnswer = 64 << 10
	// maxSessionName is AWS's.
	maxSessionName = 64
)

var (
	// unnameable is what AWS takes no part of in the name of a session.
	unnameable = regexp.MustCompile(`[^\w+=,.@-]+`)
	// domains are those of the partitions on the internet.
	domains = map[string]string{"aws": "amazonaws.com", "aws-us-gov": "amazonaws.com", "aws-cn": "amazonaws.com.cn"}
)

// Issuer assumes roles itself: the holder of a grant could leave out the limits
// of theirs.
type Issuer struct {
	Signer *issuer.Issuer
	// Transport must keep nothing.
	Transport http.RoundTripper
}

// session is one of an IAM role.
type session struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
	Region          string `json:"region"`
}

// Check refuses a role of a partition that is on a network of its own.
func (i Issuer) Check(role credential.Role) error {
	_, err := domain(role.(*Role))
	return err
}

func domain(role *Role) (string, error) {
	parts := strings.SplitN(role.Role, ":", 3)
	if len(parts) < 3 {
		return "", fmt.Errorf("aws: role %q is not the ARN of an IAM role", role.Role)
	}
	if domain, known := domains[parts[1]]; known {
		return domain, nil
	}
	return "", fmt.Errorf("aws: the partition %s is not one that this broker can reach", parts[1])
}

// Issue makes a session that ends with the lease.
func (i Issuer) Issue(ctx context.Context, lease credential.Lease) (*credential.Issued, error) {
	role := lease.Role.(*Role)
	domain, err := domain(role)
	if err != nil {
		return nil, err
	}
	if err := role.Validate(); err != nil {
		return nil, fmt.Errorf("aws: %w", err)
	}
	policy, err := ending(*role, lease.Until)
	if err != nil {
		return nil, fmt.Errorf("aws: the session policy: %w", err)
	}
	subject, err := issuer.Subject(lease.Name, lease.Caller)
	if err != nil {
		return nil, err
	}
	signed, err := i.Signer.Sign(issuer.Token{Subject: subject, Audience: issuer.AudienceAWS, Until: lease.Until})
	if err != nil {
		return nil, err
	}
	form := url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {"2011-06-15"}, "RoleArn": {role.Role}, "RoleSessionName": {sessionName(lease.Caller)},
		"WebIdentityToken": {signed}, "DurationSeconds": {shortest}, "Policy": {policy}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://sts."+role.Region+"."+domain+"/", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	answer, err := credential.Client(i.Transport).Do(r)
	if err != nil {
		return nil, fmt.Errorf("ask AWS for a session: %w", err)
	}
	defer func() { _ = answer.Body.Close() }()
	made, err := read(answer, role)
	if err != nil {
		return nil, err
	}
	return credential.New(lease, Type, made)
}

// read is what AWS answered.
func read(answer *http.Response, role *Role) (*session, error) {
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
	return &session{AccessKeyID: told.ID, SecretAccessKey: told.Secret, SessionToken: told.Session, Region: role.Region}, nil
}

// ending adds to a session policy that nothing is allowed after a moment. AWS
// has no session shorter than 15 minutes, and a grant can have less left.
func ending(role Role, until time.Time) (string, error) {
	if role.SessionPolicy == "" {
		role.SessionPolicy = `{"Version":"2012-10-17","Statement":{"Effect":"Allow","Action":"*","Resource":"*"}}`
	}
	document, statements, err := role.session()
	if err != nil {
		return "", err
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
