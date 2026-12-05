package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/api/middleware"
	"github.com/valminhq/valmin/internal/auth"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/store"
)

// Users serves the admin-only user-management API ("Admin-only API — no
// UI"). users.manage is on 09 §3.3's never-grantable list, so Can is checked with an empty
// instanceID — a global action — on every route here.
type Users struct {
	DB       *store.DB
	Sessions *auth.Sessions
	Authz    *authz.Authz
}

// auditTargetUser is the audit detail key naming the account an action was applied to.
const auditTargetUser = "target_user_id"

func userAuditDetail(value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode user audit detail: %w", err)
	}
	return string(b), nil
}

// writeMutationError classifies the store sentinels the user-administration writes raise.
// The owner refusal is 403 rather than 404: the account is visible to the caller, so
// ADR-038's "invisible resources are absent" does not apply to it.
func (u *Users) writeMutationError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrUserNotFound):
		apierr.Write(w, r, apierr.New(errcode.NotFound))
	case errors.Is(err, store.ErrOwnerProtected):
		apierr.Write(w, r, apierr.New(errcode.Forbidden).Wrap(err))
	default:
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
	}
}

func userRoutes(rt *routeTable, u *Users) {
	rt.Handle("GET /api/v1/users", http.HandlerFunc(u.list))
	rt.Handle("POST /api/v1/users", http.HandlerFunc(u.create))
	rt.Handle("PATCH /api/v1/users/{id}", http.HandlerFunc(u.update))
	rt.Handle("DELETE /api/v1/users/{id}", http.HandlerFunc(u.delete))
	rt.Handle("POST /api/v1/users/{id}/password/reset", http.HandlerFunc(u.resetPassword))
	rt.Handle("PATCH /api/v1/me", http.HandlerFunc(u.updateSelf))
}

func (u *Users) list(w http.ResponseWriter, r *http.Request) {
	caller := middleware.UserFrom(r.Context())
	if !u.Authz.Can(r.Context(), caller, authz.UsersManage, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	users, err := u.DB.ListUsers(r.Context())
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, NewPage(users, nil))
}

type createUserRequest struct {
	Username string     `json:"username"`
	Password string     `json:"password"`
	Role     store.Role `json:"role"`
}

// create is 04 §3's `POST /users {username, password, role}` — the admin supplies the
// password directly, per that endpoint's own listed body; 09 §5's "generated password" is
// the create-wizard's UX choice (prefill a generated value into this same field), not a
// second API shape.
func (u *Users) create(w http.ResponseWriter, r *http.Request) {
	caller := middleware.UserFrom(r.Context())
	if !u.Authz.Can(r.Context(), caller, authz.UsersManage, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}

	var body createUserRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	if err := validateCredentials(body.Username, body.Password); err != nil {
		apierr.Write(w, r, err)
		return
	}
	var v apierr.Validation
	if body.Role != store.RoleAdmin && body.Role != store.RoleMember {
		v.Add("role", apierr.FieldInvalid, "role must be admin or member.")
	}
	if err := v.Err(); err != nil {
		apierr.Write(w, r, err)
		return
	}

	params, err := auth.LoadArgon2Params(r.Context(), u.DB)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	hash, err := auth.HashPassword(body.Password, params)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}

	id := store.NewID()
	now := time.Now()
	detail, err := userAuditDetail(map[string]any{auditTargetUser: id, "username": body.Username, "role": body.Role})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if err := u.DB.CreateUserAudited(r.Context(), id, body.Username, hash, body.Role, now, &store.AuditEntry{
		UserID: caller.ID,
		Action: store.AuditUsersCreate,
		Detail: detail,
		IP:     middleware.ClientIPFrom(r.Context()).String(),
	}); err != nil {
		if errors.Is(err, store.ErrUsernameTaken) {
			apierr.Write(w, r, apierr.New(errcode.NameTaken).With("field", "username"))
			return
		}
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusCreated, store.User{
		ID: id, Username: body.Username, Role: body.Role, CreatedAt: now, PasswordChangeRequired: true,
	})
}

type updateSelfRequest struct {
	Timezone  *string `json:"timezone"`
	HourCycle *string `json:"hour_cycle"`
	DateOrder *string `json:"date_order"`
}

