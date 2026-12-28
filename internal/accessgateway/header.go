package accessgateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/models"

	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/proxy/egress/connections"
)

// Header is what a connection adds to each request.
type Header struct{ Name, Value string }

// early is how long before its end a credential is looked for again.
func (c *Connections) early() time.Duration {
	if c.Away {
		// It has to be stored elsewhere first, and to get from there to every place.
		return 5 * time.Minute
	}
	return time.Minute
}

// Header is what the requests of a role are sent with by a gateway that runs elsewhere,
// or nil for a role without a credential. It is kept as for requests, so that asking
// often asks no source often.
func (c *Connections) Header(ctx context.Context, to gateway.Target) (*Header, error) {
	upstream, err := c.Upstream(to)
	if err != nil {
		return nil, err
	}
	by, is := upstream.(sender)
	if !is {
		return nil, nil
	}
	got, err := by.loader.get(ctx)
	if err != nil {
		return nil, failure(by.name, err)
	}
	if !within(to.Address, got.address) {
		return nil, errors.New("the credential for this role is for another address")
	}
	return got.header, nil
}

// headerOf has commons-db sign a request that goes nowhere.
func headerOf(ctx context.Context, model models.Connection, address *url.URL) (*Header, error) {
	unusable := says(errors.New("commons-db cannot use it as it is"))
	seen := &nowhere{}
	signed, err := connections.Authenticated(dbcontext.NewContext(ctx).WithHTTPTransport(seen), model, nil)
	if err != nil {
		return nil, unusable
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, unusable
	}
	answer, err := signed.RoundTrip(request)
	if err != nil || seen.request == nil {
		return nil, unusable
	}
	_ = answer.Body.Close()
	if seen.request.URL.String() != address.String() {
		return nil, says(errors.New("it changes the address of a request, which a gateway outside the cluster cannot do"))
	}
	var found *Header
	for name, values := range seen.request.Header {
		if len(values) != 1 || found != nil {
			return nil, says(errors.New("it needs more than one header, and a gateway outside the cluster sends one"))
		}
		found = &Header{name, values[0]}
	}
	return found, nil
}

// nowhere keeps the last request in place of sending it.
type nowhere struct{ request *http.Request }

func (n *nowhere) RoundTrip(r *http.Request) (*http.Response, error) {
	n.request = r
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Header: http.Header{}, Request: r}, nil
}
