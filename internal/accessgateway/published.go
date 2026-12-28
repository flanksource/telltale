package accessgateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/commons-db/cloud/cloudflare"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// published is what an AccessGateway has at Cloudflare, in its status. A name is there
// before anything is made by it: whatever has the name and is not here is of somebody
// else, and is left alone. All fields are written, since a patch leaves out nothing.
type published struct {
	Account string `json:"account"`
	Store   string `json:"store"`
	Address string `json:"address"`
	Worker  string `json:"worker"`
	// Version is the one that gets the requests, and Release what it is made of.
	Version string `json:"version"`
	Release string `json:"release"`
	// Before is the version to go back to until Version has answered.
	Before        string         `json:"before"`
	BeforeRelease string         `json:"beforeRelease"`
	Answered      bool           `json:"answered"`
	Credentials   []credentialAt `json:"credentials"`
	Problem       string         `json:"problem"`
}

// credentialAt is a stored credential, without its value.
type credentialAt struct {
	// Name is that of the connection.
	Name   string `json:"name"`
	Secret string `json:"secret"`
	Origin string `json:"origin"`
	Header string `json:"header"`
}

// published reads what is at Cloudflare, and whether it has to go.
func (s *status) published(ctx context.Context) (now *published, ends bool, err error) {
	object, err := s.resource.Get(ctx, s.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, false, errors.New("the AccessGateway is gone")
	}
	if err != nil {
		return nil, false, fmt.Errorf("read the AccessGateway: %w", err)
	}
	now = &published{}
	if found, is, err := unstructured.NestedMap(object.Object, "status", "cloudflare"); err != nil {
		return nil, false, err
	} else if is {
		text, err := json.Marshal(found)
		if err != nil {
			return nil, false, err
		}
		if err := json.Unmarshal(text, now); err != nil {
			return nil, false, fmt.Errorf("status.cloudflare: %w", err)
		}
	}
	withdrawn, _, err := unstructured.NestedString(object.Object, "status", "withdrawn")
	return now, object.GetDeletionTimestamp() != nil || withdrawn != "", err
}

// publish writes it, or takes it away for nil.
func (s *status) publish(ctx context.Context, now *published) error {
	wanted, err := json.Marshal(now)
	if err != nil {
		return err
	}
	if _, err := s.resource.Patch(ctx, s.name, types.MergePatchType, fmt.Appendf(nil, `{"status":{"cloudflare":%s}}`, wanted), metav1.PatchOptions{}, "status"); err != nil {
		return fmt.Errorf("write the status of the AccessGateway: %w", err)
	}
	return nil
}

var unusual = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func short(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:5])
}

// SecretName is that of a connection's credential in the Secrets Store, which every
// Worker of the account shares.
func SecretName(worker, connection string) string {
	plain := unusual.ReplaceAllString(connection, "-")
	return worker + "-" + plain[:min(len(plain), 40)] + "-" + short(connection)
}

func binding(connection string) string { return "KEY_" + strings.ToUpper(short(connection)) }

// version is what the Worker runs for a plan, and the release that names it.
func (p *Publisher) version(made *plan, store string) (cloudflare.Version, string, error) {
	var none cloudflare.Version
	policies, err := document(made.policies)
	if err != nil {
		return none, "", err
	}
	type held struct {
		Origin string `json:"origin"`
		Secret string `json:"secret"`
		Header string `json:"header"`
	}
	credentials := map[string]held{}
	bindings := []cloudflare.Binding{cloudflare.TextBinding("BROKER", p.settings["BROKER"]), cloudflare.TextBinding("GATEWAY", p.settings["GATEWAY"])}
	for _, one := range made.credentials {
		credentials[one.Name] = held{one.Origin, binding(one.Name), one.Header}
		bindings = append(bindings, cloudflare.SecretBinding(binding(one.Name), store, one.Secret))
	}
	text, err := json.Marshal(credentials, json.Deterministic(true))
	if err != nil {
		return none, "", err
	}
	bindings = append(bindings, cloudflare.TextBinding("CREDENTIALS", string(text)))
	version := cloudflare.Version{MainModule: "access-gateway.js", CompatibilityDate: "2026-07-01", Bindings: bindings,
		Modules: append(slices.Clone(p.files), cloudflare.Module{Name: "policies.yaml", ContentType: cloudflare.Text, Content: policies})}
	hash := sha256.New()
	if err := json.MarshalWrite(hash, version, json.Deterministic(true)); err != nil {
		return none, "", err
	}
	release := hex.EncodeToString(hash.Sum(nil))
	version.Bindings = append(version.Bindings, cloudflare.TextBinding("RELEASE", release))
	return version, release, nil
}

