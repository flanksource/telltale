// Package githubpin writes the IDs of GitHub organizations and repositories next to
// their names in policies and settings. Somebody else can take a name that was given
// up, and never its ID. The proxies need no part in this: they hold a job to each
// claim that is written down.
package githubpin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// GitHub looks names up. Without a token it sees what is public.
type GitHub struct {
	API, Token string
	Transport  http.RoundTripper
}

// ID is the ID of an owner, such as acme, or of a repository, such as acme/app.
func (g GitHub) ID(ctx context.Context, name string) (string, error) {
	owner, repository, whole := strings.Cut(name, "/")
	path, kind := "/users/"+url.PathEscape(owner), "organization or user"
	if whole {
		path, kind = "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(repository), "repository"
	}
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, g.API+path, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	if g.Token != "" {
		request.Header.Set("Authorization", "Bearer "+g.Token)
	}
	// A renamed repository answers from its new address, on the same host.
	response, err := (&http.Client{Transport: g.Transport}).Do(request)
	if err != nil {
		return "", fmt.Errorf("ask GitHub for %s: %w", name, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("GitHub shows you no %s %s: it is not there, or your login cannot see it", kind, name)
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ask GitHub for %s: it answered %s", name, response.Status)
	}
	var found struct {
		ID       int64  `json:"id"`
		Login    string `json:"login"`
		FullName string `json:"full_name"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&found); err != nil {
		return "", fmt.Errorf("ask GitHub for %s: %w", name, err)
	}
	now := found.Login
	if whole {
		now = found.FullName
	}
	if found.ID == 0 || now == "" {
		return "", fmt.Errorf("ask GitHub for %s: the answer is not as expected", name)
	}
	// A job's token has the name exactly so.
	if now != name {
		return "", fmt.Errorf("%s is %s on GitHub: write it like that", name, now)
	}
	return strconv.FormatInt(found.ID, 10), nil
}
