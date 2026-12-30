package telltale

import (
	"context"
	"net/http"
	"sync"

	"github.com/flanksource/commons/http/middlewares"
)

type observedKey struct{}

// observed identifies the request a context was marked for. The context also
// reaches requests made on its behalf, such as for a token, which are not it.
type observed struct{ method, url string }

func observedRequest(request *http.Request) bool {
	mark, ok := request.Context().Value(observedKey{}).(observed)
	return ok && mark == observed{request.Method, request.URL.String()}
}

// observeClients captures the requests of every commons HTTP client while the
// HTTP probes are armed. A request it captures is marked, so an instrumented
// transport beneath the client does not record it again.
var observeClients = sync.OnceFunc(func() {
	wrap := captureOutgoing()
	middlewares.Observe(func(next http.RoundTripper) http.RoundTripper {
		return middlewares.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
			if !Armed("http") && !Armed(httpTopKind) || observedRequest(request) {
				return next.RoundTrip(request)
			}
			marked := middlewares.RoundTripperFunc(func(sent *http.Request) (*http.Response, error) {
				mark := observed{sent.Method, sent.URL.String()}
				return next.RoundTrip(sent.WithContext(context.WithValue(sent.Context(), observedKey{}, mark)))
			})
			return httpTransport{next: marked, capture: wrap(marked), wrap: wrap}.RoundTrip(request)
		})
	})
})
