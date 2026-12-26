// Package principal is a caller as Cedar policies see it, the same to every
// gateway.
package principal

import (
	"net/url"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// The kinds of caller.
const (
	User     cedargo.EntityType = "User"
	Workload cedargo.EntityType = "Workload"
)

// Schema declares them in Cedar's schema language, as Of makes them.
const Schema = `entity User = { issuer: String, subject: String, email?: String, email_verified?: Bool, groups?: Set<String> } tags String;
entity Workload = { issuer: String, subject: String, groups?: Set<String> } tags String;`

// Person reports whether a caller is somebody who signed in: only they come
// through a client.
func Person(caller *identity.Caller) bool { return caller.Client != "" }

// Of is a caller as policies see it: a User who signed in, or a Workload.
// It has its issuer's name and its subject, and as tags every claim that is a
// string. A User also has the email that the provider gives, and whether it
// checked it. One whose token lists groups has those.
func Of(caller *identity.Caller) (cedargo.EntityUID, cedargo.EntityMap) {
	kind, attributes := Workload, cedargo.RecordMap{"issuer": cedargo.String(caller.Provider), "subject": cedargo.String(caller.Subject)}
	if Person(caller) {
		kind = User
		if email, ok := caller.Claims["email"].(string); ok && email != "" {
			verified, _ := caller.Claims["email_verified"].(bool)
			attributes["email"], attributes["email_verified"] = cedargo.String(email), cedargo.Boolean(verified)
		}
	}
	if groups, ok := caller.Claims["groups"].([]any); ok {
		var names []cedargo.Value
		for _, group := range groups {
			if name, ok := group.(string); ok {
				names = append(names, cedargo.String(name))
			}
		}
		attributes["groups"] = cedargo.NewSet(names...)
	}
	// Escaped, so no subject of one issuer can be taken for another's.
	uid := cedargo.NewEntityUID(kind, cedargo.String(url.PathEscape(caller.Provider)+"/"+caller.Subject))
	claims := cedargo.RecordMap{}
	for name, value := range caller.Claims {
		if text, ok := value.(string); ok {
			claims[cedargo.String(name)] = cedargo.String(text)
		}
	}
	return uid, cedargo.EntityMap{uid: {UID: uid, Tags: cedargo.NewRecord(claims), Attributes: cedargo.NewRecord(attributes)}}
}
