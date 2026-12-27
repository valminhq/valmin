package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// Caches serves the cache inventory and its prune: GET /admin/cache lists every cached mod
// archive, game build and setup file with who uses it, and POST /admin/cache/prune removes what
// nothing uses. Both are panel.settings, which a member sees as absent.
type Caches struct {
	Authz  *authz.Authz
	Pruner *control.CachePruner
}

// cacheRoutes registers the cache inventory and prune routes.
func cacheRoutes(rt *routeTable, h *Caches) {
	rt.Handle("GET /api/v1/admin/cache", http.HandlerFunc(h.inventory))
	rt.Handle("POST /api/v1/admin/cache/prune", http.HandlerFunc(h.prune))
}

// cacheInventoryView is GET /admin/cache: every entry in one page, totals per kind, and the
// grace period after which an unused entry may be pruned.
type cacheInventoryView struct {
	Page[cacheEntryView]
	Summary      []cacheSummaryView `json:"summary"`
	GraceSeconds int64              `json:"grace_seconds"`
}

// cacheSummaryView totals one kind of entry.
type cacheSummaryView struct {
	Kind             string `json:"kind"`
	Count            int    `json:"count"`
	SizeBytes        int64  `json:"size_bytes"`
	ReclaimableBytes int64  `json:"reclaimable_bytes"`
}

// cacheEntryView is one cache entry. Registry is set for mod archives and their partial
// downloads; prunable_at is null while a server or saved setup uses the entry, and prunable
// reports that a prune now removes it. For a game build, GameVersion is its version once the panel has
// read it, HeldFor the servers it is kept for besides the ones running it, and Versions the saved setups
// made on it, newest first, of which only a kept one keeps it; DeletableAt is from when it can be deleted on
// its own, null while a server runs it.
type cacheEntryView struct {
	Kind             string             `json:"kind"`
	Name             string             `json:"name"`
	Registry         *string            `json:"registry"`
	SizeBytes        int64              `json:"size_bytes"`
	ReclaimableBytes int64              `json:"reclaimable_bytes"`
	InUse            bool               `json:"in_use"`
	Prunable         bool               `json:"prunable"`
	Servers          []cacheServerView  `json:"servers"`
	Setups           int                `json:"setups"`
	PrunableAt       *time.Time         `json:"prunable_at"`
	GameVersion      *string            `json:"game_version"`
	HeldFor          []cacheServerView  `json:"held_for"`
	Versions         []cacheVersionView `json:"versions"`
	DeletableAt      *time.Time         `json:"deletable_at"`
}

// cacheVersionView names a saved setup and the server it was saved from.
type cacheVersionView struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Server cacheServerView `json:"server"`
	Kept   bool            `json:"kept"`
}

// cacheServerView names a server using an entry.
type cacheServerView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// cacheKinds orders the summary.
var cacheKinds = []control.CacheKind{
	control.CacheModArchive, control.CacheGameBuild, control.CacheSetupBlob, control.CachePartialDownload,
}

// inventory lists the caches against what servers and saved setups use.
func (h *Caches) inventory(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.PanelSettings, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	entries, err := h.Pruner.Inventory(r.Context())
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, toCacheInventoryView(entries))
}

// toCacheInventoryView renders entries and totals them per kind.
func toCacheInventoryView(entries []control.CacheEntry) cacheInventoryView {
	totals := make(map[control.CacheKind]*cacheSummaryView, len(cacheKinds))
	view := cacheInventoryView{
		Summary:      make([]cacheSummaryView, len(cacheKinds)),
		GraceSeconds: int64(control.CacheGrace / time.Second),
	}
	for i, k := range cacheKinds {
		view.Summary[i].Kind = string(k)
		totals[k] = &view.Summary[i]
	}
	items := make([]cacheEntryView, 0, len(entries))
	for i := range entries {
		e := &entries[i]
		item := cacheEntryView{
			Kind: string(e.Kind), Name: e.Name, SizeBytes: e.SizeBytes,
			ReclaimableBytes: e.ReclaimableBytes, InUse: e.InUse(), Prunable: e.Prunable, Setups: e.Setups,
			Servers: toCacheServerViews(e.Servers), GameVersion: optional(e.GameVersion),
			HeldFor: toCacheServerViews(e.HeldFor), Versions: make([]cacheVersionView, 0, len(e.Versions)),
		}
		if e.Registry != "" {
			item.Registry = &e.Registry
		}
		if !e.PrunableAt.IsZero() {
			at := e.PrunableAt.UTC()
			item.PrunableAt = &at
		}
		if !e.DeletableAt.IsZero() {
			at := e.DeletableAt.UTC()
			item.DeletableAt = &at
		}
		for _, v := range e.Versions {
			item.Versions = append(item.Versions, cacheVersionView{
				ID: v.ID, Name: v.Name, Server: cacheServerView{ID: v.Server.ID, Name: v.Server.Name}, Kept: v.Kept,
			})
		}
		items = append(items, item)
		if t := totals[e.Kind]; t != nil {
			t.Count++
			t.SizeBytes += e.SizeBytes
			t.ReclaimableBytes += e.ReclaimableBytes
		}
	}
	view.Page = NewPage(items, nil)
	return view
}

// toCacheServerViews renders servers, never as null.
func toCacheServerViews(servers []control.CacheServer) []cacheServerView {
	views := make([]cacheServerView, 0, len(servers))
	for _, s := range servers {
		views = append(views, cacheServerView{ID: s.ID, Name: s.Name})
	}
	return views
}

// maxDeletedBuilds is how many game builds one request may delete.
const maxDeletedBuilds = 100

// cachePruneBody is the optional body of a prune: the game builds to delete instead of everything unused.
type cachePruneBody struct {
	Builds json.RawMessage `json:"builds"`
}

// builds returns the builds to delete, each once, nil when the body names none. A list that is there but null,
// empty or not of Steam build ids is an error.
func (b *cachePruneBody) builds() ([]string, error) {
	if b.Builds == nil {
		return nil, nil
	}
	var ids []string
	err := json.Unmarshal(b.Builds, &ids)
	unknown := slices.ContainsFunc(ids, func(id string) bool { return !instance.KnownBuildID(id) })
	if err != nil || unknown || len(ids) == 0 || len(ids) > maxDeletedBuilds {
		var val apierr.Validation
		val.Add("builds", apierr.FieldInvalid, "Name the Steam build ids of 1 to 100 game builds.")
		return nil, val.Err()
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// prune submits a cache prune, or the deletion of the game builds the body names. It is refused with
// job_in_progress while any job or sequence runs on a server, a setup is being saved or restored, or an
// export runs.
func (h *Caches) prune(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.PanelSettings, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	var body cachePruneBody
	if err := DecodeOptional(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	builds, err := body.builds()
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	spec := &jobs.Spec{RequestedBy: u.ID, Audit: panelAudit(r.Context(), u.ID, store.AuditOpCachePrune, nil)}
	submit := h.Pruner.Submit
	if builds != nil {
		spec.Audit = panelAudit(r.Context(), u.ID, store.AuditOpCachePrune, map[string]any{"builds": builds})
		submit = func(ctx context.Context, spec *jobs.Spec) (*store.Job, error) {
			return h.Pruner.SubmitDelete(ctx, spec, builds)
		}
	}
	job, err := submit(r.Context(), spec)
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}
