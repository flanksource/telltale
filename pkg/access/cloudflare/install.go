package cloudflare

import (
	"github.com/flanksource/telltale/pkg/access/credential"
)

// Installer gives one session to Wrangler and to Cloudflare's SDKs.
type Installer struct{}

func (Installer) Usage() credential.Usage {
	return credential.Usage{Gives: "CLOUDFLARE_API_BASE_URL, CLOUDFLARE_API_TOKEN and CLOUDFLARE_ACCOUNT_ID", Several: "One at a time"}
}

func (Installer) Install(issued []credential.Issued, options credential.Options) (*credential.Installation, error) {
	if err := credential.Single(issued, "Cloudflare's tools"); err != nil {
		return nil, err
	}
	session, err := options.Session(issued[0])
	if err != nil {
		return nil, err
	}
	installation := &credential.Installation{
		Unset: []string{"CLOUDFLARE_API_KEY", "CLOUDFLARE_EMAIL", "CLOUDFLARE_ACCOUNT_ID", "CF_API_TOKEN", "CF_API_KEY", "CF_EMAIL", "CF_ACCOUNT_ID", "CF_API_BASE_URL"},
		Set:   map[string]string{"CLOUDFLARE_API_BASE_URL": session.Address + "/client/v4", "CLOUDFLARE_API_TOKEN": session.Token},
	}
	if session.Account != "" {
		installation.Set["CLOUDFLARE_ACCOUNT_ID"] = session.Account
	}
	return installation, nil
}
