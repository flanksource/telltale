// Package memory is the little of AWS that awsfront needs behind it for the
// checks of an observer, in the test's own process. MiniStack has more, and
// needs Docker.
package memory

import (
	"crypto/rand"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type object struct {
	body     []byte
	metadata http.Header
	// marker is over an object that was deleted.
	marker string
}

type key struct {
	arn, policy string
	multiRegion bool
	grants      []map[string]any
}

// AWS is everything of every account.
type AWS struct {
	mu      sync.Mutex
	objects map[string]*object
	keys    map[string]*key
	trails  map[string]map[string]any
	events  []event
}

type event struct {
	account, region string
	entry           map[string]any
}

// New is an AWS with nothing in it.
func New() *AWS {
	return &AWS{objects: map[string]*object{}, keys: map[string]*key{}, trails: map[string]map[string]any{}}
}

var credential = regexp.MustCompile(`Credential=([^/]+)/[^/]+/([^/]+)/([^/]+)/`)

// call is one request, by an account that is its own access key.
type call struct {
	account, region, agent string
	input                  map[string]any
}

func (c *call) text(name string) string {
	value, _ := c.input[name].(string)
	return value
}

func (a *AWS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := &call{agent: r.UserAgent()}
	if match := credential.FindStringSubmatch(r.Header.Get("Authorization")); match != nil {
		c.account, c.region = match[1], match[2]
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	target := r.Header.Get("X-Amz-Target")
	if target == "" {
		a.store(w, r, body)
		return
	}
	if err := json.Unmarshal(body, &c.input); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	action := target[strings.LastIndex(target, ".")+1:]
	answers := map[string]func(*call) (any, string){
		"CreateKey": a.createKey, "DescribeKey": a.describeKey, "GetKeyPolicy": a.keyPolicy, "PutKeyPolicy": a.keyPolicy, "CreateGrant": a.createGrant, "ListGrants": a.listGrants,
		"CreateTrail": a.createTrail, "GetTrail": a.getTrail, "GetTrailStatus": a.trailStatus, "GetEventSelectors": a.selectors, "LookupEvents": a.lookup, "GetSecretValue": a.secret,
	}
	answer := answers[action]
	if answer == nil {
		refuse(w, "UnknownOperationException", "there is no "+action+" here")
		return
	}
	output, problem := answer(c)
	if problem != "" {
		refuse(w, problem, action)
		return
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	_ = json.NewEncoder(w).Encode(output)
}

func refuse(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.Header().Set("X-Amzn-Errortype", code)
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": message})
}

const noKey = "NotFoundException"

func (a *AWS) createKey(c *call) (any, string) {
	id := strings.ToLower(rand.Text())
	multi, _ := c.input["MultiRegion"].(bool)
	k := &key{arn: fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", c.region, c.account, id), policy: c.text("Policy"), multiRegion: multi}
	a.keys[k.arn], a.keys[id] = k, k
	return map[string]any{"KeyMetadata": k.describe(id)}, ""
}

func (k *key) describe(id string) map[string]any {
	return map[string]any{"KeyId": id, "Arn": k.arn, "KeyUsage": "KEY_AGREEMENT", "KeySpec": "ECC_NIST_P256", "KeyState": "Enabled", "Origin": "AWS_KMS", "MultiRegion": k.multiRegion}
}

func (a *AWS) describeKey(c *call) (any, string) {
	k := a.keys[c.text("KeyId")]
	if k == nil {
		return nil, noKey
	}
	return map[string]any{"KeyMetadata": k.describe(k.arn[strings.LastIndex(k.arn, "/")+1:])}, ""
}

func (a *AWS) keyPolicy(c *call) (any, string) {
	k := a.keys[c.text("KeyId")]
	if k == nil {
		return nil, noKey
	}
	if policy := c.text("Policy"); policy != "" {
		k.policy = policy
	}
	return map[string]any{"Policy": k.policy, "PolicyName": "default"}, ""
}

func (a *AWS) createGrant(c *call) (any, string) {
	k := a.keys[c.text("KeyId")]
	if k == nil {
		return nil, noKey
	}
	id := strings.ToLower(rand.Text())
	k.grants = append(k.grants, map[string]any{"GrantId": id, "KeyId": k.arn, "GranteePrincipal": c.text("GranteePrincipal"), "Operations": c.input["Operations"]})
	return map[string]any{"GrantId": id, "GrantToken": id}, ""
}

// listGrants gives 50 at a time, as KMS does unless it is asked for others.
func (a *AWS) listGrants(c *call) (any, string) {
	k, limit := a.keys[c.text("KeyId")], 50
	if k == nil {
		return nil, noKey
	}
	if asked, given := c.input["Limit"].(float64); given {
		limit = int(asked)
	}
	first := max(0, slices.IndexFunc(k.grants, func(g map[string]any) bool { return g["GrantId"] == c.text("Marker") }))
	last := min(first+limit, len(k.grants))
	output := map[string]any{"Grants": k.grants[first:last], "Truncated": last < len(k.grants)}
	if last < len(k.grants) {
		output["NextMarker"] = k.grants[last]["GrantId"]
	}
	return output, ""
}

func (a *AWS) createTrail(c *call) (any, string) {
	arn := fmt.Sprintf("arn:aws:cloudtrail:%s:%s:trail/%s", c.region, c.account, c.text("Name"))
	a.trails[arn] = map[string]any{"Name": c.text("Name"), "TrailARN": arn, "HomeRegion": c.region, "S3BucketName": c.text("S3BucketName"), "IsMultiRegionTrail": c.input["IsMultiRegionTrail"], "LogFileValidationEnabled": c.input["EnableLogFileValidation"]}
	return a.trails[arn], ""
}

func (a *AWS) getTrail(c *call) (any, string) {
	if a.trails[c.text("Name")] == nil {
		return nil, "TrailNotFoundException"
	}
	return map[string]any{"Trail": a.trails[c.text("Name")]}, ""
}

func (a *AWS) trailStatus(*call) (any, string) { return map[string]any{"IsLogging": true}, "" }

func (a *AWS) selectors(*call) (any, string) {
	return map[string]any{"EventSelectors": []map[string]any{{"IncludeManagementEvents": true, "ReadWriteType": "All"}}}, ""
}

// secret is any that is asked for, and logs that it was read.
func (a *AWS) secret(c *call) (any, string) {
	id, at := rand.Text(), time.Now().UTC()
	text, err := json.Marshal(map[string]any{"eventID": id, "eventName": "GetSecretValue", "eventSource": "secretsmanager.amazonaws.com", "eventTime": at.Format(time.RFC3339), "awsRegion": c.region,
		"userAgent": c.agent, "userIdentity": map[string]any{"arn": "arn:aws:iam::" + c.account + ":root"}, "requestParameters": map[string]any{"secretId": c.text("SecretId")}})
	if err != nil {
		return nil, "InternalFailure"
	}
	a.events = append(a.events, event{account: c.account, region: c.region, entry: map[string]any{"EventId": id, "EventName": "GetSecretValue", "EventSource": "secretsmanager.amazonaws.com", "EventTime": float64(at.UnixMilli()) / 1000, "CloudTrailEvent": string(text)}})
	return map[string]any{"ARN": c.text("SecretId"), "SecretString": "nothing"}, ""
}

func (a *AWS) lookup(c *call) (any, string) {
	name := ""
	if attributes, _ := c.input["LookupAttributes"].([]any); len(attributes) > 0 {
		name, _ = attributes[0].(map[string]any)["AttributeValue"].(string)
	}
	start, _ := c.input["StartTime"].(float64)
	entries := []map[string]any{}
	for _, e := range a.events {
		if e.account == c.account && e.region == c.region && (name == "" || e.entry["EventName"] == name) && e.entry["EventTime"].(float64) >= start {
			entries = append(entries, e.entry)
		}
	}
	return map[string]any{"Events": entries}, ""
}

// store is S3, with every bucket there and versioned.
func (a *AWS) store(w http.ResponseWriter, r *http.Request, body []byte) {
	path, err := url.PathUnescape(strings.Trim(r.URL.Path, "/"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	bucket, name, isObject := strings.Cut(path, "/")
	if !isObject {
		a.list(w, bucket, r.URL.Query())
		return
	}
	name = bucket + "/" + name
	o := a.objects[name]
	switch {
	case r.Method == http.MethodPut:
		o = &object{body: body, metadata: http.Header{}}
		for header, values := range r.Header {
			if strings.HasPrefix(header, "X-Amz-Meta-") {
				o.metadata[header] = values
			}
		}
		a.objects[name] = o
	case r.Method == http.MethodDelete && o != nil:
		if version := r.URL.Query().Get("versionId"); version != "" && version == o.marker {
			o.marker = ""
		} else {
			o.marker = rand.Text()
		}
		w.Header().Set("X-Amz-Version-Id", o.marker)
		w.WriteHeader(http.StatusNoContent)
	case o == nil || o.marker != "":
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`)
	default:
		for header, values := range o.metadata {
			w.Header()[header] = values
		}
		_, _ = w.Write(o.body)
	}
}

type listing struct {
	XMLName     xml.Name `xml:"ListBucketResult"`
	IsTruncated bool
	Next        string `xml:"NextContinuationToken,omitempty"`
	Contents    []struct{ Key string }
}

func (a *AWS) list(w http.ResponseWriter, bucket string, query url.Values) {
	const most = 100
	var names []string
	for name, o := range a.objects {
		name, inside := strings.CutPrefix(name, bucket+"/")
		if inside && o.marker == "" && strings.HasPrefix(name, query.Get("prefix")) && name > max(query.Get("start-after"), query.Get("continuation-token")) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	output := listing{IsTruncated: len(names) > most}
	for _, name := range names[:min(most, len(names))] {
		output.Contents = append(output.Contents, struct{ Key string }{name})
		if output.IsTruncated {
			output.Next = name
		}
	}
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(output)
}
