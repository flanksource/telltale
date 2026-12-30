// Command testflight asks App Store Connect about the build that iphone.sh sends.
//
//	testflight check              fails if Apple has no such app, or would refuse the build's number
//	testflight send <command...>  runs the command that sends the build, and again if that fails
//
// Both need VERSION, BUILD_NUMBER, NOTARY_KEY_FILE, NOTARY_KEY_ID and NOTARY_ISSUER_ID.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	bundle = "com.flanksource.telltale.vault"
	tries  = 3
)

type build struct {
	url, version, number string
	keyFile, key, issuer string
	pause                time.Duration
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "::error::%v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	b, err := read(os.Getenv)
	switch {
	case err != nil:
		return err
	case len(args) == 1 && args[0] == "check":
		return b.check(ctx)
	case len(args) > 1 && args[0] == "send":
		return b.send(ctx, args[1:])
	}
	return errors.New("testflight check | send <command...>")
}

func read(env func(string) string) (build, error) {
	b := build{url: "https://api.appstoreconnect.apple.com", pause: 10 * time.Second}
	for name, to := range map[string]*string{"VERSION": &b.version, "BUILD_NUMBER": &b.number, "NOTARY_KEY_FILE": &b.keyFile, "NOTARY_KEY_ID": &b.key, "NOTARY_ISSUER_ID": &b.issuer} {
		if *to = env(name); *to == "" {
			return b, fmt.Errorf("testflight needs NOTARY_KEY_FILE, NOTARY_KEY_ID, NOTARY_ISSUER_ID, VERSION and BUILD_NUMBER, and has no %s", name)
		}
	}
	// Apple's versions have no pre-releases.
	b.version, _, _ = strings.Cut(b.version, "-")
	_, err := parts(b.number)
	return b, err
}

func parts(number string) (all []int, err error) {
	for text := range strings.SplitSeq(number, ".") {
		part, err := strconv.Atoi(text)
		if err != nil {
			return nil, fmt.Errorf("%q is not the number of a build: %w", number, err)
		}
		all = append(all, part)
	}
	return all, nil
}

func (b build) check(ctx context.Context) error {
	highest, err := b.highest(ctx)
	if err != nil {
		return err
	}
	if highest != "" {
		order, err := compare(b.number, highest)
		if err != nil {
			return err
		}
		if order <= 0 {
			return fmt.Errorf("build %s of version %s would be refused: App Store Connect has build %s already. Start the workflow anew for a higher number", b.number, b.version, highest)
		}
	}
	fmt.Printf("App Store Connect has %s, and takes build %s of version %s\n", bundle, b.number, b.version)
	return nil
}

// send can repeat the command, since Apple takes each number only once.
func (b build) send(ctx context.Context, command []string) error {
	for try := 1; ; try++ {
		sending := exec.CommandContext(ctx, command[0], command[1:]...)
		sending.Stdout, sending.Stderr = os.Stdout, os.Stderr
		failure := sending.Run()
		if failure == nil {
			return nil
		}
		highest, err := b.highest(ctx)
		if err != nil {
			return fmt.Errorf("sending the build failed (%w), and so did asking whether Apple has it: %w", failure, err)
		}
		if highest == b.number {
			fmt.Printf("::notice::Sending the build failed (%v), but App Store Connect has it\n", failure)
			return nil
		}
		if try == tries {
			return fmt.Errorf("the build could not be sent %d times: %w", tries, failure)
		}
		fmt.Printf("::warning::Sending the build failed (%v), and App Store Connect doesn't have it. Trying again\n", failure)
		time.Sleep(b.pause)
	}
}

func compare(a, b string) (int, error) {
	one, err := parts(a)
	if err != nil {
		return 0, err
	}
	other, err := parts(b)
	return slices.Compare(one, other), err
}

// highest is the build of this version with the highest number that Apple has, or empty. A
// failed upload leaves its number free.
func (b build) highest(ctx context.Context) (string, error) {
	var apps, uploads struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				BundleID string `json:"bundleId"`
				Number   string `json:"cfBundleVersion"`
				State    struct {
					State string `json:"state"`
				} `json:"state"`
			} `json:"attributes"`
		} `json:"data"`
	}
	token, err := b.token()
	if err != nil {
		return "", err
	}
	if err := b.get(ctx, token, "/v1/apps", url.Values{"filter[bundleId]": {bundle}, "fields[apps]": {"bundleId"}}, &apps); err != nil {
		return "", err
	}
	id := ""
	for _, app := range apps.Data {
		if app.Attributes.BundleID == bundle {
			id = app.ID
		}
	}
	if id == "" {
		return "", fmt.Errorf("there is no app %s in App Store Connect that this key can see. Somebody has to create it by hand: see clients/apple/TESTFLIGHT.md", bundle)
	}
	query := url.Values{"filter[cfBundleShortVersionString]": {b.version}, "filter[platform]": {"IOS"}, "fields[buildUploads]": {"cfBundleVersion,state"}, "sort": {"-uploadedDate"}, "limit": {"200"}}
	if err := b.get(ctx, token, "/v1/apps/"+id+"/buildUploads", query, &uploads); err != nil {
		return "", err
	}
	highest := ""
	for _, upload := range uploads.Data {
		if state := upload.Attributes.State.State; state != "PROCESSING" && state != "COMPLETE" {
			continue
		}
		order, err := compare(upload.Attributes.Number, cmp.Or(highest, "0"))
		if err != nil {
			return "", err
		}
		if order > 0 {
			highest = upload.Attributes.Number
		}
	}
	return highest, nil
}

func (b build) get(ctx context.Context, token, path string, query url.Values, into any) error {
	for try := 1; ; try++ {
		status, body, err := b.ask(ctx, token, path+"?"+query.Encode())
		switch {
		case err == nil && status == http.StatusOK:
			return json.Unmarshal(body, into)
		case err == nil && (try == tries || status < http.StatusInternalServerError && status != http.StatusTooManyRequests):
			return fmt.Errorf("asking App Store Connect for %s gave %d: %s", path, status, why(body))
		case try == tries:
			return fmt.Errorf("asking App Store Connect for %s: %w", path, err)
		}
		time.Sleep(b.pause)
	}
}

func (b build) ask(ctx context.Context, token, path string) (int, []byte, error) {
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, b.url+path, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<22))
	return response.StatusCode, body, err
}

func (b build) token() (string, error) {
	data, err := os.ReadFile(b.keyFile)
	if err != nil {
		return "", err
	}
	key, err := jwt.ParseECPrivateKeyFromPEM(data)
	if err != nil {
		return "", fmt.Errorf("the key of App Store Connect: %w", err)
	}
	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"iss": b.issuer, "iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix(), "aud": "appstoreconnect-v1"})
	token.Header["kid"] = b.key
	return token.SignedString(key)
}

func why(body []byte) string {
	var answer struct {
		Errors []struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &answer) != nil || len(answer.Errors) == 0 {
		return "it didn't say why"
	}
	var all []string
	for _, e := range answer.Errors {
		all = append(all, e.Code+": "+e.Detail)
	}
	return strings.Join(all, "; ")
}
