package awsfront

import (
	"crypto/rand"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Event is one that LookupEvents gives.
type Event struct {
	EventId         string
	EventName       string
	EventSource     string
	EventTime       float64
	Username        string
	ReadOnly        string
	Resources       []map[string]string
	CloudTrailEvent string

	region string
}

// Happening is a call that somebody made at some time.
type Happening struct {
	Region, Source, Name  string
	At                    time.Time
	Who, Agent, ErrorCode string
	Parameters            map[string]any
}

// Happens adds a call to an account's log, and gives its ID.
func (f *Front) Happens(account string, h Happening) string {
	detail := map[string]any{"requestParameters": h.Parameters}
	if h.ErrorCode != "" {
		detail["errorCode"] = h.ErrorCode
	}
	return f.log(&call{agent: h.Agent, region: h.Region, session: session{account: account, role: h.Who}}, h.At, h.Source, h.Name, detail)
}

func (f *Front) record(c *call, source, name string, detail map[string]any) {
	f.log(c, time.Now(), source, name, detail)
}

func (f *Front) log(c *call, at time.Time, source, name string, detail map[string]any) string {
	id, region := rand.Text(), c.region
	if source == "iam.amazonaws.com" {
		region = global
	}
	full := map[string]any{"eventVersion": "1.11", "eventID": id, "eventName": name, "eventSource": source, "eventTime": at.UTC().Format(time.RFC3339), "awsRegion": region,
		"userAgent": c.agent, "userIdentity": map[string]any{"arn": c.session.role, "accountId": c.session.account}, "eventType": "AwsApiCall", "recipientAccountId": c.session.account}
	maps.Copy(full, detail)
	text, _ := json.Marshal(full)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events[c.session.account] = append(f.events[c.session.account], Event{EventId: id, EventName: name, EventSource: source, EventTime: seconds(at), ReadOnly: "true", CloudTrailEvent: string(text), region: region})
	return id
}

// recordChange logs the calls that change something and that MiniStack leaves
// out of its log, or has under a name that CloudTrail does not use.
func (f *Front) recordChange(c *call, r *http.Request) {
	name, parameters := "", map[string]any{}
	if action, isTrail := strings.CutPrefix(c.action, "cloudtrail:"); isTrail {
		name = action
		_ = json.Unmarshal(c.body, &parameters)
	} else if c.form != nil {
		name = c.action
		for key, values := range c.form {
			parameters[key] = values[0]
		}
	} else if r.Method == http.MethodPut && r.URL.Query().Has("object-lock") {
		name = "PutBucketObjectLockConfiguration"
		parameters["bucketName"] = strings.Trim(r.URL.Path, "/")
	}
	for _, reads := range []string{"Get", "List", "Describe", "Lookup"} {
		if strings.HasPrefix(name, reads) {
			return
		}
	}
	if name != "" {
		f.record(c, c.service+".amazonaws.com", name, map[string]any{"requestParameters": parameters})
	}
}

type lookup struct {
	LookupAttributes []struct{ AttributeKey, AttributeValue string }
	StartTime        *float64
	EndTime          *float64
	MaxResults       *int
	NextToken        *string
}

// remembered is how long LookupEvents has an event. Log files have it for good.
const remembered = 90 * 24 * time.Hour

type found struct {
	Events    []Event
	NextToken *string `json:",omitempty"`
}

// lookupEvents adds the front's own events to MiniStack's, and holds back those
// that CloudTrail would not show yet, or no more.
func (f *Front) lookupEvents(w http.ResponseWriter, r *http.Request, c *call) {
	var input lookup
	if err := json.Unmarshal(c.body, &input); err != nil {
		f.refuse(w, c, "ValidationException", err.Error())
		return
	}
	var output found
	if err := f.ask(r.Context(), c.session.account, c.region, r.Header.Get("X-Amz-Target"), c.body, &output); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	f.mu.Lock()
	if input.NextToken == nil {
		for _, event := range f.events[c.session.account] {
			if event.region == c.region && input.has(event) {
				output.Events = append(output.Events, event)
			}
		}
	}
	shown, forgotten := seconds(time.Now().Add(-f.delay)), seconds(time.Now().Add(-remembered))
	silent := f.silent
	f.mu.Unlock()
	output.Events = slices.DeleteFunc(output.Events, func(e Event) bool { return silent || e.EventTime > shown || e.EventTime < forgotten })
	slices.SortStableFunc(output.Events, func(a, b Event) int { return int(b.EventTime*1000) - int(a.EventTime*1000) })
	answer(w, output)
}

func seconds(at time.Time) float64 { return float64(at.UnixMilli()) / 1000 }

func (l lookup) has(e Event) bool {
	if l.StartTime != nil && e.EventTime < *l.StartTime || l.EndTime != nil && e.EventTime > *l.EndTime {
		return false
	}
	for _, attribute := range l.LookupAttributes {
		value := map[string]string{"EventName": e.EventName, "EventSource": e.EventSource, "EventId": e.EventId, "ReadOnly": e.ReadOnly}[attribute.AttributeKey]
		if value != attribute.AttributeValue {
			return false
		}
	}
	return true
}
