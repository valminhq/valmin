package api

import (
	"net/http"
	"strings"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/release"
	"github.com/valminhq/valmin/internal/version"
)

// Releases answers whether a newer Valmin has been published.
type Releases struct {
	Authz   *authz.Authz
	Checker *release.Checker
}

// releaseRoutes registers the version check.
func releaseRoutes(rt *routeTable, h *Releases) {
	rt.Handle("GET /api/v1/release", http.HandlerFunc(h.read))
}

// newerRelease is a published release newer than the running one.
type newerRelease struct {
	Version string `json:"version"`
	URL     string `json:"url"`
}

// releaseView is GET /release.
type releaseView struct {
	// Running is this build's version, without the leading v of its tag.
	Running string `json:"running"`
	// Newer is null when there is no newer release, and when that is not known.
	Newer *newerRelease `json:"newer"`
}

// read handles GET /release, gated on panel.settings: only an administrator can upgrade.
func (h *Releases) read(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.PanelSettings, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	view := releaseView{Running: strings.TrimPrefix(version.Current().Version, "v")}
	if newer := h.Checker.Newer(r.Context()); newer != nil {
		view.Newer = &newerRelease{Version: newer.Version, URL: newer.URL}
	}
	JSON(w, r, http.StatusOK, view)
}
