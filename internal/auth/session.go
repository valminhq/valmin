package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/valminhq/valmin/internal/store"
)

// ErrInvalidCredentials covers a wrong username and a wrong password identically — 11 §2.5
// requires the two be indistinguishable, in both response and timing (11 §7).
var ErrInvalidCredentials = errors.New("invalid credentials")

// ErrAccountDisabled is 09's disabled flag reaching login. It is a distinct error from
// ErrInvalidCredentials only for the log line; the caller renders both the same way, or
// a disabled account becomes an oracle for "this username exists and is disabled".
var ErrAccountDisabled = errors.New("account disabled")

// Sessions owns login, session validation and logout (10 §4.1).
type Sessions struct {
	db       *store.DB
	idleTTL  time.Duration
	absTTL   time.Duration
	throttle time.Duration
	revoked  func(sessionID, userID string)
}

// OnRevoke registers what to do about live connections when a session stops being valid
// (10 §4.1, 14 §6). Deleting the row stops the next request, but a WebSocket makes no next
// request, so a revoked user's console would otherwise keep streaming.
//
// Exactly one of sessionID and userID is set: the first for a single logout, the second for
// everything that invalidates the whole account.
func (s *Sessions) OnRevoke(fn func(sessionID, userID string)) { s.revoked = fn }

func (s *Sessions) notifyRevoked(sessionID, userID string) {
	if s.revoked != nil {
		s.revoked(sessionID, userID)
	}
}

// touchThrottle is 10 §4.1's own number: a live WebSocket must not hammer the single
// writer with a last_seen_at update on every frame.
const touchThrottle = time.Minute

func NewSessions(db *store.DB, idleTTL, absoluteTTL time.Duration) *Sessions {
	return &Sessions{db: db, idleTTL: idleTTL, absTTL: absoluteTTL, throttle: touchThrottle}
}

// LoggedIn is what a successful Login (or an auto-login after setup or invite redemption)
// hands back — everything the HTTP layer needs to set the cookie and derive the CSRF
// token bound to it (11 §6.2 needs the session id, not the cookie value).
type LoggedIn struct {
	Cookie            string
	SessionID         string
	User              store.User
	AbsoluteExpiresAt time.Time
}

// Login verifies a username and password and, on success, creates a session. ip and userAgent
// are stored on the row for the operator's audit trail.
//
// An unknown username still pays the argon2id cost against a fixed dummy hash, closing the
// timing oracle between "no such user" and "wrong password" (11 §7).
func (s *Sessions) Login(ctx context.Context, username, password, ip, userAgent string) (*LoggedIn, error) {
	rec, err := s.db.UserForLogin(ctx, username)
	if err != nil {
		return nil, fmt.Errorf("look up user: %w", err)
	}
	if rec == nil {
		VerifyAgainstDummy(password)
		return nil, ErrInvalidCredentials
	}
	if !VerifyPassword(password, rec.PasswordHash) {
		return nil, ErrInvalidCredentials
	}
	if rec.Disabled {
		return nil, ErrAccountDisabled
	}

	s.rehashIfWeak(ctx, rec, password)
	return s.open(ctx, rec, ip, userAgent)
}

// rehashIfWeak stores a fresh hash of password when the stored one uses parameters below the
// current ones. A failure is logged and the old hash kept.
func (s *Sessions) rehashIfWeak(ctx context.Context, rec *store.AuthRecord, password string) {
	if params, perr := LoadArgon2Params(ctx, s.db); perr == nil && NeedsRehash(rec.PasswordHash, params) {
		// 10 §3.4: rehash on successful login when stored parameters are below current.
		// Best-effort — a failure here does not fail the login the user is waiting on.
		if newHash, herr := HashPassword(password, params); herr == nil {
			if err := s.db.SetUserPassword(ctx, rec.ID, newHash); err != nil {
				slog.WarnContext(ctx, "store rehashed password; keeping the old hash",
					slog.String("user_id", rec.ID), slog.Any("error", err))
			}
		}
	}
}

// ErrProxyAdmin refuses a proxy sign-in for an admin account: admins sign in with their password.
var ErrProxyAdmin = errors.New("admin accounts cannot sign in through the proxy")

// LoginTrusted creates a session for username, whom a trusted reverse proxy has already
// authenticated. An unknown name is ErrInvalidCredentials, a disabled account
// ErrAccountDisabled and an admin ErrProxyAdmin. Such an account never uses its stored
// password, so it is no longer asked to replace it.
func (s *Sessions) LoginTrusted(ctx context.Context, username, ip, userAgent string) (*LoggedIn, error) {
	rec, err := s.db.UserForLogin(ctx, username)
	switch {
	case err != nil:
		return nil, fmt.Errorf("look up user: %w", err)
	case rec == nil:
		return nil, ErrInvalidCredentials
	case rec.Disabled:
		return nil, ErrAccountDisabled
	case rec.Role == store.RoleAdmin:
		return nil, ErrProxyAdmin
	}
	if rec.PasswordChangeRequired {
		if err := s.db.ClearPasswordChangeRequired(ctx, rec.ID); err != nil {
			return nil, fmt.Errorf("clear password change: %w", err)
		}
		rec.PasswordChangeRequired = false
	}
	return s.open(ctx, rec, ip, userAgent)
}

