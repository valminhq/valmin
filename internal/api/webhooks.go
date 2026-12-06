package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/api/middleware"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/notify"
	deliveryjob "github.com/valminhq/valmin/internal/notify/delivery"
	"github.com/valminhq/valmin/internal/ratelimit"
	"github.com/valminhq/valmin/internal/store"
)

// maxWebhookName bounds the operator's label for a destination.
const maxWebhookName = 60

// Webhooks serves the webhook endpoints in two scopes. The admin routes manage the shared
// webhooks on panel.settings: a webhook is a request the panel makes on the caller's behalf, so
// that is never grantable. A server's routes manage the server's own webhooks on
// notifications.manage and list the shared ones beside them.
type Webhooks struct {
	DB     *store.DB
	Authz  *authz.Authz
	Engine *jobs.Engine
	Keeper *crypto.Keeper
	Sender *notify.Sender

	dispatcher *deliveryjob.Dispatcher
	// testSends bounds each user's test messages, shared with the alert rule tests, so a test
	// button cannot flood a channel other people read.
	testSends *ratelimit.Limiter
}

// allowTestSend reports whether u may send another test message, writing the refusal when not.
func allowTestSend(w http.ResponseWriter, r *http.Request, l *ratelimit.Limiter, u *store.User) bool {
	if ok, retry := l.Allow(u.ID); !ok {
		middleware.RefuseRateLimited(w, r, retry)
		return false
	}
	return true
}

func webhookRoutes(rt *routeTable, h *Webhooks) {
	for _, base := range []string{"/api/v1/admin/webhooks", "/api/v1/instances/{id}/webhooks"} {
		rt.Handle("GET "+base, http.HandlerFunc(h.list))
		rt.Handle("POST "+base, http.HandlerFunc(h.create))
		rt.Handle("PATCH "+base+"/{wid}", http.HandlerFunc(h.update))
		rt.Handle("DELETE "+base+"/{wid}", http.HandlerFunc(h.delete))
		rt.Handle("POST "+base+"/{wid}/test", http.HandlerFunc(h.test))
		rt.Handle("GET "+base+"/deliveries", http.HandlerFunc(h.deliveries))
	}
}

// notifyScope is what a webhook or alert rule request acts for: the panel on the admin routes,
// or one server on its own routes.
type notifyScope struct {
	az   *authz.Authz
	db   *store.DB
	user *store.User
	// instanceID and instanceName are the server, empty on the admin routes.
	instanceID   string
	instanceName string
}

// notifyCaller is the caller and the scope the route names, before any authorization.
func notifyCaller(w http.ResponseWriter, r *http.Request, az *authz.Authz, db *store.DB) (notifyScope, bool) {
	u, ok := caller(w, r)
	if !ok {
		return notifyScope{}, false
	}
	return notifyScope{az: az, db: db, user: u, instanceID: r.PathValue("id")}, true
}

// admit finishes authorizing a request whose Can for the scope's action came out allowed,
// answering the request itself and returning false when it may not go on.
func (s *notifyScope) admit(w http.ResponseWriter, r *http.Request, allowed bool) bool {
	if !allowed {
		s.refuse(w, r)
		return false
	}
	return s.load(w, r)
}

// action is what acting in the scope takes: panel.settings on the admin routes, and
// notifications.manage on the server on a server's.
func (s notifyScope) action() authz.Action {
	if s.instanceID == "" {
		return authz.PanelSettings
	}
	return authz.NotificationsManage
}

// refuse answers a caller who lacks the scope's action: 404 on the admin routes and for a server
// the caller cannot see, as if neither existed, and 403 for a server they can.
func (s notifyScope) refuse(w http.ResponseWriter, r *http.Request) {
	if s.instanceID != "" && s.az.Can(r.Context(), s.user, authz.InstanceView, s.instanceID) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	apierr.Write(w, r, apierr.New(errcode.NotFound))
}

// load reads the server a server's route names, answering 404 itself when there is none.
func (s *notifyScope) load(w http.ResponseWriter, r *http.Request) bool {
	if s.instanceID == "" {
		return true
	}
	inst, err := s.db.InstanceByID(r.Context(), s.instanceID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	if inst == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return false
	}
	s.instanceName = inst.Name
	return true
}

// sees reports whether a webhook or rule belonging to owner, nil when shared or panel-wide, is
// listed in the scope: everything on the admin routes, the shared and the server's own on a
// server's.
func (s notifyScope) sees(owner *string) bool {
	return s.instanceID == "" || owner == nil || *owner == s.instanceID
}

