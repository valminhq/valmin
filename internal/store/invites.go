package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Invite is a row of 09 §5: single-use, expiring, optionally pre-bound to servers and one
// grant for all of them. The plaintext code is never stored — only its hash, and only this
// package ever reads token_hash back out.
type Invite struct {
	ID        string `json:"id"`
	CreatedBy string `json:"created_by"`
	// InstanceIDs are the servers the invite gives access to, in the order they were named.
	InstanceIDs []string `json:"instance_ids"`
	// InstanceID is the first of InstanceIDs, kept for clients that read one server.
	InstanceID *string    `json:"instance_id"`
	GrantRole  *GrantRole `json:"grant_role"`
	GrantPerms []string   `json:"grant_perms"`
	ExpiresAt  time.Time  `json:"expires_at"`
	CreatedAt  time.Time  `json:"created_at"`
	RedeemedAt *time.Time `json:"redeemed_at"`
	RedeemedBy *string    `json:"redeemed_by"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

// Live reports whether the invite can still be redeemed. Every caller uses this rather than
// inspecting the fields directly, since 09 §5 wants one answer, invite_invalid, for expired,
// revoked, redeemed and never-existed alike.
func (inv *Invite) Live(now time.Time) bool {
	return inv.RevokedAt == nil && inv.RedeemedAt == nil && inv.ExpiresAt.After(now)
}

// CreateInvite inserts a new invite. permsJSON is the caller's already-encoded perms
// array, so this package does not need to know the shape authz.Action gives it.
func (db *DB) CreateInvite(ctx context.Context, inv *Invite, tokenHash, permsJSON string) error {
	return createInvite(ctx, db.Writer, inv, tokenHash, permsJSON)
}

func createInvite(
	ctx context.Context, execer execer, inv *Invite, tokenHash, permsJSON string,
) error {
	var grantRole any
	if inv.GrantRole != nil {
		grantRole = string(*inv.GrantRole)
	}
	_, err := execer.ExecContext(ctx, `
		INSERT INTO invites (
			id, token_hash, created_by, grant_role, grant_perms, expires_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		inv.ID, tokenHash, inv.CreatedBy, grantRole, permsJSON,
		FormatTime(inv.ExpiresAt), FormatTime(inv.CreatedAt))
	if err != nil {
		return fmt.Errorf("create invite: %w", err)
	}
	for _, id := range inv.InstanceIDs {
		if _, err := execer.ExecContext(ctx,
			`INSERT INTO invite_instances (invite_id, instance_id) VALUES (?, ?)`, inv.ID, id); err != nil {
			return fmt.Errorf("create invite: name server %s: %w", id, err)
		}
	}
	return nil
}

// CreateInviteAudited creates an invite and its credential-free audit row atomically.
func (db *DB) CreateInviteAudited(
	ctx context.Context, inv *Invite, tokenHash, permsJSON string, audit *AuditEntry,
) error {
	return db.inTx(ctx, "create invite", func(tx *sql.Tx) error {
		if err := createInvite(ctx, tx, inv, tokenHash, permsJSON); err != nil {
			return err
		}
		return writeAuditLog(ctx, tx, audit, inv.CreatedAt)
	})
}

// inviteColumns reads an invite's servers as a JSON array, in the order they were named.
const inviteColumns = `id, created_by,
	(SELECT json_group_array(instance_id) FROM (
		SELECT instance_id FROM invite_instances WHERE invite_id = invites.id ORDER BY rowid)),
	grant_role, grant_perms, expires_at, created_at, redeemed_at, redeemed_by, revoked_at`