// publish makes Cloudflare have what the plan says. now is kept up to date with every
// step, so that another process can go on from there.
func (p *Publisher) publish(ctx context.Context, made *plan, now *published) error {
	account, address, worker := p.settings["CLOUDFLARE_ACCOUNT"], p.settings["GATEWAY"], p.settings["WORKER"]
	for _, one := range []struct{ field, before, wanted string }{{"accountId", now.Account, account}, {"address", now.Address, address}, {"worker", now.Worker, worker}} {
		if one.before != "" && one.before != one.wanted {
			return fmt.Errorf("the gateway is at Cloudflare with the %s %q, and not %q: delete the AccessGateway and make it again to move it", one.field, one.before, one.wanted)
		}
	}
	api, err := p.client(ctx)
	if err != nil {
		return err
	}
	store, err := api.FindSecretStore(ctx, p.settings["CLOUDFLARE_STORE"])
	if err != nil {
		return err
	}
	if store == nil {
		return fmt.Errorf("the account has no Secrets Store %s", p.settings["CLOUDFLARE_STORE"])
	}
	if now.Store != "" && now.Store != store.ID {
		return errors.New("the gateway has its secrets in another Secrets Store: delete the AccessGateway and make it again to move it")
	}
	version, release, err := p.version(made, store.ID)
	if err != nil {
		return err
	}
	if release == p.failed && p.connections.Now().Before(p.until) {
		return p.why
	}
	if err := p.claim(ctx, api, made, now, published{Account: account, Address: address, Worker: worker, Store: store.ID}); err != nil {
		return err
	}
	if err := p.store(ctx, api, made, store.ID); err != nil {
		return err
	}
	if now.Release != release {
		id, err := api.UploadVersion(ctx, worker, version)
		if err != nil {
			return err
		}
		if now.Answered {
			now.Before, now.BeforeRelease = now.Version, now.Release
		}
		if err := api.DeployVersion(ctx, worker, id); err != nil {
			return err
		}
		now.Version, now.Release, now.Answered = id, release, false
		if err := p.status.publish(ctx, now); err != nil {
			return err
		}
	}
	if err := p.serve(ctx, api); err != nil {
		return err
	}
	if err := p.confirm(ctx, api, now); err != nil {
		return err
	}
	return p.tidy(ctx, api, made, now)
}

// claim writes down the names of what is about to be made, once none of them is taken.
func (p *Publisher) claim(ctx context.Context, api *cloudflare.Client, made *plan, now *published, own published) error {
	taken := func(what, name string) error {
		return fmt.Errorf("the account has the %s %s already, which this gateway did not make", what, name)
	}
	domain, err := api.FindDomain(ctx, p.hostname())
	if err != nil {
		return err
	}
	if domain != nil && domain.Worker != own.Worker {
		return fmt.Errorf("%s is the address of the Worker %s, which this gateway did not make", domain.Hostname, domain.Worker)
	}
	_, err = api.GetWorker(ctx, own.Worker)
	there := err == nil
	if err != nil && !cloudflare.IsNotFound(err) {
		return err
	}
	if there && now.Worker == "" {
		return taken("Worker", own.Worker)
	}
	claimed, next := now.Worker == "", *now
	next.Account, next.Address, next.Worker, next.Store = own.Account, own.Address, own.Worker, own.Store
	next.Credentials = slices.Clone(now.Credentials)
	for _, one := range made.credentials {
		if at := slices.IndexFunc(next.Credentials, func(had credentialAt) bool { return had.Secret == one.Secret }); at >= 0 {
			claimed = claimed || next.Credentials[at] != one
			next.Credentials[at] = one
			continue
		}
		found, err := api.FindSecret(ctx, own.Store, one.Secret)
		if err != nil {
			return err
		}
		if found != nil {
			return taken("secret", one.Secret)
		}
		next.Credentials, claimed = append(next.Credentials, one), true
	}
	// None of it is this gateway's before all of it can be.
	*now = next
	if claimed {
		if err := p.status.publish(ctx, now); err != nil {
			return err
		}
	}
	if there {
		return nil
	}
	// A Worker that somebody deleted has no version any more.
	now.Version, now.Release, now.Before, now.BeforeRelease, now.Answered = "", "", "", "", false
	_, err = api.CreateWorker(ctx, own.Worker)
	return err
}

