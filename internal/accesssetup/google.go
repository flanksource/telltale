package accesssetup

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/flanksource/telltale/internal/calls"
)

// Google makes OAuth clients in the Google Cloud console, which has no API for the
// kind that people sign in to a website with. It opens a browser that the person
// can see, with a profile that is gone afterwards, and they sign in there
// themselves.
type Google struct {
	// Console is https://console.cloud.google.com, but for tests.
	Console string
	// HeadlessChrome pins tests to the installed Chrome with its sandbox.
	// Auto-discovery prefers Chromium, which may lack a usable sandbox on Linux.
	HeadlessChrome string
	Tell           func(format string, args ...any)
	Poll           time.Duration
	// Patience is how long the form may take to look as expected once it is there.
	Patience time.Duration
	// Calls says what is opened and entered.
	Calls *calls.Announcer
}

// Client is an OAuth client of the type "Web application".
type Client struct {
	Project  string
	Name     string
	Redirect string
}

// Credentials are what the console shows once.
type Credentials struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

//go:embed google.js
var console string

// Create fills in the form. Where the page is not as expected, it asks the person to
// do that, and still takes the result from the page.
func (g Google) Create(ctx context.Context, client Client) (*Credentials, error) {
	profile, err := os.MkdirTemp("", "telltale-google-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(profile) }()
	options := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.Flag("headless", g.HeadlessChrome != ""), chromedp.UserDataDir(profile))
	if g.HeadlessChrome != "" {
		options = append(options, chromedp.ExecPath(g.HeadlessChrome))
	}
	allocator, stop := chromedp.NewExecAllocator(ctx, options...)
	defer stop()
	quiet := func(string, ...any) {}
	tab, closing := chromedp.NewContext(allocator, chromedp.WithErrorf(quiet), chromedp.WithLogf(quiet), chromedp.WithDebugf(quiet))
	defer closing()

	page := g.Console + "/auth/clients/create?" + url.Values{"project": {client.Project}}.Encode()
	g.Calls.Made("Chrome opens "+page, calls.Option{Name: "profile", Value: profile + ", which is deleted afterwards"})
	if err := chromedp.Run(tab, chromedp.Navigate(page)); err != nil {
		return nil, fmt.Errorf("open the Google Cloud console: %w", err)
	}
	g.Tell("Sign in to Google in the window that opened.")
	if err := g.until(tab, "form", nil); err != nil {
		return nil, fmt.Errorf("wait for the form: %w", err)
	}
	g.Calls.Made("Google Cloud console, Create OAuth client", calls.Option{Name: "Application type", Value: "Web application"}, calls.Option{Name: "Name", Value: client.Name}, calls.Option{Name: "Authorized redirect URI", Value: client.Redirect})
	if err := g.fill(tab, client); err != nil {
		if ctx.Err() != nil || tab.Err() != nil {
			return nil, errors.Join(err, context.Cause(ctx))
		}
		g.Tell("The page is not as expected (%v). Fill it in yourself, in the same window:\n\n  Application type          Web application\n  Name                      %s\n  Authorized redirect URI   %s\n\nThen choose Create, and leave the window open.", err, client.Name, client.Redirect)
	}
	var made Credentials
	if err := g.until(tab, "result", &made); err != nil {
		return nil, fmt.Errorf("wait for the new client: %w", err)
	}
	return &made, nil
}

func (g Google) fill(tab context.Context, client Client) error {
	for _, step := range []struct{ name, value string }{{"openType", ""}, {"chooseWeb", ""}, {"focusName", client.Name}, {"addRedirect", ""}, {"focusRedirect", client.Redirect}, {"create", ""}} {
		limited, stop := context.WithTimeout(tab, g.Patience)
		err := g.until(limited, step.name, nil)
		if err == nil && step.value != "" {
			err = chromedp.Run(limited, chromedp.KeyEvent(step.value))
		}
		if err == nil && step.value != "" {
			err = g.until(limited, "focused", step.value)
		}
		stop()
		if err != nil {
			return fmt.Errorf("step %s: %w", step.name, err)
		}
	}
	return nil
}

// until repeats a step of google.js until it says that it is done. For the step
// focused, into is what the field must have, and otherwise where the answer goes.
func (g Google) until(ctx context.Context, step string, into any) error {
	argument := "null"
	if text, ok := into.(string); ok {
		quoted, err := json.Marshal(text)
		if err != nil {
			return err
		}
		argument, into = string(quoted), nil
	}
	for {
		var answer json.RawMessage
		err := chromedp.Run(ctx, chromedp.Evaluate("("+console+")("+fmt.Sprintf("%q", step)+", "+argument+")", &answer))
		// The page may be between two addresses, where nothing can be asked.
		if err == nil && string(answer) != "null" && string(answer) != "false" {
			if into == nil {
				return nil
			}
			return json.Unmarshal(answer, into)
		}
		if err := wait(ctx, g.Poll); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return errors.New("there is nothing like it on the page")
			}
			return errors.New("the browser was closed, or this was stopped")
		}
	}
}