// owns reports whether a webhook or rule belonging to owner may be changed in the scope:
// anything on the admin routes, only the server's own on a server's.
func (s notifyScope) owns(owner *string) bool {
	return s.instanceID == "" || (owner != nil && *owner == s.instanceID)
}

// owner is what a webhook or rule created in the scope belongs to: the server, or nil.
func (s notifyScope) owner() *string {
	if s.instanceID == "" {
		return nil
	}
	return &s.instanceID
}

// audit records op on the channel or rule that idField and id name: as panel.settings for the
// shared ones, as notifications.manage for one server's. The change has already committed, so a
// failure is logged rather than returned: refusing the response would not undo it.
func (s notifyScope) audit(r *http.Request, op store.AuditOperation, idField, id string) {
	action := store.AuditNotificationsManage
	if s.instanceID == "" {
		action = store.AuditPanelSettings
	}
	if err := s.db.WriteAuditLog(r.Context(), &store.AuditEntry{
		UserID: s.user.ID, InstanceID: s.instanceID, Action: action,
		Detail: store.AuditDetail(map[string]any{"operation": op, idField: id}), IP: clientIP(r.Context()),
	}); err != nil {
		slog.ErrorContext(r.Context(), "audit notification change",
			slog.String("operation", op.String()), slog.Any("error", err))
	}
}

// webhookView is what a destination looks like from outside. There is no url field, in any
// response, under any role: the URL is the whole authentication for posting to that channel,
// and a value that never leaves the panel cannot be read out of a screenshot or a bug report
// (11 §9). instance_id is the server the webhook belongs to, null when it is shared.
// channel_id is the Discord channel it posts in: chosen for a bot destination, read from Discord
// for a webhook, null while unknown.
type webhookView struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Transport  string    `json:"transport"`
	ChannelID  *string   `json:"channel_id"`
	Enabled    bool      `json:"enabled"`
	InstanceID *string   `json:"instance_id"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func toWebhookView(w *store.Webhook) webhookView {
	return webhookView{
		ID: w.ID, Name: w.Name, Kind: w.Kind, Transport: w.Transport, ChannelID: w.ChannelID,
		Enabled: w.Enabled, InstanceID: w.InstanceID,
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt,
	}
}

// deliveryView is one destination's copy of one event, with what happened to it. last_error
// is the sanitized transport failure, so it never carries the URL it failed to reach.
type deliveryView struct {
	ID         string    `json:"id"`
	WebhookID  string    `json:"webhook_id"`
	EventID    string    `json:"event_id"`
	EventKind  string    `json:"event_kind"`
	InstanceID *string   `json:"instance_id"`
	RuleID     *string   `json:"rule_id"`
	Status     string    `json:"status"`
	Attempts   int       `json:"attempts"`
	LastError  *string   `json:"last_error"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// list answers the webhooks the scope sees.
func (h *Webhooks) list(w http.ResponseWriter, r *http.Request) {
	s, ok := notifyCaller(w, r, h.Authz, h.DB)
	if !ok || !s.admit(w, r, h.Authz.Can(r.Context(), s.user, s.action(), s.instanceID)) {
		return
	}
	rows, err := h.DB.ListWebhooks(r.Context())
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	writeSeen(w, r, s, rows, func(row *store.Webhook) *string { return row.InstanceID }, toWebhookView)
}

// writeSeen answers with the rows the scope sees, as views. owner is the server a row belongs
// to, nil when it is shared or panel-wide.
func writeSeen[R, V any](
	w http.ResponseWriter, r *http.Request, s notifyScope, rows []R, owner func(*R) *string, view func(*R) V,
) {
	views := make([]V, 0, len(rows))
	for i := range rows {
		if s.sees(owner(&rows[i])) {
			views = append(views, view(&rows[i]))
		}
	}
	JSON(w, r, http.StatusOK, NewPage(views, nil))
}

// webhookRequest is the body of a create or update. A bot destination names a ChannelID and no
// URL. CatchAll is accepted and ignored, so a client that still sends it is not refused: what a
// webhook receives is decided by the rules naming it.
type webhookRequest struct {
	Name      *string `json:"name"`
	Kind      *string `json:"kind"`
	Transport *string `json:"transport"`
	URL       *string `json:"url"`
	ChannelID *string `json:"channel_id"`
	Enabled   *bool   `json:"enabled"`
	CatchAll  *bool   `json:"catch_all"`
}

