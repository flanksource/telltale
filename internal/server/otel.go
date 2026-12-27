package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/internal/tracequery"
)

const otelPath = "/api/otel"

func otelHandler(service tracequery.Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+otelPath+"/sources", func(w http.ResponseWriter, r *http.Request) {
		sources, err := service.Sources()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		connectionResponse(w, sources, nil, 200)
	})
	mux.HandleFunc("GET "+otelPath+"/form", func(w http.ResponseWriter, r *http.Request) {
		connectionResponse(w, map[string]any{"schema": rpc.SchemaForStruct(tracequery.Request{}), "defaults": tracequery.Request{Source: "records", Lookback: "1h", Limit: 100, MinSpans: 2}}, nil, 200)
	})
	serve := func(w http.ResponseWriter, r *http.Request) {
		request, lookup, err := traceRequest(r)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if id := r.PathValue("id"); id != "" {
			detail, err := service.Trace(ctx, request, id)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, tracequery.ErrTraceNotFound) {
					status = http.StatusNotFound
				}
				http.Error(w, err.Error(), status)
				return
			}
			connectionResponse(w, detail, nil, 200)
			return
		}
		var result any
		if lookup != nil {
			result, err = service.Lookup(ctx, request, *lookup)
		} else {
			result, err = service.Search(ctx, request)
		}
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		connectionResponse(w, result, nil, 200)
	}
	mux.HandleFunc("GET "+otelPath, serve)
	mux.HandleFunc("GET "+otelPath+"/trace/{id}", serve)
	return mux
}

// traceLookup takes what asks for a filter's values out of a search's parameters.
func traceLookup(values url.Values) (*tracequery.Lookup, error) {
	asked := values.Get("__lookup")
	lookup := &tracequery.Lookup{Filter: values.Get("__lookup_filter"), Query: values.Get("__lookup_q")}
	group := values.Get("__group")
	for _, name := range []string{"__lookup", "__lookup_filter", "__lookup_q", "__group"} {
		values.Del(name)
	}
	if asked == "" {
		return nil, nil
	}
	if asked != "filters" {
		return nil, fmt.Errorf("__lookup must be filters, not %q", asked)
	}
	if group != "" {
		var err error
		if lookup.Group, err = strconv.Atoi(group); err != nil {
			return nil, fmt.Errorf("__group: %w", err)
		}
	}
	return lookup, nil
}

func traceRequest(r *http.Request) (tracequery.Request, *tracequery.Lookup, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return tracequery.Request{}, nil, err
	}
	lookup, err := traceLookup(values)
	if err != nil {
		return tracequery.Request{}, nil, err
	}
	request, err := tracequery.ParseRequest(values)
	if err == nil && request.Source == "" {
		err = errors.New("source is required")
	}
	return request, lookup, err
}
