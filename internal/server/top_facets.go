package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/flanksource/clicky/entity"
	"github.com/flanksource/telltale/internal/livestream"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
)

// facetsMaxAge is how long one reading of a process's descriptors serves every page,
// GET and follower of it.
const facetsMaxAge = 2 * time.Second

// facetsFollowMinimum is the least interval a facets follower is sent
// readings at: each one lists every descriptor of the process,
// and is outside the sampling CPU budget.
const facetsFollowMinimum = 5 * time.Second

// serveFacets serves a listed process's facets: its header, a page
// of one facet (facet=, offset=, limit=), or, with follow=1, FacetFrames over
// the event stream: each reading as a reset or delta and its pages, ending
// after the first with once=1.
func (h *TopHandler) serveFacets(w http.ResponseWriter, r *http.Request, choice topChoice) {
	pid, err := queryPID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	query := r.URL.Query()
	if query.Get("follow") == "1" {
		h.followFacets(w, r, choice, pid, query.Get("once") == "1")
		return
	}
	header, err := h.facetsHeader(r.Context(), choice, pid)
	if err != nil {
		writeTopError(w, err)
		return
	}
	if query.Get("facet") == "" {
		writeJSON(w, r, header)
		return
	}
	offset, limit, err := facetPaging(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reading, err := h.descriptors.Read(r.Context(), header.Key, pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	page, err := groups.PageFacet(reading, query.Get("facet"), offset, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, r, page)
}

func (h *TopHandler) facetsHeader(ctx context.Context, choice topChoice, pid int) (groups.FacetsHeader, error) {
	value, err := h.latest(ctx, choice, func(live *liveTop, _ TopPolling) (any, error) { return live.top.FacetsHeader(ctx, pid) })
	if err != nil {
		return groups.FacetsHeader{}, err
	}
	return value.(groups.FacetsHeader), nil
}

func (h *TopHandler) followFacets(w http.ResponseWriter, r *http.Request, choice topChoice, pid int, once bool) {
	every, err := followEvery(r, facetsFollowMinimum)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Readings follow their own timer, not the Top's ticks: they are not in the
	// sampling CPU budget, which can space ticks a minute apart on a busy host.
	livestream.Serve(w, r, func(ctx context.Context, send entity.StreamSend) error {
		follower := groups.FacetFollower{PageSize: groups.FacetPageSize}
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			header, err := h.facetsHeader(ctx, choice, pid)
			if err != nil {
				return err
			}
			reading, err := h.descriptors.Read(ctx, header.Key, pid)
			if err != nil {
				return err
			}
			for _, frame := range follower.Next(header, reading) {
				if err := send(entity.StreamEvent{Data: frame}); err != nil {
					return err
				}
			}
			if once {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-h.done:
				return errTopClosed
			case <-ticker.C:
			}
		}
	})
}

// facetPaging is a page request's offset= (default 0) and limit= (default
// groups.FacetPageSize, at most ten pages).
func facetPaging(r *http.Request) (offset, limit int, err error) {
	limit = groups.FacetPageSize
	for _, param := range []struct {
		name  string
		value *int
		least int
	}{{"offset", &offset, 0}, {"limit", &limit, 1}} {
		raw := r.URL.Query().Get(param.name)
		if raw == "" {
			continue
		}
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < param.least {
			return 0, 0, fmt.Errorf("%s=%q must be a whole number of at least %d", param.name, raw, param.least)
		}
		*param.value = parsed
	}
	if limit > 10*groups.FacetPageSize {
		return 0, 0, fmt.Errorf("limit=%d is more than %d", limit, 10*groups.FacetPageSize)
	}
	if facet := r.URL.Query().Get("facet"); !slices.Contains(process.Facets, facet) {
		return 0, 0, fmt.Errorf("facet=%q is not one of %v", facet, process.Facets)
	}
	return offset, limit, nil
}

func writeTopError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, groups.ErrNetUnsupported):
		http.Error(w, err.Error(), http.StatusNotImplemented)
	case errors.Is(err, groups.ErrNotListed):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func writeJSON(w http.ResponseWriter, r *http.Request, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		http.Error(w, fmt.Sprintf("encode %s: %v", r.URL.Path, err), http.StatusInternalServerError)
	}
}
