package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/history"
	"github.com/valminhq/valmin/internal/store"
)

// playerListView is the body of all three lists, in both directions. One shape, because the
// three files differ only in name and in what the game does with them (03 §4).
type playerListView struct {
	IDs []string `json:"ids"`
}

// listRoutes wires the admin, ban and permit lists. All three files are equally editable, a
// ban list nobody can write not being a ban list, even though the API sketch draws only
// `PUT .../admins`.
func (h *Instances) listRoutes(rt *routeTable) {
	for path, l := range map[string]struct {
		list   instance.PlayerList
		action store.AuditAction
	}{
		"admins":    {instance.AdminList, store.AuditInstancesPlayersAdminlistWrite},
		"bans":      {instance.BannedList, store.AuditInstancesPlayersBannedlistWrite},
		"permitted": {instance.PermittedList, store.AuditInstancesPlayersPermittedlistWrite},
	} {
		rt.Handle("GET /api/v1/instances/{id}/"+path, h.readPlayerList(l.list))
		rt.Handle("PUT /api/v1/instances/{id}/"+path, h.writePlayerList(l.list, l.action))
	}
	rt.Handle("GET /api/v1/instances/{id}/players/history", http.HandlerFunc(h.playerHistory))
	rt.Handle("GET /api/v1/instances/{id}/players/seen", http.HandlerFunc(h.seenPlayers))
	rt.Handle("GET /api/v1/players", http.HandlerFunc(h.hostPlayers))
}

// playerNameView is one name an account was seen with. Exact names were read beside the
// platform id; the others were matched by timing and are believed once Likely is set.
type playerNameView struct {
	Name   string `json:"name"`
	Exact  bool   `json:"exact"`
	Hits   int    `json:"hits"`
	Likely bool   `json:"likely"`
}

// nameViews renders ranked names, as an empty list rather than null when there are none.
func nameViews(names []history.RankedName) []playerNameView {
	out := make([]playerNameView, 0, len(names))
	for _, n := range names {
		out = append(out, playerNameView{Name: n.Name, Exact: n.Exact, Hits: n.Hits, Likely: n.Likely})
	}
	return out
}

// hostPlayerServerView is one server an account was seen on.
type hostPlayerServerView struct {
	InstanceID   string `json:"instance_id"`
	InstanceName string `json:"instance_name"`
	Name         string `json:"name"`
	FirstSeenAt  string `json:"first_seen_at"`
	LastSeenAt   string `json:"last_seen_at"`
}

// hostPlayerView is one account across every server.
type hostPlayerView struct {
	PlatformID string                 `json:"platform_id"`
	Names      []playerNameView       `json:"names"`
	Servers    []hostPlayerServerView `json:"servers"`
	LastSeenAt string                 `json:"last_seen_at"`
}

// hostPlayers is GET /players: every account any server has seen, with the names it was seen
// with and the servers it was seen on, most recently seen first. Administrators only: the
// listing crosses servers, and a member holds no action outside one.
func (h *Instances) hostPlayers(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.PlayersManage, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	identities, err := h.DB.ListAllPlayerIdentities(r.Context())
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	names, err := h.DB.ListAllPlayerNames(r.Context())
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	ranked := history.Rank(names)

	items := []hostPlayerView{}
	at := map[string]int{}
	for k := range identities {
		row := &identities[k]
		i, seen := at[row.PlatformID]
		if !seen {
			i = len(items)
			at[row.PlatformID] = i
			items = append(items, hostPlayerView{
				PlatformID: row.PlatformID, Names: nameViews(ranked[row.PlatformID]),
				Servers: []hostPlayerServerView{}, LastSeenAt: store.FormatTime(row.LastSeenAt),
			})
		}
		items[i].Servers = append(items[i].Servers, hostPlayerServerView{
			InstanceID: row.InstanceID, InstanceName: row.InstanceName, Name: row.Name,
			FirstSeenAt: store.FormatTime(row.FirstSeenAt), LastSeenAt: store.FormatTime(row.LastSeenAt),
		})
	}
	// The rows arrive newest first, so each account's first row set its last_seen_at.
	JSON(w, r, http.StatusOK, NewPage(items, nil))
}

// seenPlayerView is one account the server named in its log. The id is printed exactly as the
// server printed it, because that is the form the three files take (03 §4, Q30).
type seenPlayerView struct {
	PlatformID  string `json:"platform_id"`
	Name        string `json:"name"`
	FirstSeenAt string `json:"first_seen_at"`
	LastSeenAt  string `json:"last_seen_at"`
	// Names is every name the account was seen with, the ones to believe first.
	Names []playerNameView `json:"names"`
	// WrongPasswordAt is when the server refused this account's latest connection attempt for a
	// wrong password, and null when that attempt was not refused for one.
	WrongPasswordAt *string `json:"wrong_password_at"`
}