// create adds a webhook belonging to the scope: a shared one on the admin routes, the server's
// own on a server's.
func (h *Webhooks) create(w http.ResponseWriter, r *http.Request) {
	s, ok := notifyCaller(w, r, h.Authz, h.DB)
	if !ok || !s.admit(w, r, h.Authz.Can(r.Context(), s.user, s.action(), s.instanceID)) {
		return
	}
	var body webhookRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	var v apierr.Validation
	row := &store.Webhook{
		ID: store.NewID(), Name: deref(body.Name), Kind: deref(body.Kind),
		Transport: cmp.Or(deref(body.Transport), store.TransportWebhook), ChannelID: body.ChannelID,
		Enabled: body.Enabled == nil || *body.Enabled, InstanceID: s.owner(), CreatedBy: &s.user.ID,
	}
	validateWebhookName(&v, row.Name)
	if !slices.Contains(notify.DestinationKinds, row.Kind) {
		v.Add("kind", apierr.FieldNotAnOption, "kind must be discord or generic.")
	}
	if err := h.validateTransport(r.Context(), &v, s, &body, row.Transport); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if err := v.Err(); err != nil {
		apierr.Write(w, r, err)
		return
	}
	if row.Transport == store.TransportWebhook {
		sealed, ok := h.sealURL(w, r, row.ID, *body.URL)
		if !ok {
			return
		}
		row.URL = sealed
	}
	if err := h.DB.CreateWebhook(r.Context(), row); err != nil {
		writeWebhookSaveError(w, r, err)
		return
	}
	s.audit(r, store.AuditOpWebhookCreate, "webhook_id", row.ID)
	h.respond(w, r, http.StatusCreated, row.ID)
}

// validateTransport checks the fields a new destination reached by transport needs.
func (h *Webhooks) validateTransport(
	ctx context.Context, v *apierr.Validation, s notifyScope, body *webhookRequest, transport string,
) error {
	switch transport {
	case store.TransportBot:
		return h.validateNewBot(ctx, v, s, body)
	case store.TransportWebhook:
		refuseChannelID(v, body.ChannelID)
		if body.URL == nil || *body.URL == "" {
			v.Add("url", apierr.FieldRequired, "A destination URL is required.")
		}
	default:
		v.Add("transport", apierr.FieldNotAnOption, "transport must be webhook or bot.")
	}
	return nil
}

// validateNewBot checks a new bot destination: a Discord one, shared, naming a channel the bot
// does not post in yet and no URL, on a panel whose bot has a token.
func (h *Webhooks) validateNewBot(
	ctx context.Context, v *apierr.Validation, s notifyScope, body *webhookRequest,
) error {
	if deref(body.Kind) != notify.KindDiscord {
		v.Add("kind", apierr.FieldInvalid, "The Discord bot posts only Discord messages.")
	}
	if s.instanceID != "" {
		v.Add("transport", apierr.FieldInvalid,
			"Bot channels are shared. Add one under Administration › Notifications.")
		return nil
	}
	if body.URL != nil {
		v.Add("url", apierr.FieldInvalid, "A bot channel has no URL. Give its channel ID instead.")
	}
	bot, err := h.DB.DiscordBot(ctx)
	if err != nil {
		return fmt.Errorf("read discord bot settings: %w", err)
	}
	if bot == nil || bot.Token == "" {
		v.Add("transport", apierr.FieldInvalid, "Set up the Discord bot first, under Administration › Discord bot.")
	}
	return h.validateBotChannel(ctx, v, deref(body.ChannelID), "")
}

// validateBotChannel checks the channel a bot destination posts in: a Discord id that no bot
// destination other than exceptID posts in already.
func (h *Webhooks) validateBotChannel(ctx context.Context, v *apierr.Validation, channelID, exceptID string) error {
	if !snowflake.MatchString(channelID) {
		v.Add("channel_id", apierr.FieldInvalid, "Paste the channel ID: a number of 17 to 20 digits.")
		return nil
	}
	taken, err := h.DB.BotWebhookInChannel(ctx, channelID, exceptID)
	if err != nil {
		return err
	}
	if taken != nil {
		v.Add("channel_id", apierr.FieldInvalid,
			fmt.Sprintf("The bot already posts in this channel as %s.", taken.Name))
	}
	return nil
}

// validateAddress checks a change to where existing posts: a channel ID for a bot destination, a
// URL for a webhook.
func (h *Webhooks) validateAddress(
	ctx context.Context, v *apierr.Validation, existing *store.Webhook, body *webhookRequest,
) error {
	if existing.Transport != store.TransportBot {
		refuseChannelID(v, body.ChannelID)
		return nil
	}
	if body.URL != nil {
		v.Add("url", apierr.FieldInvalid, "A bot channel has no URL. Change its channel ID instead.")
	}
	if body.ChannelID == nil {
		return nil
	}
	return h.validateBotChannel(ctx, v, *body.ChannelID, existing.ID)
}

