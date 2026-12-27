package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/flanksource/telltale/pkg/access/credential"
)

const (
	gitHelper = "credential.https://github.com.helper"
	// answer is a credential helper of git, which reads the token from the
	// environment so that no process list has it.
	answer = `!f() { if [ "$1" = get ]; then printf 'username=x-access-token\npassword=%s\n' "$GH_TOKEN"; fi; }; f`
)

// Installer gives one token to gh, and to git for https://github.com alone.
type Installer struct{}

func (Installer) Usage() credential.Usage {
	return credential.Usage{Gives: "GH_TOKEN, GITHUB_TOKEN, and git over HTTPS to github.com", Several: "One at a time"}
}

func (Installer) Install(issued []credential.Issued, options credential.Options) (*credential.Installation, error) {
	installation := &credential.Installation{Release: func(ctx context.Context) error {
		var errs []error
		for _, one := range issued {
			errs = append(errs, revoke(ctx, options.Transport, one))
		}
		return errors.Join(errs...)
	}}
	if err := credential.Single(issued, "gh and git"); err != nil {
		return installation, err
	}
	made, err := credential.Read[token](issued[0])
	if err != nil {
		return installation, err
	}
	// Git takes more settings from the environment by their number.
	first := 0
	if count, set := options.Lookup("GIT_CONFIG_COUNT"); set && count != "" {
		if first, err = strconv.Atoi(count); err != nil || first < 0 {
			return installation, fmt.Errorf("GIT_CONFIG_COUNT is %q, which git does not take either", count)
		}
	}
	at := func(n int) string { return strconv.Itoa(first + n) }
	installation.Set = map[string]string{
		"GH_TOKEN": made.Token, "GITHUB_TOKEN": made.Token, "GIT_CONFIG_COUNT": at(2),
		// An empty one drops those that come before, such as the keychain's.
		"GIT_CONFIG_KEY_" + at(0): gitHelper, "GIT_CONFIG_VALUE_" + at(0): "",
		"GIT_CONFIG_KEY_" + at(1): gitHelper, "GIT_CONFIG_VALUE_" + at(1): answer,
	}
	return installation, nil
}

// revoke ends a token before its hour is over.
func revoke(ctx context.Context, transport http.RoundTripper, issued credential.Issued) error {
	made, err := credential.Read[token](issued)
	if err == nil {
		issued.Expires = made.Ends
		err = credential.Ask(ctx, transport, credential.Call{Method: http.MethodDelete, URL: api + "/installation/token", Bearer: made.Token, Header: headers}, nil)
	}
	if err != nil {
		return fmt.Errorf("the GitHub token of %s could not be revoked, and works until %s: %w", issued.Role, issued.Expires.Local().Format("15:04"), err)
	}
	return nil
}
