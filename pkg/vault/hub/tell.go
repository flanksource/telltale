package hub

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/hub/notify"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
)

const (
	// alertsLast is how long people hear of a grant that waits.
	alertsLast = time.Hour
	// rarest is the longest between two tries.
	rarest = 10 * time.Minute
)

// tell sends what is new. Each address hears of an event at least once, and not
// again once it did: what was sent is written down, so a restart repeats nothing.
func (h *Hub) tell(ctx context.Context, t *tenant, state *vault.State) error {
	events := notify.Events(ctx, state, t.node, t.organization)
	drafts, err := h.unsigned(ctx, t, state)
	if err != nil {
		return err
	}
	alerts, err := h.alerts(ctx, t, state)
	if err != nil {
		return err
	}
	phones, err := h.store.places(ctx, t.who, addresses)
	if err != nil {
		return err
	}
	watching, err := h.store.places(ctx, t.who, watches)
	if err != nil {
		return err
	}
	hooks, err := h.store.places(ctx, t.who, webhooks)
	if err != nil {
		return err
	}
	var failed error
	for _, e := range slices.Concat(events, drafts, alerts) {
		if e.Kind.ForAll() {
			for name, url := range hooks {
				failed = errors.Join(failed, h.once(ctx, t, notify.Webhook{Client: h.options.Client}, webhooks, name, url, e))
			}
		}
		if h.options.Push == nil {
			continue
		}
		for _, name := range e.To {
			device := name
			if e.Kind == notify.Draft {
				device = watching[name]
			}
			member := state.Members[device]
			if member == nil || member.Suspended != "" || phones[device] == "" {
				continue
			}
			failed = errors.Join(failed, h.once(ctx, t, h.options.Push, addresses, device, phones[device], e))
		}
	}
	return failed
}

func (h *Hub) once(ctx context.Context, t *tenant, sender notify.Sender, kind place, name, address string, e notify.Event) error {
	target := string(kind) + " " + name
	sent, err := h.store.wasSent(ctx, t.who, e.Key(), target)
	if err != nil || sent {
		return err
	}
	key := e.Key() + " " + target
	now := h.options.Now()
	if now.Before(t.tries[key].next) {
		return nil
	}
	switch err := sender.Send(ctx, address, e); {
	case err == nil:
		delete(t.tries, key)
		return h.store.markSent(ctx, t.who, e.Key(), target, now)
	case errors.Is(err, notify.ErrGone):
		h.options.Log.Info("nothing answers there any more", "who", name, "kind", kind)
		return h.store.drop(ctx, t.who, kind, name, address)
	default:
		count := t.tries[key].count + 1
		t.tries[key] = try{count, now.Add(min(h.options.Interval<<min(count, 10), rarest))}
		// The address is somebody's, so it is not in the log.
		h.options.Log.Warn("could not tell", "who", name, "kind", kind, "event", e.Kind, "tries", count, "error", strings.ReplaceAll(err.Error(), address, "…"))
		return nil
	}
}

// unsigned are the drafts that administrators of the organization have not signed,
// for as long as it has too few signatures.
func (h *Hub) unsigned(ctx context.Context, t *tenant, state *vault.State) (events []notify.Event, err error) {
	drafts, err := h.waiting(ctx, t)
	if err != nil {
		return nil, err
	}
	admins, _ := state.Administrators(t.organization)
	for _, d := range drafts {
		signers, err := state.Signers(&d.signed)
		if err != nil || !slices.Contains(signers, t.organization) {
			continue
		}
		missing := slices.DeleteFunc(slices.Clone(admins), func(admin string) bool {
			return slices.ContainsFunc(d.signed.Signatures, func(s vault.Signature) bool { return s.By == admin })
		})
		if has, need := state.Signed(t.organization, &d.signed); has < need {
			events = append(events, notify.Event{Kind: notify.Draft, ID: d.signed.ID(), To: missing})
		}
	}
	return events, nil
}

func (h *Hub) alerts(ctx context.Context, t *tenant, state *vault.State) (events []notify.Event, err error) {
	kept, err := h.store.alerts(ctx, t.who, h.options.Now().Add(-alertsLast))
	if err != nil {
		return nil, err
	}
	for id, body := range kept {
		var alert wire.Alert
		if err := json.Unmarshal(body, &alert); err != nil {
			return nil, err
		}
		events = append(events, notify.Event{Kind: notify.Grant, ID: id, To: notify.People(state, t.organization, alert.People)})
	}
	return events, nil
}
