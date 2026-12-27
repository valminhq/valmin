package release

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// github serves answer as the latest release and counts the requests it gets.
type github struct {
	status   int
	answer   string
	requests int
}

func (g *github) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.requests++
	if r.URL.Path != "/repos/valminhq/valmin/releases/latest" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.WriteHeader(g.status)
	_, _ = io.WriteString(w, g.answer)
}

// checker is a checker for running that asks g, and the clock it reads.
func checker(t *testing.T, running string, g *github) (*Checker, *time.Time) {
	t.Helper()
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := New(srv.Client(), running)
	c.baseURL, c.now = srv.URL, func() time.Time { return now }
	return c, &now
}

func TestNewer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, running, tag string
		want               string
		requests           int
	}{
		{"a newer release, both with a v", "v1.12.1", "v1.13.0", "1.13.0", 1},
		{"an archive build, stamped without a v", "1.12.1", "v1.13.0", "1.13.0", 1},
		{"numbers, not text", "v1.9.0", "v1.10.0", "1.10.0", 1},
		{"the same release", "1.13.0", "v1.13.0", "", 1},
		{"an older release than the running one", "v1.14.0", "v1.13.0", "", 1},
		{"a release candidate of it", "v1.13.0-rc.1", "v1.13.0", "1.13.0", 1},
		{"a tag that is not a version", "v1.12.1", "nightly", "", 1},
		{"a build that is not a release", "", "v1.13.0", "", 0},
		{"a build from a checkout", "(devel)", "v1.13.0", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := &github{status: http.StatusOK, answer: `{"tag_name": "` + tc.tag + `"}`}
			c, _ := checker(t, tc.running, g)
			got := c.Newer(t.Context())
			if (got == nil) != (tc.want == "") || (got != nil && got.Version != tc.want) {
				t.Fatalf("Newer = %+v, want version %q", got, tc.want)
			}
			if got != nil && got.URL != "https://github.com/valminhq/valmin/releases/tag/"+tc.tag {
				t.Errorf("URL = %q", got.URL)
			}
			if g.requests != tc.requests {
				t.Errorf("%d requests, want %d", g.requests, tc.requests)
			}
		})
	}
}

func TestNewerAsksOnceADay(t *testing.T) {
	t.Parallel()
	g := &github{status: http.StatusOK, answer: `{"tag_name": "v1.13.0"}`}
	c, now := checker(t, "v1.12.1", g)
	// A page closed before the answer still leaves one for the next reader.
	closed, cancel := context.WithCancel(t.Context())
	cancel()
	for _, step := range []struct {
		after    time.Duration
		ctx      context.Context
		requests int
	}{{0, closed, 1}, {23 * time.Hour, t.Context(), 1}, {time.Hour, t.Context(), 2}} {
		*now = now.Add(step.after)
		if got := c.Newer(step.ctx); got == nil || got.Version != "1.13.0" {
			t.Errorf("Newer = %+v, want 1.13.0", got)
		}
		if g.requests != step.requests {
			t.Errorf("%d requests, want %d", g.requests, step.requests)
		}
	}
}

func TestAFailedCheckKeepsTheLastAnswerAndWaits(t *testing.T) {
	t.Parallel()
	g := &github{status: http.StatusForbidden, answer: `{}`}
	c, now := checker(t, "v1.12.1", g)
	for range 2 {
		if got := c.Newer(t.Context()); got != nil {
			t.Fatalf("Newer = %+v with no answer, want nil", got)
		}
	}
	if g.requests != 1 {
		t.Fatalf("%d requests right after a failure, want 1", g.requests)
	}

	g.status, g.answer = http.StatusOK, `{"tag_name": "v1.13.0"}`
	*now = now.Add(time.Hour)
	if got := c.Newer(t.Context()); got == nil {
		t.Fatal("not asked again an hour after a failure")
	}
	for _, bad := range []github{
		{status: http.StatusBadGateway},
		{status: http.StatusOK, answer: `{"tag_name": "nightly"}`},
		{status: http.StatusOK, answer: `not json`},
	} {
		g.status, g.answer = bad.status, bad.answer
		*now = now.Add(24 * time.Hour)
		if got := c.Newer(t.Context()); got == nil || got.Version != "1.13.0" {
			t.Errorf("Newer = %+v after the answer %+v, want the release known before it", got, bad)
		}
	}
}
