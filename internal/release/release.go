// Package release tells whether a newer Valmin has been published.
package release

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/valminhq/valmin/internal/mods/semver"
)

const (
	apiBaseURL = "https://api.github.com"
	repository = "valminhq/valmin"
	// checkEvery is how long an answer is kept, and retryAfter how long a failed check is.
	checkEvery = 24 * time.Hour
	retryAfter = time.Hour
	bodyLimit  = 1 << 20
)

// Release is a published version of Valmin and the page describing it.
type Release struct {
	Version string
	URL     string
}

// Checker asks GitHub for the latest release, at most once a day, and only when it is asked
// itself. Build one with New.
type Checker struct {
	client  *http.Client
	baseURL string
	now     func() time.Time
	// running is this build's version. known is false for a build that is not a release, which
	// never asks.
	running semver.Version
	known   bool

	mu     sync.Mutex
	latest *Release
	askAt  time.Time
}

// New returns a checker for the release running, such as "v1.12.1" or "1.12.1". With any other
// text, or none, the checker makes no request and never reports a newer release.
func New(client *http.Client, running string) *Checker {
	v, ok := parse(running)
	return &Checker{client: client, baseURL: apiBaseURL, now: time.Now, running: v, known: ok}
}

// parse reads a version with or without the leading v of its tag.
func parse(version string) (semver.Version, bool) {
	return semver.ParseVersion(strings.TrimPrefix(version, "v"))
}

// Newer returns the latest release when it is newer than the running one, and nil otherwise. A
// check that fails is logged, and the answer from before it stands.
func (c *Checker) Newer(ctx context.Context) *Release {
	if !c.known {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.now().Before(c.askAt) {
		// The answer serves everybody, so a page that is closed does not cancel the check.
		latest, err := c.fetch(context.WithoutCancel(ctx))
		if err != nil {
			slog.WarnContext(ctx, "could not check for a newer release", slog.Any("error", err))
			c.askAt = c.now().Add(retryAfter)
		} else {
			c.latest, c.askAt = latest, c.now().Add(checkEvery)
		}
	}
	if c.latest == nil {
		return nil
	}
	if v, ok := parse(c.latest.Version); !ok || semver.Compare(v, c.running) <= 0 {
		return nil
	}
	return c.latest
}

// fetch reads the latest release, which GitHub picks among those that are not a draft or a
// pre-release.
func (c *Checker) fetch(ctx context.Context) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.baseURL+"/repos/"+repository+"/releases/latest", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build the release request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ask GitHub for the latest release: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the latest release: GitHub answered %s", resp.Status)
	}
	var body struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, bodyLimit)).Decode(&body); err != nil {
		return nil, fmt.Errorf("read the latest release: %w", err)
	}
	if _, ok := parse(body.TagName); !ok {
		return nil, fmt.Errorf("the latest release has the tag %q, which is not a version", body.TagName)
	}
	return &Release{
		Version: strings.TrimPrefix(body.TagName, "v"),
		URL:     "https://github.com/" + repository + "/releases/tag/" + body.TagName,
	}, nil
}