// seenPlayers is GET /instances/{id}/players/seen: the accounts this instance's log has
// named, most recent first, so an admin or ban list can be filled from what the server saw
// instead of from an id copied out of a console (ADR-176).
//
// Gated on players.manage like the three lists it feeds. The same names and platform ids also
// appear in the console, so anyone with console.read can read them there; this route only
// gathers them.
func (h *Instances) seenPlayers(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.PlayersManage, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	rows, err := h.DB.ListPlayerIdentities(r.Context(), inst.ID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	names, err := h.DB.ListPlayerNames(r.Context(), inst.ID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	ranked := history.Rank(names)
	items := make([]seenPlayerView, 0, len(rows))
	for _, row := range rows {
		view := seenPlayerView{
			PlatformID:  row.PlatformID,
			Name:        row.Name,
			FirstSeenAt: store.FormatTime(row.FirstSeenAt),
			LastSeenAt:  store.FormatTime(row.LastSeenAt),
			Names:       nameViews(ranked[row.PlatformID]),
		}
		// An attempt after the refusal moved last_seen_at past it, so that refusal is history.
		if at := row.WrongPasswordAt; at != nil && !at.Before(row.LastSeenAt) {
			refused := store.FormatTime(*at)
			view.WrongPasswordAt = &refused
		}
		items = append(items, view)
	}
	// One row per account, so there is nothing to page through (04 §3).
	JSON(w, r, http.StatusOK, NewPage(items, nil))
}

// listETag is 11 §1.1's ETag: the SHA-256 of the bytes on disk. An absent file and an empty
// file hash the same, which is correct — the game treats them identically, so a client that
// GETs a list before one exists can still PUT against the answer it was given.
func listETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// readPlayerList is GET /instances/{id}/{admins,bans,permitted}. Gated on players.manage even
// though it only reads: `viewer` has no players-shaped action (09 §3.1) and the never-grantable
// rule forbids inventing one here (09 §3.3), so read and write share the operator capability.
func (h *Instances) readPlayerList(list instance.PlayerList) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := caller(w, r)
		if !ok {
			return
		}
		// Inline, both of them, in each closure: the authorization has to be visible at the
		// route (ADR-037). These four lines used to live in a shared helper, where the
		// call-site guard could not see them and did not check these two routes at all.
		id := r.PathValue("id")
		if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
			apierr.Write(w, r, apierr.New(errcode.NotFound))
			return
		}
		if !h.Authz.Can(r.Context(), u, authz.PlayersManage, id) {
			apierr.Write(w, r, apierr.New(errcode.Forbidden))
			return
		}
		inst, ok := h.mustLoadInstance(w, r, id)
		if !ok {
			return
		}
		data, err := instance.ReadWorldFile(inst.DataDir, string(list))
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
		w.Header().Set("ETag", listETag(data))
		JSON(w, r, http.StatusOK, playerListView{IDs: instance.ParsePlayerList(data)})
	}
}

// writePlayerList is PUT /instances/{id}/{admins,bans,permitted}, a full replacement since the
// caller holds the whole document, audited as action. If-Match is required: two co-admins editing this
// file from two browsers is 01 §2's primary user, not a hypothetical.
func (h *Instances) writePlayerList(list instance.PlayerList, action store.AuditAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := caller(w, r)
		if !ok {
			return
		}
		// Inline, both of them, in each closure: the authorization has to be visible at the
		// route (ADR-037). These four lines used to live in a shared helper, where the
		// call-site guard could not see them and did not check these two routes at all.
		id := r.PathValue("id")
		if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
			apierr.Write(w, r, apierr.New(errcode.NotFound))
			return
		}
		if !h.Authz.Can(r.Context(), u, authz.PlayersManage, id) {
			apierr.Write(w, r, apierr.New(errcode.Forbidden))
			return
		}
		inst, ok := h.mustLoadInstance(w, r, id)
		if !ok {
			return
		}

		var body playerListView
		if err := Decode(r, &body); err != nil {
			apierr.Write(w, r, err)
			return
		}
		clean, violations := instance.NormalisePlayerIDs(body.IDs)
		if err := playerIDValidation(violations).Err(); err != nil {
			apierr.Write(w, r, err)
			return
		}

		current, err := instance.ReadWorldFile(inst.DataDir, string(list))
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
		if !h.matchesCurrent(w, r, current) {
			return
		}

		// The comments the file already had go back into it. The game ships all three
		// files with a header line (measured against build 21981559), so a rewrite that
		// dropped them would erase it on the operator's first save.
		next := instance.FormatPlayerList(instance.PlayerListComments(current), clean)
		if err := instance.WriteWorldFile(inst.DataDir, string(list), next); err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
		if err := h.DB.WriteAuditLog(r.Context(), &store.AuditEntry{
			UserID: u.ID, InstanceID: inst.ID, Action: action,
			Detail: store.AuditDetail(map[string]int{"entries": len(clean)}), IP: clientIP(r.Context()),
		}); err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}

		// The ETag of what was just written, so a client can save twice without re-reading.
		w.Header().Set("ETag", listETag(next))
		JSON(w, r, http.StatusOK, playerListView{IDs: clean})
	}
}

// matchesCurrent enforces 11 §1.1's precondition. A missing If-Match is a client that never
// implemented the check (400, naming the header); a mismatch is a real concurrent edit
// (412 stale_write).
func (h *Instances) matchesCurrent(w http.ResponseWriter, r *http.Request, current []byte) bool {
	match := r.Header.Get("If-Match")
	if match == "" {
		apierr.Write(w, r, apierr.New(errcode.InvalidParameter).With("parameter", "If-Match"))
		return false
	}
	if match != listETag(current) {
		apierr.Write(w, r, apierr.New(errcode.StaleWrite))
		return false
	}
	return true
}

// playerIDValidation turns instance's rule violations into 11 §2.4's field errors, one per bad
// row, addressed by index so the UI can highlight the line the user typed.
func playerIDValidation(violations []instance.PlayerIDViolation) *apierr.Validation {
	val := &apierr.Validation{}
	for _, v := range violations {
		field := fmt.Sprintf("ids.%d", v.Index)
		switch v.Rule {
		case instance.RuleIDHasWhitespace:
			val.Add(field, apierr.FieldInvalid,
				"An entry cannot contain spaces: the file is one id per line, and the game reads the whole line.")
		case instance.RuleIDNotPrintable:
			val.Add(field, apierr.FieldInvalid, "An entry cannot contain control characters.")
		case instance.RuleIDLooksCommented:
			val.Add(field, apierr.FieldInvalid,
				"This is a comment, not a player id. Comments already in the file are kept automatically.")
		}
	}
	return val
}