// refuseChannelID refuses a channel ID sent for a webhook, whose channel is read from Discord.
func refuseChannelID(v *apierr.Validation, channelID *string) {
	if channelID != nil {
		v.Add("channel_id", apierr.FieldInvalid,
			"A webhook's channel is read from Discord, not set. Change its URL instead.")
	}
}

// sealURL checks raw against the address policy and seals it for the webhook id, answering the
// request itself when it cannot. The address is resolved here rather than only at send time, so
// an operator learns a destination is unreachable while looking at the form; the send resolves
// again regardless, since a name that answered publicly once is no promise about the next answer.
func (h *Webhooks) sealURL(w http.ResponseWriter, r *http.Request, id, raw string) (string, bool) {
	if _, err := h.Sender.Resolve(r.Context(), raw); err != nil {
		writeAddressError(w, r, err)
		return "", false
	}
	sealed, err := h.Keeper.Encrypt(crypto.PurposeWebhookURL, crypto.WebhookURLLocation(id), []byte(raw))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return "", false
	}
	return sealed, true
}

func (h *Webhooks) update(w http.ResponseWriter, r *http.Request) {
	s, ok := notifyCaller(w, r, h.Authz, h.DB)
	if !ok || !s.admit(w, r, h.Authz.Can(r.Context(), s.user, s.action(), s.instanceID)) {
		return
	}
	existing, ok := h.lookup(w, r, s)
	if !ok {
		return
	}
	var body webhookRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	var v apierr.Validation
	if body.Kind != nil {
		// The stored payload shape belongs to the destination kind. Changing it would
		// reinterpret the deliveries already recorded against this row, so it is a new
		// destination rather than an edit.
		v.Add("kind", apierr.FieldInvalid, "A destination's kind cannot be changed.")
	}
	if body.Transport != nil {
		v.Add("transport", apierr.FieldInvalid, "A destination's transport cannot be changed.")
	}
	if body.Name != nil {
		validateWebhookName(&v, *body.Name)
	}
	if err := h.validateAddress(r.Context(), &v, existing, &body); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if err := v.Err(); err != nil {
		apierr.Write(w, r, err)
		return
	}

	var envelope *string
	if body.URL != nil {
		sealed, ok := h.sealURL(w, r, existing.ID, *body.URL)
		if !ok {
			return
		}
		envelope = &sealed
	}
	patch := store.WebhookPatch{Name: body.Name, URL: envelope, ChannelID: body.ChannelID, Enabled: body.Enabled}
	if err := h.DB.UpdateWebhook(r.Context(), existing.ID, patch); err != nil {
		writeWebhookSaveError(w, r, err)
		return
	}
	s.audit(r, store.AuditOpWebhookUpdate, "webhook_id", existing.ID)
	h.respond(w, r, http.StatusOK, existing.ID)
}

// respond answers with the stored webhook id.
func (h *Webhooks) respond(w http.ResponseWriter, r *http.Request, status int, id string) {
	stored, err := h.DB.WebhookByID(r.Context(), id)
	if err != nil || stored == nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, status, toWebhookView(stored))
}

// writeWebhookSaveError answers a failed webhook write: a taken name is the caller's to fix.
func writeWebhookSaveError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrWebhookNameTaken) {
		apierr.Write(w, r, apierr.New(errcode.NameTaken).With("field", "name"))
		return
	}
	if errors.Is(err, store.ErrBotChannelTaken) {
		var v apierr.Validation
		v.Add("channel_id", apierr.FieldInvalid, "The bot already posts in this channel.")
		apierr.Write(w, r, v.Err())
		return
	}
	apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
}

func (h *Webhooks) delete(w http.ResponseWriter, r *http.Request) {
	s, ok := notifyCaller(w, r, h.Authz, h.DB)
	if !ok || !s.admit(w, r, h.Authz.Can(r.Context(), s.user, s.action(), s.instanceID)) {
		return
	}
	existing, ok := h.lookup(w, r, s)
	if !ok {
		return
	}
	if err := h.DB.DeleteWebhook(r.Context(), existing.ID); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	s.audit(r, store.AuditOpWebhookDelete, "webhook_id", existing.ID)
	w.WriteHeader(http.StatusNoContent)
}

