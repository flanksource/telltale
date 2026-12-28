package provision

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/config"

	"github.com/flanksource/commons-db/cloud/aws"
	"github.com/flanksource/commons-db/cloud/gcp"
	"github.com/flanksource/commons-db/connection"
	commonshttp "github.com/flanksource/commons/http"
	"github.com/flanksource/commons/http/middlewares/awssigv4"

	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/keys/awskms"
	"github.com/flanksource/telltale/pkg/vault/keys/gcpkms"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// The key services in which a service or job can have its key.
const (
	InAWSKMS = "aws-kms"
	InGCPKMS = "gcp-kms"
)

// AWSSession is of whoever the AWS settings of this machine or pod sign in. customize
// changes the client of each service, and may be nil.
func AWSSession(ctx context.Context, region string, customize func(string, *commonshttp.Client) *commonshttp.Client) (*aws.Session, error) {
	settings, err := config.LoadDefaultConfig(ctx, func(o *config.LoadOptions) error {
		o.Region = region
		return nil
	})
	if err != nil {
		return nil, err
	}
	options := aws.SessionOptions{Region: settings.Region, Customize: customize, Credentials: awssigv4.CredentialsProviderFunc(func(ctx context.Context) (awssigv4.Credentials, error) {
		got, err := settings.Credentials.Retrieve(ctx)
		return awssigv4.Credentials{AccessKeyID: got.AccessKeyID, SecretAccessKey: got.SecretAccessKey, SessionToken: got.SessionToken, Expires: got.Expires}, err
	})}
	if settings.BaseEndpoint != nil {
		options.ServiceEndpoints = map[string]string{}
		for _, service := range []string{aws.ServiceSTS, aws.ServiceIAM, aws.ServiceKMS, aws.ServiceCloudFormation} {
			options.ServiceEndpoints[service] = *settings.BaseEndpoint
		}
	}
	return aws.NewSession(options)
}

// GCPKMS is Google Cloud KMS for whoever is signed in on this machine or pod.
func GCPKMS(ctx context.Context) (*gcp.KMSClient, error) {
	tokens, err := gcp.DefaultTokenSource(ctx, gcp.ScopeKMS)
	if err != nil {
		return nil, fmt.Errorf("%w: sign in with `gcloud auth application-default login`", err)
	}
	return gcp.NewKMSClient(gcp.Options{TokenSource: tokens})
}

// StorageKey is a key that encrypts what a service keeps, to use here and as a setting
// of the service. region is for AWS, and may be empty for that of the AWS settings.
func StorageKey(in, id, region string) (keys.Place, service.Storage, error) {
	switch in {
	case InAWSKMS:
		place := awskms.Place{AWSKMS: connection.AWSKMS{KeyID: id, AWSConnection: connection.AWSConnection{Region: region}}}
		setting, err := json.Marshal(map[string]any{"awsKMS": place})
		// The connection does not read this one, as AWSSession does.
		place.Endpoint = os.Getenv("AWS_ENDPOINT_URL")
		return &place, setting, err
	case InGCPKMS:
		if region != "" {
			return nil, nil, fmt.Errorf("a region is for a key in %s: one in %s has its location in its name", InAWSKMS, InGCPKMS)
		}
		place := &gcpkms.Place{GCPKMS: connection.GCPKMS{KeyID: id}}
		setting, err := json.Marshal(map[string]any{"gcpKMS": place})
		return place, setting, err
	}
	return nil, nil, fmt.Errorf("a key is in %s or %s, and not in %q", InAWSKMS, InGCPKMS, in)
}
