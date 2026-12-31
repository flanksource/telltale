// Package wire is what a hub and those who use it say to each other. Somebody
// who is known signs a vault.Statement of one of the kinds that no ledger takes,
// with one of these as its body, and posts it to Statements.
package wire

import (
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Paths of a hub.
const (
	Statements = "/v1/statements"
	Join       = "/v1/join"
	// Boxes has the messages of an invite at /<id>/<number>.
	Boxes = "/v1/boxes"
	// Members tells a device or an administrator whether they are enrolled, at
	// /<digest>?ledger=.
	Members = "/v1/members"
	// Claims takes a Claim of a phone, and Ledgers the Begin that follows it.
	Claims  = "/v1/claims"
	Ledgers = "/v1/ledgers"
	// Places has where the vaults of an organization's name are, for somebody who was
	// only told that. The words of an invite show whether the hub said the truth.
	Places = "/v1/places"
	// Account has what somebody who signed up on the hub's page can do: /vaults lists
	// theirs, /codes takes a Name, and /confirm and /discard take a Mine. Account itself
	// is the Page, for anybody.
	Account = "/v1/account"
	// Start is where a code is, after a #, for whoever opens it without the app.
	Start = "/start"
	// App is where an iPhone gets the app.
	App = "/app"
	// Hosted has the ledgers that the hub runs, at /<environment>/<organization>.
	Hosted = "/ledgers/"
)

// HubName is that of every hub in its organization.
const HubName = "hub"

// Claim is a phone's, with the code that somebody scanned. Claimant is a secret that the
// phone made, so that it can go on after a lost connection, and nobody else can.
type Claim struct {
	Ticket   string `json:"ticket"`
	Claimant string `json:"claimant"`
}

// Claimed is what the hub adds to a vault that begins: a ledger with a key of its own.
type Claimed struct {
	Organization string             `json:"organization"`
	Environment  ledger.Environment `json:"environment"`
	// Ledger is its origin.
	Ledger string `json:"ledger"`
	Key    string `json:"key"`
	URL    string `json:"url"`
}

// Begin starts that ledger with the first entry that the phone made.
type Begin struct {
	Claim
	Network vault.Network `json:"network"`
}

// Connect has the hub follow the ledgers of a network, for one organization.
type Connect struct {
	Network vault.Network `json:"network"`
}

// Connected is the hub's own member there, which administrators enrol.
type Connected struct {
	Member vault.Member `json:"member"`
}

// Invite opens a mailbox. The hub learns only the first of the words.
type Invite struct {
	Word  string    `json:"word"`
	Until time.Time `json:"until"`
}

// Hello is a device's first message, which finds the invite by its word.
type Hello struct {
	Ledger string `json:"ledger"`
	Word   string `json:"word"`
	Body   []byte `json:"body"`
}

// Box is a mailbox, and what one of the two sides shows to use it.
type Box struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// Enrolment is how far a newcomer's enrolment is. Signed is there once it counts.
type Enrolment struct {
	// Administrators are the entries that changed them since the first, so that a
	// newcomer who has read no ledger can check who signed.
	Administrators []ledger.Entry `json:"administrators,omitempty"`
	Signed         *vault.Signed  `json:"signed,omitempty"`
	Has            int            `json:"has"`
	Need           int            `json:"need"`
}

// Draft is a statement for others to sign.
type Draft struct {
	Signed vault.Signed `json:"signed"`
}

// Fetch has nothing to say.
type Fetch struct{}

// Fetched is what waits for an administrator, and the network as administrators
// last changed it. Anybody of the organization gets that.
type Fetched struct {
	Drafts  []vault.Signed `json:"drafts,omitempty"`
	Network *vault.Signed  `json:"network,omitempty"`
}

// Address is where Apple reaches the app of the device that signs this. Without a
// token the device gets nothing any more.
type Address struct {
	Token string `json:"token"`
}

// Webhook gets the organization's notifications. Without a URL there is none.
type Webhook struct {
	URL string `json:"url"`
}

// Watch has a device, as organization/name, get what waits for the administrator
// who signs this. Without one, none does.
type Watch struct {
	Device string `json:"device"`
}

// Alert is for people of the organization to look at a grant of an access broker.
type Alert struct {
	Grant  string   `json:"grant"`
	People []string `json:"people"`
}

// Page is what the hub's page needs before anybody signed in.
type Page struct {
	PublishableKey string     `json:"publishableKey"`
	Production     bool       `json:"production"`
	App            *IPhoneApp `json:"app,omitempty"`
}

// IPhoneApp is where an iPhone gets the app, while it is not in the App Store.
type IPhoneApp struct {
	// URL has the .ipa file of a development build, which only registered iPhones take.
	URL     string `json:"url,omitempty"`
	Version string `json:"version,omitempty"`
	// TestFlight is Apple's link to join the tests, for any iPhone.
	TestFlight string `json:"testFlight,omitempty"`
}

// Vault is one of an account's. Genesis and Mark are there once it began.
type Vault struct {
	Organization string             `json:"organization"`
	Environment  ledger.Environment `json:"environment"`
	State        string             `json:"state"`
	Genesis      string             `json:"genesis,omitempty"`
	Mark         string             `json:"mark,omitempty"`
	At           time.Time          `json:"at"`
}

// Name is what an account wants to call a vault.
type Name struct {
	Organization string             `json:"organization"`
	Environment  ledger.Environment `json:"environment"`
}

// Code is a link for one phone. Seconds is how long it works, since the clock of whoever
// shows it can be wrong.
type Code struct {
	Link    string `json:"link"`
	Seconds int    `json:"seconds"`
}

// Mine names one of an account's vaults by its first entry.
type Mine struct {
	Genesis string `json:"genesis"`
}

// Failure is every answer that is not a success.
type Failure struct {
	Error string `json:"error"`
}