// deliveries lists delivery records newest first, optionally narrowed to one destination, one
// alert rule or one status. The filters travel with every page's request alongside the cursor.
// A server's routes list only the deliveries about that server.
func (h *Webhooks) deliveries(w http.ResponseWriter, r *http.Request) {
	s, ok := notifyCaller(w, r, h.Authz, h.DB)
	if !ok || !s.admit(w, r, h.Authz.Can(r.Context(), s.user, s.action(), s.instanceID)) {
		return
	}
	limit, err := ParseLimit(r)
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	cursor, hasCursor, err := ParseCursor(r)
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	q := r.URL.Query()
	filter := store.DeliveryFilter{
		WebhookID: q.Get("webhook_id"), RuleID: q.Get("rule_id"), Status: q.Get("status"),
		InstanceID: s.instanceID,
	}
	statuses := []string{store.DeliveryPending, store.DeliveryDelivered, store.DeliveryFailed}
	if filter.Status != "" && !slices.Contains(statuses, filter.Status) {
		var v apierr.Validation
		v.Add("status", apierr.FieldNotAnOption, "status must be pending, delivered or failed.")
		apierr.Write(w, r, v.Err())
		return
	}
	var afterTime, afterID string
	if hasCursor {
		afterTime, afterID = cursor.SortKey, cursor.ID
	}
	// One more than asked for, so the page knows there is a next one without a COUNT.
	rows, err := h.DB.ListDeliveries(r.Context(), filter, afterTime, afterID, limit+1)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	var next *string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		encoded := Cursor{SortKey: store.FormatTime(last.CreatedAt), ID: last.ID}.Encode()
		next = &encoded
	}
	views := make([]deliveryView, 0, len(rows))
	for i := range rows {
		d := &rows[i]
		views = append(views, deliveryView{
			ID: d.ID, WebhookID: d.WebhookID, EventID: d.EventID, EventKind: d.EventKind,
			InstanceID: d.InstanceID, RuleID: d.RuleID, Status: d.Status, Attempts: d.Attempts,
			LastError: d.LastError, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
		})
	}
	JSON(w, r, http.StatusOK, NewPage(views, next))
}

// test sends one real notification down the real path, so what an operator verifies is the
// address policy and the destination's credential rather than a form validator.
func (h *Webhooks) test(w http.ResponseWriter, r *http.Request) {
	s, ok := notifyCaller(w, r, h.Authz, h.DB)
	if !ok || !s.admit(w, r, h.Authz.Can(r.Context(), s.user, s.action(), s.instanceID)) {
		return
	}
	existing, ok := h.lookup(w, r, s)
	if !ok || !allowTestSend(w, r, h.testSends, s.user) {
		return
	}
	event := notify.Event{
		ID:           store.NewID(),
		Kind:         notify.KindTest,
		OccurredAt:   time.Now().UTC(),
		InstanceID:   s.instanceID,
		InstanceName: s.instanceName,
		Detail: []notify.Field{
			{Name: "Requested by", Value: s.user.Username},
			{Name: "Result", Value: "This destination receives Valmin's notifications."},
		},
	}
	job, err := h.dispatcher.Dispatch(r.Context(), existing, &event, s.user.ID)
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	s.audit(r, store.AuditOpWebhookTest, "webhook_id", existing.ID)
	Accepted(w, r, job.ID, toJobView(job))
}

// lookup reads the webhook a route names, answering 404 when there is none the scope may change.
func (h *Webhooks) lookup(w http.ResponseWriter, r *http.Request, s notifyScope) (*store.Webhook, bool) {
	row, err := h.DB.WebhookByID(r.Context(), r.PathValue("wid"))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return nil, false
	}
	if row == nil || !s.owns(row.InstanceID) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return nil, false
	}
	return row, true
}

// writeAddressError turns a refused destination into a field error rather than a transport
// failure: the URL is what the operator has to change.
func writeAddressError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, notify.ErrRejectedAddress) {
		var v apierr.Validation
		v.Add("url", apierr.FieldInvalid, addressMessage(err))
		apierr.Write(w, r, v.Err())
		return
	}
	var v apierr.Validation
	v.Add("url", apierr.FieldInvalid, "That address could not be resolved.")
	apierr.Write(w, r, v.Err())
}

func addressMessage(err error) string {
	return "That destination is not allowed: " + err.Error()
}

func validateWebhookName(v *apierr.Validation, name string) {
	switch {
	case name == "":
		v.Add("name", apierr.FieldRequired, "A name is required.")
	case len(name) > maxWebhookName:
		v.Add("name", apierr.FieldInvalid,
			fmt.Sprintf("A name is at most %d characters.", maxWebhookName))
	}
}
