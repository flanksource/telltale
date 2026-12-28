// Package aws opens IAM roles that trust the broker as an OpenID Connect issuer.
package aws

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"

	"github.com/flanksource/telltale/pkg/access/credential"
)

// Type is its name in Cedar actions and credentials.
const Type = "aws"

// Role is an IAM role, assumed with a token that telltale signs.
type Role struct {
	Role          string `json:"role" clicky:"required,title=Role,desc=ARN of the IAM role"`
	Region        string `json:"region" clicky:"required,title=Region,desc=Region whose address the session is asked from such as eu-west-1"`
	SessionPolicy string `json:"sessionPolicy,omitempty" clicky:"title=Session policy,desc=IAM policy as JSON that limits the session further"`
}

var (
	roleARN    = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:role/[\w+=,.@/-]+$`)
	regionName = regexp.MustCompile(`^[a-z]+(-[a-z]+)+-[0-9]+$`)
)

// Validate refuses a role that no session can be made of: its region is part of
// the address that is asked for one.
func (r *Role) Validate() error {
	var errs []error
	if !roleARN.MatchString(r.Role) {
		errs = append(errs, fmt.Errorf("role %q is not the ARN of an IAM role", r.Role))
	}
	if err := credential.Blank("region", r.Region); err != nil {
		errs = append(errs, err)
	} else if !regionName.MatchString(r.Region) {
		errs = append(errs, fmt.Errorf("region %q is not one of AWS, such as eu-west-1", r.Region))
	}
	if r.SessionPolicy != "" {
		_, _, err := r.session()
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (r *Role) Supports() credential.Support {
	return credential.Support{Access: credential.Anywhere()}
}

// session is the session policy, and the statements in it.
func (r *Role) session() (document map[string]jsontext.Value, statements []jsontext.Value, err error) {
	written := jsontext.Value(r.SessionPolicy)
	if !written.IsValid() {
		return nil, nil, errors.New("sessionPolicy is not JSON")
	}
	if err := json.Unmarshal(written, &document); err != nil || document == nil {
		return nil, nil, errors.New("sessionPolicy must be an object")
	}
	switch statement := document["Statement"]; statement.Kind() {
	case '[':
		if err := json.Unmarshal(statement, &statements); err != nil {
			return nil, nil, fmt.Errorf("sessionPolicy: %w", err)
		}
	case '{':
		statements = []jsontext.Value{statement}
	}
	if len(statements) == 0 {
		return nil, nil, errors.New("sessionPolicy has no Statement")
	}
	for i, statement := range statements {
		if err := checkStatement(statement); err != nil {
			return nil, nil, fmt.Errorf("sessionPolicy: Statement[%d] %w", i, err)
		}
	}
	return document, statements, nil
}

// checkStatement refuses what AWS would, once somebody has their grant.
func checkStatement(text jsontext.Value) error {
	var statement map[string]jsontext.Value
	if err := json.Unmarshal(text, &statement); err != nil || statement == nil {
		return errors.New("must be an object")
	}
	var effect string
	if err := json.Unmarshal(statement["Effect"], &effect); err != nil || effect != "Allow" && effect != "Deny" {
		return errors.New("is not usable: its Effect must be Allow or Deny")
	}
	for _, name := range []string{"Action", "Resource"} {
		if credential.Count(statement[name] != nil, statement["Not"+name] != nil) != 1 {
			return fmt.Errorf("is not usable: it needs either %s or Not%s", name, name)
		}
	}
	if statement["Principal"] != nil || statement["NotPrincipal"] != nil {
		return errors.New("is not usable: a session policy cannot have a Principal")
	}
	return nil
}
