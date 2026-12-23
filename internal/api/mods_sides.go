package api

import (
	"fmt"
	"net/http"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/store"
)

// modLabel is one installed mod and the label it gets, or got.
type modLabel struct {
	FullName string `json:"full_name"`
	Side     string `json:"side"`
}

// labelModsRequest is POST /instances/{id}/mods/sides' body: the labels the user accepted.
type labelModsRequest struct {
	Sides []modLabel `json:"sides"`
}

// labelModsView is what labelling several mods did beyond the labels asked for.
type labelModsView struct {
	// Raised is every other mod whose label changed, and every named one that ended with a stronger
	// label than asked for, because a labelled mod needs it.
	Raised []modLabel `json:"raised"`
	// Skipped names the mods whose label was not applied: they have one already, or are no longer
	// installed.
	Skipped []string `json:"skipped"`
}

// labels reads the request as a map of full names to labels, refusing an empty list, a mod named
// twice and a label that is not one.
func (b *labelModsRequest) labels() (map[string]string, error) {
	var val apierr.Validation
	if len(b.Sides) == 0 {
		val.Add("sides", apierr.FieldRequired, "Name at least one mod and its label.")
	}
	out := make(map[string]string, len(b.Sides))
	for i, l := range b.Sides {
		if !sides[l.Side] || l.Side == store.SideUnknown {
			val.Add(fmt.Sprintf("sides[%d].side", i), apierr.FieldInvalid,
				"side is one of server_only, client_required, client_optional.")
		}
		if _, twice := out[l.FullName]; twice {
			val.Add(fmt.Sprintf("sides[%d].full_name", i), apierr.FieldInvalid, l.FullName+" is named twice.")
		}
		out[l.FullName] = l.Side
	}
	return out, val.Err()
}

// labelMods is POST /instances/{id}/mods/sides: labels several unlabelled mods at once, each label
// reaching the mod's dependencies as in patchMod. A mod that already has a label keeps it unless
// one of the others needs a stronger one. Either every label is written or none is.
func (m *Mods) labelMods(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !m.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !m.Authz.Can(r.Context(), u, authz.ModsManage, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	if !m.mustLoadTaggableInstance(w, r, id) {
		return
	}
	var body labelModsRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	labels, err := body.labels()
	if err != nil {
		apierr.Write(w, r, err)
		return
	}

	installed, err := m.DB.InstanceMods(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	changes, skipped, err := m.plan.SideChanges(r.Context(), installed, labels)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	written, err := m.DB.ChangeInstanceModSides(r.Context(), id, changes)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if !written {
		apierr.Write(w, r, apierr.New(errcode.ModConflict).
			With("reason", "The mods or their labels changed meanwhile, so nothing was labelled. Try again."))
		return
	}
	for _, name := range skipped {
		delete(labels, name)
	}
	view := labelModsView{Raised: []modLabel{}, Skipped: append([]string{}, skipped...)}
	for _, c := range changes {
		if labels[c.FullName] != c.To {
			view.Raised = append(view.Raised, modLabel{FullName: c.FullName, Side: c.To})
		}
	}
	JSON(w, r, http.StatusOK, view)
}