// scanInvite reads one inviteColumns row. When tokenHash is non-nil it must be the first
// column selected, since Scan takes every destination in one call and cannot be run twice on
// the same row.
func scanInvite(s scanner, tokenHash *string) (Invite, error) {
	var inv Invite
	var instanceIDs, grantRole, permsJSON, redeemedAt, redeemedBy, revokedAt sql.NullString
	var expiresAt, createdAt string

	dest := []any{
		&inv.ID, &inv.CreatedBy, &instanceIDs, &grantRole, &permsJSON,
		&expiresAt, &createdAt, &redeemedAt, &redeemedBy, &revokedAt,
	}
	if tokenHash != nil {
		dest = append([]any{tokenHash}, dest...)
	}
	if err := s.Scan(dest...); err != nil {
		return Invite{}, fmt.Errorf("scan invite row: %w", err)
	}

	var err error
	if inv.ExpiresAt, err = ParseTime(expiresAt); err != nil {
		return Invite{}, fmt.Errorf("expires_at: %w", err)
	}
	if inv.CreatedAt, err = ParseTime(createdAt); err != nil {
		return Invite{}, fmt.Errorf("created_at: %w", err)
	}
	if err := inv.setServers(instanceIDs); err != nil {
		return Invite{}, err
	}
	if grantRole.Valid {
		r := GrantRole(grantRole.String)
		inv.GrantRole = &r
	}
	if permsJSON.Valid && permsJSON.String != "" {
		if err := json.Unmarshal([]byte(permsJSON.String), &inv.GrantPerms); err != nil {
			return Invite{}, fmt.Errorf("grant_perms: %w", err)
		}
	}
	if redeemedAt.Valid {
		t, err := ParseTime(redeemedAt.String)
		if err != nil {
			return Invite{}, fmt.Errorf("redeemed_at: %w", err)
		}
		inv.RedeemedAt = &t
	}
	if redeemedBy.Valid {
		inv.RedeemedBy = &redeemedBy.String
	}
	if revokedAt.Valid {
		t, err := ParseTime(revokedAt.String)
		if err != nil {
			return Invite{}, fmt.Errorf("revoked_at: %w", err)
		}
		inv.RevokedAt = &t
	}
	return inv, nil
}

// setServers fills InstanceIDs from the JSON array inviteColumns reads, and InstanceID with
// its first entry.
func (inv *Invite) setServers(ids sql.NullString) error {
	inv.InstanceIDs = []string{}
	if ids.Valid {
		if err := json.Unmarshal([]byte(ids.String), &inv.InstanceIDs); err != nil {
			return fmt.Errorf("instance_ids: %w", err)
		}
	}
	if len(inv.InstanceIDs) > 0 {
		inv.InstanceID = &inv.InstanceIDs[0]
	}
	return nil
}

// InviteByID is what the issuing admin's own view (list, revoke) resolves by.
func (db *DB) InviteByID(ctx context.Context, id string) (*Invite, error) {
	return db.lookupInvite(ctx, `id = ?`, id)
}

func (db *DB) lookupInvite(ctx context.Context, where, arg string) (*Invite, error) {
	row := db.Reader.QueryRowContext(ctx,
		fmt.Sprintf(`SELECT %s FROM invites WHERE %s`, inviteColumns, where), arg)
	inv, err := scanInvite(row, nil)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil // "no such invite" is the common answer, not a failure
	}
	if err != nil {
		return nil, fmt.Errorf("look up invite: %w", err)
	}
	return &inv, nil
}

// InviteRecord carries the argon2id hash a live scan verifies against — the one place
// token_hash leaves the store, mirroring AuthRecord's carrying of password_hash.
type InviteRecord struct {
	Invite
	TokenHash string
}

