package aws

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access/credential"
)

// others are the ways that an AWS tool finds other credentials than those of the
// grant, or takes these for others. Some prefer a profile to the keys beside it.
var others = []string{
	"AWS_CREDENTIAL_EXPIRATION", "AWS_ACCOUNT_ID", "AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_ROLE_ARN", "AWS_ROLE_SESSION_NAME", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_FULL_URI",
	"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_AUTHORIZATION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", "AWS_SECURITY_TOKEN", "AWS_BEARER_TOKEN_BEDROCK",
}

// keys are what a tool would use whatever profile it is told to.
var keys = []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION", "AWS_DEFAULT_REGION"}

// Installer gives one session in variables, and each of several as a profile that
// is named by its role. Then there is no default, so that no command uses the
// wrong one by accident.
type Installer struct{}

func (Installer) Usage() credential.Usage {
	return credential.Usage{Gives: "AWS_ACCESS_KEY_ID and the variables beside it", Several: "A profile for each, named as its role, and no default"}
}

func (Installer) Install(issued []credential.Issued, _ credential.Options) (*credential.Installation, error) {
	sessions := make([]session, len(issued))
	for i, one := range issued {
		var err error
		if sessions[i], err = credential.Read[session](one); err != nil {
			return nil, err
		}
	}
	if len(sessions) == 1 {
		made := sessions[0]
		return &credential.Installation{Unset: others, Set: map[string]string{
			"AWS_ACCESS_KEY_ID": made.AccessKeyID, "AWS_SECRET_ACCESS_KEY": made.SecretAccessKey, "AWS_SESSION_TOKEN": made.SessionToken,
			"AWS_CREDENTIAL_EXPIRATION": issued[0].Expires.UTC().Format(time.RFC3339), "AWS_REGION": made.Region, "AWS_DEFAULT_REGION": made.Region,
		}}, nil
	}
	var config, secrets strings.Builder
	for i, made := range sessions {
		name := issued[i].Role
		fmt.Fprintf(&config, "[profile %s]\nregion = %s\n", name, made.Region)
		fmt.Fprintf(&secrets, "[%s]\naws_access_key_id = %s\naws_secret_access_key = %s\naws_session_token = %s\n", name, made.AccessKeyID, made.SecretAccessKey, made.SessionToken)
	}
	return &credential.Installation{
		Unset: slices.Concat(others, keys),
		// Without a profile, a tool would go on to ask the machine that it is on.
		Set: map[string]string{"AWS_EC2_METADATA_DISABLED": "true"},
		Files: []credential.File{
			{Variable: "AWS_CONFIG_FILE", Name: "aws-config", Content: []byte(config.String())},
			{Variable: "AWS_SHARED_CREDENTIALS_FILE", Name: "aws-credentials", Content: []byte(secrets.String())},
		},
	}, nil
}