// updateSelf is PATCH /me: the caller changes their own preferences, so it takes no user id and
// needs no capability. timezone is an IANA zone, hour_cycle "h12" or "h23", date_order "mdy",
// "dmy" or "ymd"; "" in any of them follows the browser.
func (u *Users) updateSelf(w http.ResponseWriter, r *http.Request) {
	caller := middleware.UserFrom(r.Context())
	if caller == nil {
		apierr.Write(w, r, apierr.New(errcode.Unauthenticated))
		return
	}
	var body updateSelfRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	var v apierr.Validation
	if z := body.Timezone; z != nil && *z != "" && !validScheduleTimezone(*z) {
		v.Add("timezone", apierr.FieldInvalid, fmt.Sprintf("%q is not a time zone the panel knows.", *z))
	}
	if c := body.HourCycle; c != nil && !slices.Contains([]string{"", "h12", "h23"}, *c) {
		v.Add("hour_cycle", apierr.FieldNotAnOption, "Use h12, h23, or an empty string.")
	}
	if o := body.DateOrder; o != nil && !slices.Contains([]string{"", "mdy", "dmy", "ymd"}, *o) {
		v.Add("date_order", apierr.FieldNotAnOption, "Use mdy, dmy, ymd, or an empty string.")
	}
	if err := v.Err(); err != nil {
		apierr.Write(w, r, err)
		return
	}
	prefs := store.UserPreferences{Timezone: body.Timezone, HourCycle: body.HourCycle, DateOrder: body.DateOrder}
	if err := u.DB.SetUserPreferences(r.Context(), caller.ID, prefs); err != nil {
		u.writeMutationError(w, r, err)
		return
	}
	current, err := u.DB.UserByID(r.Context(), caller.ID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if current == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	JSON(w, r, http.StatusOK, current)
}

type updateUserRequest struct {
	Role     *store.Role `json:"role"`
	Disabled *bool       `json:"disabled"`
}

// update is PATCH /users/{id}: absent means unchanged (11 §1.1), so both fields are read
// from the current row before the one unambiguous write the store layer offers.
func (u *Users) update(w http.ResponseWriter, r *http.Request) {
	caller := middleware.UserFrom(r.Context())
	if !u.Authz.Can(r.Context(), caller, authz.UsersManage, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	id := r.PathValue("id")

	var body updateUserRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	if body.Role != nil && *body.Role != store.RoleAdmin && *body.Role != store.RoleMember {
		var v apierr.Validation
		v.Add("role", apierr.FieldInvalid, "role must be admin or member.")
		apierr.Write(w, r, v.Err())
		return
	}

	current, err := u.DB.UserByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if current == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}

	role, disabled := current.Role, current.Disabled
	if body.Role != nil {
		role = *body.Role
	}
	if body.Disabled != nil {
		disabled = *body.Disabled
	}

	revokeSessions := disabled || role != current.Role
	detail, err := userAuditDetail(map[string]any{
		auditTargetUser: id, "username": current.Username, "role": role, "disabled": disabled,
	})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if err := u.DB.UpdateUserAudited(r.Context(), id, role, disabled, revokeSessions, &store.AuditEntry{
		UserID: caller.ID,
		Action: store.AuditUsersUpdate,
		Detail: detail,
		IP:     middleware.ClientIPFrom(r.Context()).String(),
	}); err != nil {
		u.writeMutationError(w, r, err)
		return
	}
	if revokeSessions {
		u.Sessions.AnnounceUserRevoked(id)
	}

	JSON(w, r, http.StatusOK, store.User{
		ID: id, Username: current.Username, Role: role, Disabled: disabled,
		Owner:     current.Owner,
		CreatedAt: current.CreatedAt, LastLoginAt: current.LastLoginAt,
		PasswordChangeRequired: current.PasswordChangeRequired,
	})
}

func (u *Users) delete(w http.ResponseWriter, r *http.Request) {
	caller := middleware.UserFrom(r.Context())
	if !u.Authz.Can(r.Context(), caller, authz.UsersManage, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	id := r.PathValue("id")

	current, err := u.DB.UserByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if current == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	detail, err := userAuditDetail(map[string]any{auditTargetUser: id, "username": current.Username})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if err := u.DB.DeleteUserAudited(r.Context(), id, &store.AuditEntry{
		UserID: caller.ID,
		Action: store.AuditUsersDelete,
		Detail: detail,
		IP:     middleware.ClientIPFrom(r.Context()).String(),
	}); err != nil {
		u.writeMutationError(w, r, err)
		return
	}
	u.Sessions.AnnounceUserRevoked(id)
	w.WriteHeader(http.StatusNoContent)
}

type resetPasswordResponse struct {
	Password string `json:"password"`
}

// resetPassword is 09 §5's admin-issued reset: no SMTP anywhere, so the new password is
// generated here and shown once, the same "shown once" discipline as an invite token.
func (u *Users) resetPassword(w http.ResponseWriter, r *http.Request) {
	caller := middleware.UserFrom(r.Context())
	if !u.Authz.Can(r.Context(), caller, authz.UsersManage, "") {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	id := r.PathValue("id")

	target, err := u.DB.UserByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if target == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	detail, err := userAuditDetail(map[string]string{auditTargetUser: id, "username": target.Username})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	password := auth.RandomPassword()
	if err := u.Sessions.SetPassword(r.Context(), id, password, &store.AuditEntry{
		UserID: caller.ID, Action: store.AuditUsersPasswordReset, Detail: detail,
		IP: middleware.ClientIPFrom(r.Context()).String(),
	}); err != nil {
		u.writeMutationError(w, r, err)
		return
	}
	JSON(w, r, http.StatusOK, resetPasswordResponse{Password: password})
}