// LiveInvites returns every invite that has not expired, been redeemed or been revoked as of
// now, hash included.
//
// A scan rather than a lookup: 09 §5 hashes the invite token with argon2id, which salts per
// hash, so there is no deterministic token_hash to match with `WHERE token_hash = ?` the way
// sessions' SHA-256 allows. A live invite is found by trying VerifyPassword against each
// still-live row, cheap at a friend-group panel's scale.
func (db *DB) LiveInvites(ctx context.Context, now time.Time) ([]InviteRecord, error) {
	rows, err := db.Reader.QueryContext(ctx, fmt.Sprintf(`
		SELECT token_hash, %s FROM invites
		WHERE redeemed_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
		inviteColumns), FormatTime(now))
	if err != nil {
		return nil, fmt.Errorf("list live invites: %w", err)
	}
	defer func() { _ = rows.Close() }()

	live := []InviteRecord{}
	for rows.Next() {
		var rec InviteRecord
		inv, err := scanInvite(rows, &rec.TokenHash)
		if err != nil {
			return nil, fmt.Errorf("scan invite: %w", err)
		}
		rec.Invite = inv
		live = append(live, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list live invites: %w", err)
	}
	return live, nil
}

// RedeemInvite marks id redeemed by userID, at now. A single-use token: the WHERE clause
// only matches a row that is still live, so two concurrent redemptions of the same code
// leave exactly one winner — the second UPDATE affects zero rows.
func (db *DB) RedeemInvite(ctx context.Context, id, userID string, now time.Time) (bool, error) {
	res, err := db.Writer.ExecContext(ctx, `
		UPDATE invites SET redeemed_at = ?, redeemed_by = ?
		WHERE id = ? AND redeemed_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
		FormatTime(now), userID, id, FormatTime(now))
	if err != nil {
		return false, fmt.Errorf("redeem invite %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("redeem invite %s: %w", id, err)
	}
	return n == 1, nil
}

// ErrInviteNotLive reports that an atomic redemption lost the token claim.
var ErrInviteNotLive = errors.New("invite is not live")

// RedeemInviteToUser atomically consumes an invite, creates its member and optional grant,
// and writes the redemption audit row.
func (db *DB) RedeemInviteToUser(
	ctx context.Context,
	inv *Invite,
	userID, username, passwordHash string,
	now time.Time,
	audit *AuditEntry,
) error {
	return db.inTx(ctx, "redeem invite", func(tx *sql.Tx) error {
		// The claim is the race, and it comes first: two requests can verify the same token,
		// only one UPDATE can match a live row, and the loser creates no account (ADR-147).
		// redeemed_by is a second statement because it references a users row this
		// transaction has not inserted yet.
		res, err := tx.ExecContext(ctx, `
			UPDATE invites SET redeemed_at = ?
			WHERE id = ? AND redeemed_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
			FormatTime(now), inv.ID, FormatTime(now))
		if err != nil {
			return fmt.Errorf("redeem invite: claim: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("redeem invite: claim: %w", err)
		}
		if n != 1 {
			return ErrInviteNotLive
		}
		if err := createUser(ctx, tx, userID, username, passwordHash, RoleMember, now, false); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE invites SET redeemed_by = ? WHERE id = ?`, userID, inv.ID); err != nil {
			return fmt.Errorf("redeem invite: name member: %w", err)
		}
		if err := applyInviteGrant(ctx, tx, inv, userID, now); err != nil {
			return err
		}
		// Each server's own audit log shows the redemption that gave access to it.
		if len(inv.InstanceIDs) == 0 {
			return writeAuditLog(ctx, tx, audit, now)
		}
		for _, id := range inv.InstanceIDs {
			entry := *audit
			entry.InstanceID = id
			if err := writeAuditLog(ctx, tx, &entry, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// applyInviteGrant gives the new member the access the invite was pre-bound to, on each of its
// servers that still exists, read inside tx. Perms were validated as grantable when the invite
// was issued, so they are re-encoded, not re-checked.
func applyInviteGrant(ctx context.Context, tx *sql.Tx, inv *Invite, userID string, now time.Time) error {
	if inv.GrantRole == nil {
		return nil
	}
	permsJSON, err := json.Marshal(inv.GrantPerms)
	if err != nil {
		return fmt.Errorf("redeem invite: encode grant perms: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO instance_grants (user_id, instance_id, role, perms, granted_by, granted_at)
		SELECT ?, instance_id, ?, ?, ?, ? FROM invite_instances WHERE invite_id = ?`,
		userID, string(*inv.GrantRole), string(permsJSON), inv.CreatedBy, FormatTime(now), inv.ID,
	); err != nil {
		return fmt.Errorf("redeem invite: create grants: %w", err)
	}
	return nil
}

// RevokeInvite marks id revoked, at now. Revoking an already-redeemed or already-expired
// invite is harmless — Live already says no either way — so this does not check first.
func (db *DB) RevokeInvite(ctx context.Context, id string, now time.Time) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE invites SET revoked_at = ? WHERE id = ?`, FormatTime(now), id); err != nil {
		return fmt.Errorf("revoke invite %s: %w", id, err)
	}
	return nil
}

// RevokeInviteAudited revokes an invite and writes its audit row atomically.
func (db *DB) RevokeInviteAudited(ctx context.Context, id string, now time.Time, audit *AuditEntry) error {
	return db.inTx(ctx, "revoke invite", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE invites SET revoked_at = ? WHERE id = ?`, FormatTime(now), id); err != nil {
			return fmt.Errorf("revoke invite %s: %w", id, err)
		}
		return writeAuditLog(ctx, tx, audit, now)
	})
}

// ListInvites returns every invite, newest first: an admin-only, unpaginated list.
func (db *DB) ListInvites(ctx context.Context) ([]Invite, error) {
	rows, err := db.Reader.QueryContext(ctx,
		fmt.Sprintf(`SELECT %s FROM invites ORDER BY created_at DESC`, inviteColumns))
	if err != nil {
		return nil, fmt.Errorf("list invites: %w", err)
	}
	defer func() { _ = rows.Close() }()

	invites := []Invite{}
	for rows.Next() {
		inv, err := scanInvite(rows, nil)
		if err != nil {
			return nil, fmt.Errorf("scan invite: %w", err)
		}
		invites = append(invites, inv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list invites: %w", err)
	}
	return invites, nil
}
