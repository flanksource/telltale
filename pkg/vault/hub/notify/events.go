// Package notify finds what people of an organization have to look at, and tells
// them. What it sends names nothing: Apple, chat services and lock screens see it.
package notify

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/holder"
)

// Kind is what happened.
type Kind string

const (
	Approve  Kind = "approve"
	Settling Kind = "settling"
	Done     Kind = "done"
	Canary   Kind = "canary"
	Draft    Kind = "draft"
	Grant    Kind = "grant"
)

// Texts is all that is said of each, with no names in it.
var Texts = map[Kind]string{
	Approve:  "Somebody asks to use a secret, and needs you to agree.",
	Settling: "Somebody asked for something that waits a while first. You can refuse it already.",
	Done:     "What you asked for is done, or was refused.",
	Canary:   "Somebody touched what nobody should. Look at your vault now.",
	Draft:    "A change to your vault needs your signature.",
	Grant:    "Somebody asks for access, and needs you to look at it.",
}

// ForAll reports whether a webhook of the whole organization hears of it, and not
// only the one who asked.
func (k Kind) ForAll() bool { return k != Done && k != Grant }

// Event is something for some devices, or administrators, to look at.
type Event struct {
	Kind Kind
	// ID is that of the request, the trip, the draft or the grant.
	ID string
	// To are members or administrators, as organization/name.
	To []string
}

// Key names an event for good, so that nobody hears of it twice.
func (e Event) Key() string { return string(e.Kind) + " " + e.ID }

// recent is how long after a request is over somebody still hears of its end. A hub
// that connects later does not tell of everything that ever was.
const recent = time.Hour

// Events are what the ledgers say that an organization's devices should look at.
func Events(ctx context.Context, state *vault.State, node *vault.Node, organization string) (events []Event) {
	devices := devicesOf(state, organization)
	now := node.Now()
	for id, request := range state.Requests {
		if now.After(request.Body.Expires.Add(recent)) {
			continue
		}
		if state.Results[id] != nil || refusedByExecutor(state, request) {
			if slices.Contains(devices, request.By) {
				events = append(events, Event{Kind: Done, ID: id, To: []string{request.By}})
			}
			continue
		}
		c, err := holder.Open(ctx, state, node, node.Network, id, now)
		if c == nil {
			continue
		}
		answered := func(device string) bool {
			return slices.ContainsFunc(state.Releases, func(r *vault.Record[vault.Release]) bool { return r.By == device && r.Body.Request == id }) ||
				slices.ContainsFunc(state.Refusals, func(r *vault.Record[vault.Refusal]) bool { return r.By == device && r.Body.Request == id })
		}
		if err == nil {
			if offers := c.Offers(); len(offers) > 0 {
				if to := those(devices, func(device string) bool { return !answered(device) && c.May(ctx, device, offers[0]) == nil }); len(to) > 0 {
					events = append(events, Event{Kind: Approve, ID: id, To: to})
				}
			}
			continue
		}
		if errors.Is(err, holder.ErrWait) && c.Operation != nil && c.Operation.Settling() > 0 {
			holds := func(device string) bool {
				_, short, _ := strings.Cut(device, "/")
				member := state.Holder(c.Quorum, short)
				return device != request.By && member != nil && member.ID() == device && !answered(device)
			}
			if to := those(devices, holds); len(to) > 0 {
				events = append(events, Event{Kind: Settling, ID: id, To: to})
			}
		}
	}
	for id, trip := range state.Trips {
		if len(devices) > 0 && slices.Contains(state.Affected(trip.Body.Vault), organization) {
			events = append(events, Event{Kind: Canary, ID: id, To: devices})
		}
	}
	return events
}

func refusedByExecutor(state *vault.State, request *vault.Record[vault.Request]) bool {
	return slices.ContainsFunc(state.Refusals, func(r *vault.Record[vault.Refusal]) bool {
		return r.Body.Request == request.ID && r.By == request.Body.Executor
	})
}

func devicesOf(state *vault.State, organization string) (devices []string) {
	for name, member := range state.Members {
		if member.Organization == organization && member.Role == vault.RoleDevice && member.Suspended == "" {
			devices = append(devices, name)
		}
	}
	slices.Sort(devices)
	return devices
}

func those(names []string, are func(string) bool) (found []string) {
	for _, name := range names {
		if are(name) {
			found = append(found, name)
		}
	}
	return found
}

// People are the devices of some people of an organization.
func People(state *vault.State, organization string, people []string) []string {
	return those(devicesOf(state, organization), func(device string) bool { return slices.Contains(people, state.Members[device].Person) })
}
