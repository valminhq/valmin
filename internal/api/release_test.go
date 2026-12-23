package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/api/middleware"
	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/release"
)

// latestRelease answers every request as GitHub would for its tag, and counts them.
type latestRelease struct {
	tag      string
	requests int
}

func (l *latestRelease) RoundTrip(*http.Request) (*http.Response, error) {
	l.requests++
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(`{"tag_name": "` + l.tag + `"}`)),
	}, nil
}

func TestReleaseNamesANewerVersionToAdministrators(t *testing.T) {
	t.Parallel()
	rt, _, _, admin, member := lifecycleWorld(t)
	github := &latestRelease{tag: "v1.13.0"}
	h := &Releases{
		Authz:   rt.instances.Authz,
		Checker: release.New(&http.Client{Transport: github}, "v1.12.1"),
	}
	get := func(asAdmin bool) *httptest.ResponseRecorder {
		u := member
		if asAdmin {
			u = admin
		}
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/release", http.NoBody)
		h.read(rec, r.WithContext(middleware.WithUser(r.Context(), u)))
		return rec
	}

	if rec := get(false); rec.Code != http.StatusNotFound || github.requests != 0 {
		t.Errorf("member: status = %d with %d requests to GitHub, want 404 with none", rec.Code, github.requests)
	}
	rec := get(true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var view releaseView
	decodeInto(t, rec, &view)
	want := newerRelease{Version: "1.13.0", URL: "https://github.com/valminhq/valmin/releases/tag/v1.13.0"}
	if view.Newer == nil || *view.Newer != want {
		t.Errorf("newer = %+v, want %+v", view.Newer, want)
	}
	if view.Running == "" {
		t.Error("the running version is not named")
	}
}

// TestReleaseCheckCanBeTurnedOff asserts the setting stops the request to GitHub.
func TestReleaseCheckCanBeTurnedOff(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		cfg := config.Defaults()
		cfg.Server.ReleaseCheck = on
		github := &latestRelease{tag: "v1.13.0"}
		newer := releaseChecker(&cfg, &http.Client{Transport: github}, "v1.12.1").Newer(t.Context())
		if (newer != nil) != on || (github.requests > 0) != on {
			t.Errorf("release_check %v: newer = %v after %d requests", on, newer, github.requests)
		}
	}
}