// store writes the credentials that are new to this process.
func (p *Publisher) store(ctx context.Context, api *cloudflare.Client, made *plan, store string) error {
	for _, one := range made.credentials {
		header, had := made.headers[one.Name]
		if !had || p.stored[one.Secret] == header {
			continue
		}
		if err := api.PutSecret(ctx, store, one.Secret, header.Value); err != nil {
			return fmt.Errorf("store the credential of the connection %s: %w", one.Name, err)
		}
		p.stored[one.Secret] = header
	}
	return nil
}

func (p *Publisher) hostname() string { return strings.TrimPrefix(p.settings["GATEWAY"], "https://") }

// serve gives the Worker its address, once it has something to run.
func (p *Publisher) serve(ctx context.Context, api *cloudflare.Client) error {
	domain, err := api.FindDomain(ctx, p.hostname())
	if err != nil || domain != nil {
		return err
	}
	zone, err := api.FindZone(ctx, p.settings["CLOUDFLARE_ZONE"])
	if err != nil {
		return err
	}
	if zone == nil {
		return fmt.Errorf("the account has no zone %s", p.settings["CLOUDFLARE_ZONE"])
	}
	return api.PutDomain(ctx, p.settings["WORKER"], p.hostname(), *zone)
}

// confirm waits until the version answers, or goes back to the one before. The first
// version has none, and its address can take minutes to work, so it is asked again later.
func (p *Publisher) confirm(ctx context.Context, api *cloudflare.Client, now *published) error {
	deadline := time.Now().Add(p.Patience)
	for {
		err := p.answers(ctx, now.Release)
		if err == nil {
			break
		}
		if now.Answered || now.Before == "" {
			return fmt.Errorf("the gateway is published, but %w", err)
		}
		if time.Now().After(deadline) {
			p.failed, p.until = now.Release, p.connections.Now().Add(pausing)
			if back := api.DeployVersion(ctx, now.Worker, now.Before); back != nil {
				return fmt.Errorf("the new version does not work, since %v, and going back failed: %w", err, back)
			}
			now.Version, now.Release, now.Before, now.BeforeRelease, now.Answered = now.Before, now.BeforeRelease, "", "", true
			p.why = fmt.Errorf("the new version does not work, so the one before runs again: %w", err)
			return errors.Join(p.why, p.status.publish(ctx, now))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(2*time.Second, p.Patience/4)):
		}
	}
	if now.Answered {
		return nil
	}
	now.Answered, now.Before, now.BeforeRelease = true, "", ""
	return p.status.publish(ctx, now)
}

// tidy deletes the credentials that no role needs any more.
func (p *Publisher) tidy(ctx context.Context, api *cloudflare.Client, made *plan, now *published) error {
	var left []credentialAt
	for _, one := range now.Credentials {
		if slices.ContainsFunc(made.credentials, func(used credentialAt) bool { return used.Secret == one.Secret }) {
			left = append(left, one)
			continue
		}
		if err := api.DeleteSecret(ctx, now.Store, one.Secret); err != nil {
			return err
		}
		delete(p.stored, one.Secret)
	}
	if len(left) == len(now.Credentials) {
		return nil
	}
	now.Credentials = left
	return p.status.publish(ctx, now)
}

// withdraw deletes all that this gateway made. The address goes first.
func (p *Publisher) withdraw(ctx context.Context, now *published) error {
	if now.Worker == "" {
		return nil
	}
	api, err := p.client(ctx)
	if api == nil {
		return err
	}
	if now.Account != p.settings["CLOUDFLARE_ACCOUNT"] {
		return fmt.Errorf("the gateway is in the account %s, and not in %s", now.Account, p.settings["CLOUDFLARE_ACCOUNT"])
	}
	domain, err := api.FindDomain(ctx, strings.TrimPrefix(now.Address, "https://"))
	if err != nil {
		return err
	}
	if domain != nil && domain.Worker == now.Worker {
		if err := api.DeleteDomain(ctx, domain.ID); err != nil {
			return err
		}
	}
	if err := api.DeleteWorker(ctx, now.Worker); err != nil {
		return err
	}
	for _, one := range now.Credentials {
		if err := api.DeleteSecret(ctx, now.Store, one.Secret); err != nil {
			return err
		}
		delete(p.stored, one.Secret)
	}
	p.log(event{Event: "withdrawn", Name: now.Worker})
	return p.status.publish(ctx, nil)
}