// open creates a session for an already verified account and records the login.
func (s *Sessions) open(ctx context.Context, rec *store.AuthRecord, ip, userAgent string) (*LoggedIn, error) {
	now := time.Now()
	cookieValue, tokenHash := NewSessionToken()
	sess := &store.Session{
		ID: store.NewID(), UserID: rec.ID, CreatedAt: now, LastSeenAt: now,
		IdleExpiresAt: now.Add(s.idleTTL), AbsoluteExpiresAt: now.Add(s.absTTL),
		IP: ip, UserAgent: userAgent,
	}
	if err := s.db.CreateSession(ctx, sess, tokenHash); err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	if err := s.db.UpdateLastLogin(ctx, rec.ID, now); err != nil {
		return nil, fmt.Errorf("update last login: %w", err)
	}

	return &LoggedIn{
		Cookie: cookieValue, SessionID: sess.ID, User: rec.User, AbsoluteExpiresAt: sess.AbsoluteExpiresAt,
	}, nil
}

// Authenticate resolves a cookie value to the user and session id it belongs to. It satisfies
// middleware.SessionAuthenticator, defined by that package as its consumer (06 §4).
//
// A disabled user is rejected here too, not only at Login, so a session that survives disabling
// by some other bug is never trusted regardless (10 §4.1).
func (s *Sessions) Authenticate(ctx context.Context, cookieValue string) (*store.User, string, error) {
	tokenHash, ok := tryHashSessionToken(cookieValue)
	if !ok {
		return nil, "", nil
	}
	sess, u, err := s.db.SessionAndUser(ctx, tokenHash)
	if err != nil {
		return nil, "", fmt.Errorf("look up session: %w", err)
	}
	if sess == nil || u.Disabled {
		return nil, "", nil
	}

	// Throttled per 10 §4.1: at most one write per touchThrottle, so a live socket
	// polling this on every frame does not hammer the single writer.
	if time.Since(sess.LastSeenAt) >= s.throttle {
		if err := s.db.TouchSession(ctx, sess.ID, time.Now(), s.idleTTL, s.throttle); err != nil {
			return nil, "", fmt.Errorf("touch session: %w", err)
		}
	}
	return u, sess.ID, nil
}

// Logout deletes the one session the caller is using.
func (s *Sessions) Logout(ctx context.Context, sessionID string) error {
	if err := s.db.DeleteSession(ctx, sessionID); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	s.notifyRevoked(sessionID, "")
	return nil
}

// List returns userID's live sessions, most recently used first.
func (s *Sessions) List(ctx context.Context, userID string) ([]store.Session, error) {
	sessions, err := s.db.ListSessionsForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return sessions, nil
}

// Revoke ends userID's session sessionID, records audit with it, and closes the sockets it held.
// It returns store.ErrSessionNotFound when the user has no such session.
func (s *Sessions) Revoke(ctx context.Context, userID, sessionID string, audit *store.AuditEntry) error {
	if err := s.db.DeleteUserSession(ctx, userID, sessionID, audit); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	s.notifyRevoked(sessionID, "")
	return nil
}

// RecordBlockedSignIns writes the audit entry for an account whose sign-ins are being refused
// after repeated failures, from address. It reports false, and writes nothing, for a name no
// account has.
func (s *Sessions) RecordBlockedSignIns(ctx context.Context, username, address string) (bool, error) {
	rec, err := s.db.UserForLogin(ctx, username)
	if err != nil {
		return false, fmt.Errorf("look up user: %w", err)
	}
	if rec == nil {
		return false, nil
	}
	detail, err := json.Marshal(map[string]string{"username": username, "address": address})
	if err != nil {
		return false, fmt.Errorf("encode audit detail: %w", err)
	}
	if err := s.db.WriteAuditLog(ctx, &store.AuditEntry{
		Action: store.AuditAuthLoginBlocked, Detail: string(detail), IP: address,
	}); err != nil {
		return false, fmt.Errorf("record blocked sign-ins: %w", err)
	}
	return true, nil
}

// AnnounceUserRevoked closes the user's live sockets, after the transaction that deleted
// their session rows has committed (10 §4.1, 14 §6). Role change, disabling and deletion
// all reach open connections this way.
func (s *Sessions) AnnounceUserRevoked(userID string) {
	s.notifyRevoked("", userID)
}

// ChangePassword replaces the password of the account username after checking current against
// the stored hash, and revokes every session of the account except keepSessionID. It returns
// ErrInvalidCredentials when current does not match. The hash is computed before the store
// transaction opens.
func (s *Sessions) ChangePassword(
	ctx context.Context, username, keepSessionID, current, next string, audit *store.AuditEntry,
) error {
	rec, err := s.db.UserForLogin(ctx, username)
	if err != nil {
		return fmt.Errorf("look up user: %w", err)
	}
	if rec == nil || !VerifyPassword(current, rec.PasswordHash) {
		return ErrInvalidCredentials
	}

	params, err := LoadArgon2Params(ctx, s.db)
	if err != nil {
		return err
	}
	hash, err := HashPassword(next, params)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	revoked, err := s.db.SetUserPasswordKeepingSession(ctx, rec.ID, hash, keepSessionID, false, audit)
	if err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	for _, id := range revoked {
		s.notifyRevoked(id, "")
	}
	return nil
}

// SetPassword hashes a new password, stores it with its audit record and every session on
// the account removed in one transaction, then closes the sockets those sessions held. A
// password change is exactly the moment every logged-in copy of this account stops being
// trusted. This is the only place a password becomes a hash for an existing user, so the
// argon2id parameters are read from one place (10 §3.4).
func (s *Sessions) SetPassword(ctx context.Context, userID, password string, audit *store.AuditEntry) error {
	params, err := LoadArgon2Params(ctx, s.db)
	if err != nil {
		return err
	}
	hash, err := HashPassword(password, params)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := s.db.SetUserPasswordAudited(ctx, userID, hash, audit); err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	s.notifyRevoked("", userID)
	return nil
}
