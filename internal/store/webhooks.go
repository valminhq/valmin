package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Webhook is one notification destination. URL holds the AEAD envelope, never the plain
// address: it is a bearer credential, so nothing outside a delivery ever decrypts it and no
// response, job payload or log line carries it (10 §3, 11 §9).
//
// InstanceID is the server the webhook belongs to, nil for a shared one. Transport is how it is
// reached; a TransportBot row has no URL and posts as the panel's Discord bot in ChannelID. For a
// Discord webhook, ChannelID is the channel Discord last said it posts in, nil until then.
type Webhook struct {
	ID         string
	Name       string
	Kind       string
	Transport  string
	URL        string
	ChannelID  *string
	Enabled    bool
	InstanceID *string
	CreatedBy  *string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Destination transports, as stored in webhooks.transport.
const (
	TransportWebhook = "webhook"
	TransportBot     = "bot"
)

// Serves reports whether w may carry an event about instanceID, "" for one about no server. A
// shared webhook carries every event; a server's own carries only that server's.
func (w *Webhook) Serves(instanceID string) bool {
	return w.InstanceID == nil || *w.InstanceID == instanceID
}

// ErrWebhookNameTaken reports a destination name collision.
var ErrWebhookNameTaken = errors.New("webhook name already exists")

// ErrBotChannelTaken reports a bot destination for a channel another bot destination posts in.
var ErrBotChannelTaken = errors.New("the bot already posts in that channel")

// webhookConflict is the collision a failed webhook write reports, or err itself when it is none.
func webhookConflict(err error) error {
	switch {
	case !isUniqueViolation(err):
		return err
	case strings.Contains(err.Error(), "webhooks.channel_id"):
		return ErrBotChannelTaken
	default:
		return ErrWebhookNameTaken
	}
}

const webhookColumns = `id, name, kind, transport, url, channel_id, enabled, instance_id, created_by,
	created_at, updated_at`

// CreateWebhook inserts a destination whose URL the caller has already sealed. An empty
// Transport is TransportWebhook.
func (db *DB) CreateWebhook(ctx context.Context, w *Webhook) error {
	now := Now()
	_, err := db.Writer.ExecContext(ctx, `
		INSERT INTO webhooks (`+webhookColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.Name, w.Kind, cmp.Or(w.Transport, TransportWebhook), w.URL, w.ChannelID, w.Enabled,
		w.InstanceID, w.CreatedBy, now, now)
	if err = webhookConflict(err); errors.Is(err, ErrWebhookNameTaken) || errors.Is(err, ErrBotChannelTaken) {
		return err
	}
	if err != nil {
		return fmt.Errorf("create webhook %s: %w", w.ID, err)
	}
	return nil
}

// WebhookPatch is the fields an update sets. A nil field is untouched, so a rename cannot
// silently clear the stored URL.
type WebhookPatch struct {
	Name      *string
	URL       *string
	ChannelID *string
	Enabled   *bool
}

// UpdateWebhook applies p to the webhook id. Its kind, transport and server never change. A new
// URL forgets the channel the old one posted in.
func (db *DB) UpdateWebhook(ctx context.Context, id string, p WebhookPatch) error {
	_, err := db.Writer.ExecContext(ctx, `
		UPDATE webhooks SET
			name = COALESCE(?, name),
			url = COALESCE(?, url),
			channel_id = CASE WHEN ? IS NOT NULL THEN ? WHEN ? IS NOT NULL THEN NULL ELSE channel_id END,
			enabled = COALESCE(?, enabled),
			updated_at = ?
		WHERE id = ?`, p.Name, p.URL, p.ChannelID, p.ChannelID, p.URL, p.Enabled, Now(), id)
	if err = webhookConflict(err); errors.Is(err, ErrWebhookNameTaken) || errors.Is(err, ErrBotChannelTaken) {
		return err
	}
	if err != nil {
		return fmt.Errorf("update webhook %s: %w", id, err)
	}
	return nil
}

// SetWebhookChannel records channelID as the channel the Discord webhook id posts in, when it
// differs from the one recorded and the webhook still has the sealed URL that posted there.
func (db *DB) SetWebhookChannel(ctx context.Context, id, url, channelID string) error {
	if _, err := db.Writer.ExecContext(ctx, `
		UPDATE webhooks SET channel_id = ?
		WHERE id = ? AND url = ? AND transport = ? AND channel_id IS NOT ?`,
		channelID, id, url, TransportWebhook, channelID); err != nil {
		return fmt.Errorf("record channel of webhook %s: %w", id, err)
	}
	return nil
}

// BotWebhookInChannel reads the bot destination other than exceptID that posts in channelID, nil
// when there is none.
func (db *DB) BotWebhookInChannel(ctx context.Context, channelID, exceptID string) (*Webhook, error) {
	w, err := scanWebhook(db.Reader.QueryRowContext(ctx,
		`SELECT `+webhookColumns+` FROM webhooks WHERE transport = ? AND channel_id = ? AND id != ? LIMIT 1`,
		TransportBot, channelID, exceptID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// DeleteWebhook removes a destination. Its deliveries go with it.
func (db *DB) DeleteWebhook(ctx context.Context, id string) error {
	if _, err := db.Writer.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete webhook %s: %w", id, err)
	}
	return nil
}

// WebhookByID reads one destination, nil when there is none.
func (db *DB) WebhookByID(ctx context.Context, id string) (*Webhook, error) {
	w, err := scanWebhook(db.Reader.QueryRowContext(ctx,
		`SELECT `+webhookColumns+` FROM webhooks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// ListWebhooks returns every destination, oldest first.
func (db *DB) ListWebhooks(ctx context.Context) ([]Webhook, error) {
	rows, err := db.Reader.QueryContext(ctx,
		`SELECT `+webhookColumns+` FROM webhooks ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list webhooks: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Webhook
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list webhooks: %w", err)
	}
	return out, nil
}

// EnabledWebhooks returns the destinations an event fans out to.
func (db *DB) EnabledWebhooks(ctx context.Context) ([]Webhook, error) {
	all, err := db.ListWebhooks(ctx)
	if err != nil {
		return nil, err
	}
	var out []Webhook
	for i := range all {
		if all[i].Enabled {
			out = append(out, all[i])
		}
	}
	return out, nil
}

func scanWebhook(s scanner) (Webhook, error) {
	var w Webhook
	var channelID, instanceID, createdBy sql.NullString
	var created, updated string
	if err := s.Scan(
		&w.ID, &w.Name, &w.Kind, &w.Transport, &w.URL, &channelID, &w.Enabled, &instanceID, &createdBy,
		&created, &updated,
	); err != nil {
		return Webhook{}, fmt.Errorf("scan webhook row: %w", err)
	}
	if channelID.Valid {
		w.ChannelID = &channelID.String
	}
	if instanceID.Valid {
		w.InstanceID = &instanceID.String
	}
	if createdBy.Valid {
		w.CreatedBy = &createdBy.String
	}
	var err error
	if w.CreatedAt, err = ParseTime(created); err != nil {
		return Webhook{}, fmt.Errorf("parse webhook created_at: %w", err)
	}
	if w.UpdatedAt, err = ParseTime(updated); err != nil {
		return Webhook{}, fmt.Errorf("parse webhook updated_at: %w", err)
	}
	return w, nil
}

// Delivery statuses.
const (
	DeliveryPending   = "pending"
	DeliveryDelivered = "delivered"
	DeliveryFailed    = "failed"
)

// Delivery is one destination's copy of one event. The row is the delivery intent: it is
// written with the change that caused the event, before any network I/O, so a failed or
// exhausted send stays inspectable rather than existing only as a log line.
type Delivery struct {
	ID         string
	WebhookID  string
	EventID    string
	EventKind  string
	InstanceID *string
	// RuleID is the alert rule that sent the event, nil for every event no rule sent.
	RuleID  *string
	Payload string
	// RemoteID is the receiver's id for the message this delivery created, nil while unknown.
	RemoteID *string
	// EditsID is the delivery whose message this one edits in place, nil for a new message.
	EditsID   *string
	Status    string
	Attempts  int
	LastError *string
	CreatedAt time.Time
	UpdatedAt time.Time
}

const deliveryColumns = `id, webhook_id, event_id, event_kind, instance_id, rule_id, payload,
	status, attempts, last_error, created_at, updated_at, remote_id, edits_id`

// CreateDelivery records a delivery intent outside a transaction.
func (db *DB) CreateDelivery(ctx context.Context, d *Delivery) error {
	return createDelivery(ctx, db.Writer, d)
}

// TxCreateDelivery records a delivery intent in the transaction that commits the event's own
// change, so a crash cannot leave a state change whose notification was never owed (C1: the
// send itself happens later, in a job, outside every transaction).
func TxCreateDelivery(ctx context.Context, tx *sql.Tx, d *Delivery) error {
	return createDelivery(ctx, tx, d)
}

func createDelivery(ctx context.Context, execer execer, d *Delivery) error {
	now := Now()
	_, err := execer.ExecContext(ctx, `
		INSERT INTO webhook_deliveries (`+deliveryColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.WebhookID, d.EventID, d.EventKind, d.InstanceID, d.RuleID, d.Payload,
		DeliveryPending, 0, nil, now, now, nil, d.EditsID)
	if err != nil {
		return fmt.Errorf("record delivery %s: %w", d.ID, err)
	}
	return nil
}

// ErrDeliveryNotPending reports a delivery that reached a terminal status or no longer exists.
var ErrDeliveryNotPending = errors.New("the delivery is no longer pending")

// TxDeliveryPending returns ErrDeliveryNotPending unless delivery id is still pending, read in
// tx so the answer holds for the job that tx claims.
func TxDeliveryPending(ctx context.Context, tx *sql.Tx, id string) error {
	var status string
	err := tx.QueryRowContext(ctx, `SELECT status FROM webhook_deliveries WHERE id = ?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != DeliveryPending) {
		return ErrDeliveryNotPending
	}
	if err != nil {
		return fmt.Errorf("read status of delivery %s: %w", id, err)
	}
	return nil
}

// FinishDelivery records the terminal outcome of one delivery. lastError is the sanitized
// failure: it never carries the destination URL (11 §9).
func (db *DB) FinishDelivery(ctx context.Context, id, status string, attempts int, lastError string) error {
	var failure any
	if lastError != "" {
		failure = lastError
	}
	if _, err := db.Writer.ExecContext(ctx, `
		UPDATE webhook_deliveries
		SET status = ?, attempts = ?, last_error = ?, updated_at = ?
		WHERE id = ?`, status, attempts, failure, Now(), id); err != nil {
		return fmt.Errorf("finish delivery %s: %w", id, err)
	}
	return nil
}

// RecordRemoteID stores the receiver's id for the message a delivery created.
func (db *DB) RecordRemoteID(ctx context.Context, id, remoteID string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE webhook_deliveries SET remote_id = ? WHERE id = ?`, remoteID, id); err != nil {
		return fmt.Errorf("record remote id of delivery %s: %w", id, err)
	}
	return nil
}

// DeliveryForEvent reads the delivery of one event to one destination, nil when there is none.
func (db *DB) DeliveryForEvent(ctx context.Context, eventID, webhookID string) (*Delivery, error) {
	d, err := scanDelivery(db.Reader.QueryRowContext(ctx,
		`SELECT `+deliveryColumns+` FROM webhook_deliveries WHERE event_id = ? AND webhook_id = ?
		ORDER BY created_at, id LIMIT 1`, eventID, webhookID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// ListPendingDeliveries returns delivery intents that have not reached a terminal status,
// oldest first. A row is written with the change that caused its event and sent afterwards, so
// this is what the dispatcher reads — including, after a crash, a row whose send never ran.
func (db *DB) ListPendingDeliveries(ctx context.Context, limit int) ([]Delivery, error) {
	rows, err := db.Reader.QueryContext(ctx, `
		SELECT `+deliveryColumns+` FROM webhook_deliveries
		WHERE status = ? ORDER BY created_at, id LIMIT ?`, DeliveryPending, limit)
	if err != nil {
		return nil, fmt.Errorf("list pending deliveries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Delivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list pending deliveries: %w", err)
	}
	return out, nil
}

// DeliveryByID reads one delivery, nil when there is none.
func (db *DB) DeliveryByID(ctx context.Context, id string) (*Delivery, error) {
	d, err := scanDelivery(db.Reader.QueryRowContext(ctx,
		`SELECT `+deliveryColumns+` FROM webhook_deliveries WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// DeliveryFilter narrows ListDeliveries. An empty field matches every row.
type DeliveryFilter struct {
	WebhookID  string
	RuleID     string
	Status     string
	InstanceID string
}

// ListDeliveries returns the most recent deliveries matching the filter first, one page at a
// time. after is the (created_at, id) of the last row of the previous page, empty for the first.
func (db *DB) ListDeliveries(
	ctx context.Context, filter DeliveryFilter, afterTime, afterID string, limit int,
) ([]Delivery, error) {
	where := []string{"1 = 1"}
	var args []any
	for _, f := range []struct{ column, value string }{
		{"webhook_id", filter.WebhookID},
		{"rule_id", filter.RuleID},
		{"status", filter.Status},
		{"instance_id", filter.InstanceID},
	} {
		if f.value != "" {
			where = append(where, f.column+" = ?")
			args = append(args, f.value)
		}
	}
	if afterTime != "" {
		where = append(where, "(created_at, id) < (?, ?)")
		args = append(args, afterTime, afterID)
	}
	args = append(args, limit)

	// #nosec G202 -- Clauses use fixed column names; filter values remain parameters.
	rows, err := db.Reader.QueryContext(ctx, `SELECT `+deliveryColumns+` FROM webhook_deliveries
		WHERE `+strings.Join(where, " AND ")+` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("list deliveries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Delivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list deliveries: %w", err)
	}
	return out, nil
}

func scanDelivery(s scanner) (Delivery, error) {
	var d Delivery
	var instanceID, ruleID, lastError, remoteID, editsID sql.NullString
	var created, updated string
	if err := s.Scan(
		&d.ID, &d.WebhookID, &d.EventID, &d.EventKind, &instanceID, &ruleID, &d.Payload, &d.Status,
		&d.Attempts, &lastError, &created, &updated, &remoteID, &editsID,
	); err != nil {
		return Delivery{}, fmt.Errorf("scan delivery row: %w", err)
	}
	if instanceID.Valid {
		d.InstanceID = &instanceID.String
	}
	if ruleID.Valid {
		d.RuleID = &ruleID.String
	}
	if lastError.Valid {
		d.LastError = &lastError.String
	}
	if remoteID.Valid {
		d.RemoteID = &remoteID.String
	}
	if editsID.Valid {
		d.EditsID = &editsID.String
	}
	var err error
	if d.CreatedAt, err = ParseTime(created); err != nil {
		return Delivery{}, fmt.Errorf("parse delivery created_at: %w", err)
	}
	if d.UpdatedAt, err = ParseTime(updated); err != nil {
		return Delivery{}, fmt.Errorf("parse delivery updated_at: %w", err)
	}
	return d, nil
}
