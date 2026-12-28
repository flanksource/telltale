// Package outgoing is how a hub reaches addresses that organizations give it. One
// of them could name a machine that only the hub can reach.
package outgoing

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/reach"
)

// Check reads an address that somebody gave.
func Check(address string) error {
	u, err := url.Parse(address)
	if err != nil {
		return err
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("%q is not an https address without a password in it", address)
	}
	return nil
}

type secure struct{ next http.RoundTripper }

func (s secure) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := Check(r.URL.String()); err != nil {
		return nil, err
	}
	return s.next.RoundTrip(r)
}

// Client reaches only https addresses of the internet, through no proxy, and
// follows no redirect.
func Client() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: secure{reach.Dialer{}.Transport()},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("it leads somewhere else, which a hub does not follow")
		}}
}
