package store

import (
	"errors"
	"testing"
	"time"
)

func TestCreateAndCountUsers(t *testing.T) {
	t.Parallel()
	db := open(t)

	if n, err := db.CountUsers(t.Context()); err != nil || n != 0 {
		t.Fatalf("CountUsers on an empty panel = %d, %v; want 0, nil", n, err)
	}

	if err := db.CreateUser(t.Context(), "u1", "ada", "hash", RoleAdmin, time.Now()); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if n, err := db.CountUsers(t.Context()); err != nil || n != 1 {
		t.Fatalf("CountUsers = %d, %v; want 1, nil", n, err)
	}
}

// TestCreateUserRejectsADuplicateUsername is the store-level half of 04 §2's
// `users.username` unique constraint: the SQLite error is translated into a sentinel the
// handler can turn into 409 name_taken, rather than a bare 500.
func TestCreateUserRejectsADuplicateUsername(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateUser(t.Context(), "u1", "ada", "hash1", RoleAdmin, time.Now()); err != nil {
		t.Fatal(err)
	}
	err := db.CreateUser(t.Context(), "u2", "ada", "hash2", RoleMember, time.Now())
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("CreateUser on a duplicate username = %v, want ErrUsernameTaken", err)
	}
}

// TestUserForLoginCarriesTheHashUserByIDDoesNot is 11 §9: password_hash never reaches a
// response, and the type system should make that the easy path rather than a discipline.
func TestUserForLoginCarriesTheHashUserByIDDoesNot(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateUser(t.Context(), "u1", "ada", "secret-hash", RoleAdmin, time.Now()); err != nil {
		t.Fatal(err)
	}

	rec, err := db.UserForLogin(t.Context(), "ada")
	if err != nil {
		t.Fatal(err)
	}
	if rec == nil || rec.PasswordHash != "secret-hash" {
		t.Fatalf("UserForLogin = %+v, want the stored hash", rec)
	}

	u, err := db.UserByID(t.Context(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	if u == nil || u.Username != "ada" {
		t.Fatalf("UserByID = %+v, want ada", u)
	}
}

func TestUserForLoginMissingIsNilNotError(t *testing.T) {
	t.Parallel()
	db := open(t)
	rec, err := db.UserForLogin(t.Context(), "nobody")
	if err != nil {
		t.Fatalf("UserForLogin: %v", err)
	}
	if rec != nil {
		t.Errorf("UserForLogin(nobody) = %+v, want nil", rec)
	}
}

func TestListUsersOrdersOldestFirst(t *testing.T) {
	t.Parallel()
	db := open(t)
	now := time.Now()
	if err := db.CreateUser(t.Context(), "u1", "ada", "h", RoleAdmin, now); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateUser(t.Context(), "u2", "bea", "h", RoleMember, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	users, err := db.ListUsers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].Username != "ada" || users[1].Username != "bea" {
		t.Fatalf("ListUsers = %+v, want ada then bea", users)
	}
}

func TestUpdateUserRoleAndDisabled(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateUser(t.Context(), "u1", "ada", "h", RoleMember, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateUserRoleAndDisabled(t.Context(), "u1", RoleAdmin, true); err != nil {
		t.Fatal(err)
	}
	u, err := db.UserByID(t.Context(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != RoleAdmin || !u.Disabled {
		t.Errorf("user = %+v, want admin and disabled", u)
	}

	if err := db.UpdateUserRoleAndDisabled(
		t.Context(),
		"no-such-user",
		RoleAdmin,
		false,
	); !errors.Is(
		err,
		ErrUserNotFound,
	) {
		t.Errorf("update on a missing user = %v, want ErrUserNotFound", err)
	}
}

func TestSetUserPasswordAndByUsername(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateUser(t.Context(), "u1", "ada", "old-hash", RoleAdmin, time.Now()); err != nil {
		t.Fatal(err)
	}

	if err := db.SetUserPassword(t.Context(), "u1", "new-hash"); err != nil {
		t.Fatal(err)
	}
	rec, err := db.UserForLogin(t.Context(), "ada")
	if err != nil || rec.PasswordHash != "new-hash" {
		t.Fatalf("after SetUserPassword: %+v, %v", rec, err)
	}

	// The CLI recovery path (valmind admin reset) resolves by username, with filesystem
	// access standing in for the session a locked-out admin no longer has (09 §6).
	if err := db.SetUserPasswordByUsername(t.Context(), "ada", "cli-hash"); err != nil {
		t.Fatal(err)
	}
	if rec, err := db.UserForLogin(t.Context(), "ada"); err != nil || rec.PasswordHash != "cli-hash" {
		t.Fatalf("after SetUserPasswordByUsername: %+v, %v", rec, err)
	}

	if err := db.SetUserPassword(t.Context(), "no-such-user", "h"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("SetUserPassword on a missing user = %v, want ErrUserNotFound", err)
	}
	if err := db.SetUserPasswordByUsername(t.Context(), "nobody", "h"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("SetUserPasswordByUsername on a missing user = %v, want ErrUserNotFound", err)
	}
}

// TestDeleteUserCascadesSessions holds 10 §4.1's ON DELETE CASCADE: removing a user must
// not orphan their sessions, or a foreign key check that is only asserted (C9) and never
// exercised is a check nobody has proven works.
func TestDeleteUserCascadesSessions(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateUser(t.Context(), "u1", "ada", "h", RoleAdmin, time.Now()); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.CreateSession(t.Context(), &Session{
		ID: "s1", UserID: "u1", CreatedAt: now, LastSeenAt: now,
		IdleExpiresAt: now.Add(time.Hour), AbsoluteExpiresAt: now.Add(24 * time.Hour),
	}, "hash1"); err != nil {
		t.Fatal(err)
	}

	if err := db.DeleteUser(t.Context(), "u1"); err != nil {
		t.Fatal(err)
	}

	s, u, err := db.SessionAndUser(t.Context(), "hash1")
	if err != nil {
		t.Fatal(err)
	}
	if s != nil || u != nil {
		t.Errorf("session survived its user's deletion: session=%+v user=%+v", s, u)
	}

	if err := db.DeleteUser(t.Context(), "no-such-user"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("DeleteUser on a missing user = %v, want ErrUserNotFound", err)
	}
}

func TestDeleteUserForeignKeyPolicy(t *testing.T) {
	t.Parallel()
	db := open(t)
	now := time.Now()
	for _, user := range []struct {
		id, name string
	}{
		{id: "u-doomed", name: "ada"},
		{id: "u-other", name: "bea"},
	} {
		if err := db.CreateUser(t.Context(), user.id, user.name, "h", RoleAdmin, now); err != nil {
			t.Fatal(err)
		}
	}
	instanceID := seedInstance(t, db, "i1", 2456)
	if err := db.CreateGrant(t.Context(), "u-doomed", instanceID, GrantViewer, "[]", "u-other", now); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateGrant(t.Context(), "u-other", instanceID, GrantViewer, "[]", "u-doomed", now); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateInvite(t.Context(), &Invite{
		ID: "issued", CreatedBy: "u-doomed", ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}, "issued-hash", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateInvite(t.Context(), &Invite{
		ID: "redeemed", CreatedBy: "u-other", ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}, "redeemed-hash", "[]"); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.RedeemInvite(t.Context(), "redeemed", "u-doomed", now); err != nil || !ok {
		t.Fatalf("mark invite redeemed: ok=%v err=%v", ok, err)
	}
	if _, err := db.Writer.ExecContext(t.Context(), `
		INSERT INTO scheduled_jobs (id, kind, cron, created_by) VALUES ('schedule', 'backup', '0 3 * * *', 'u-doomed')`); err != nil {
		t.Fatal(err)
	}

	if err := db.DeleteUser(t.Context(), "u-doomed"); err != nil {
		t.Fatal(err)
	}

	if grant, err := db.GrantRecordFor(t.Context(), "u-doomed", instanceID); err != nil || grant != nil {
		t.Errorf("owned grant after deletion = %+v, err %v", grant, err)
	}
	grant, err := db.GrantRecordFor(t.Context(), "u-other", instanceID)
	if err != nil || grant == nil || grant.GrantedBy != nil {
		t.Errorf("attributed grant after deletion = %+v, err %v", grant, err)
	}
	if inv, err := db.InviteByID(t.Context(), "issued"); err != nil || inv != nil {
		t.Errorf("issued invite after deletion = %+v, err %v", inv, err)
	}
	inv, err := db.InviteByID(t.Context(), "redeemed")
	if err != nil || inv == nil || inv.RedeemedBy != nil {
		t.Errorf("redeemed invite history after deletion = %+v, err %v", inv, err)
	}
	var author *string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT created_by FROM scheduled_jobs WHERE id = 'schedule'`).Scan(&author); err != nil {
		t.Fatal(err)
	}
	if author != nil {
		t.Errorf("schedule author after deletion = %v, want nil", *author)
	}
}

func TestCreateGrant(t *testing.T) {
	t.Parallel()
	db := open(t)
	user := seedUser(t, db, "u1")
	instance := seedInstance(t, db, "i1", 2456)
	admin := seedUser(t, db, "u-admin")

	if err := db.CreateGrant(
		t.Context(),
		user,
		instance,
		GrantOperator,
		`["backups.create"]`,
		admin,
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}

	got, err := db.GrantFor(t.Context(), user, instance)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Role != GrantOperator || len(got.Perms) != 1 || got.Perms[0] != "backups.create" {
		t.Errorf("GrantFor = %+v, want operator with backups.create", got)
	}
}

// TestCreateGrantWithNoGrantedBy is the invite-redemption path: the actor at the moment of
// insert is the invite, not a logged-in admin, so granted_by is legitimately absent.
func TestCreateGrantWithNoGrantedBy(t *testing.T) {
	t.Parallel()
	db := open(t)
	user := seedUser(t, db, "u1")
	instance := seedInstance(t, db, "i1", 2456)

	if err := db.CreateGrant(t.Context(), user, instance, GrantViewer, "[]", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := db.GrantFor(t.Context(), user, instance)
	if err != nil || got == nil {
		t.Fatalf("GrantFor: %+v, %v", got, err)
	}
}

func TestUpdateLastLogin(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateUser(t.Context(), "u1", "ada", "h", RoleAdmin, time.Now()); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-time.Hour)
	if err := db.UpdateLastLogin(t.Context(), "u1", stamp); err != nil {
		t.Fatal(err)
	}
	u, err := db.UserByID(t.Context(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	if u.LastLoginAt == nil || u.LastLoginAt.Unix() != stamp.Unix() {
		t.Errorf("last_login_at = %v, want %v", u.LastLoginAt, stamp)
	}
}

// TestBootstrapAdminIsTheOwner is 09 §2: the first-run account carries the flag, and no
// later account does, so the panel always has one admin it refuses to remove.
func TestBootstrapAdminIsTheOwner(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateFirstAdmin(t.Context(), "u1", "ada", "hash", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateUser(t.Context(), "u2", "bea", "hash", RoleAdmin, time.Now()); err != nil {
		t.Fatal(err)
	}

	owner, err := db.UserByID(t.Context(), "u1")
	if err != nil || !owner.Owner {
		t.Fatalf("bootstrap admin owner = %v, %v; want true, nil", owner.Owner, err)
	}
	second, err := db.UserByID(t.Context(), "u2")
	if err != nil || second.Owner {
		t.Fatalf("second admin owner = %v, %v; want false, nil", second.Owner, err)
	}
}

// TestOwnerCannotBeDemotedDisabledOrDeleted is the guard that closes the zero-admin hole.
// It sits inside the transaction that would perform the write, so a caller cannot skip it.
func TestOwnerCannotBeDemotedDisabledOrDeleted(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateFirstAdmin(t.Context(), "u1", "ada", "hash", time.Now()); err != nil {
		t.Fatal(err)
	}
	audit := &AuditEntry{UserID: "u1", Action: AuditUsersUpdate}

	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"demote", func() error { return db.UpdateUserAudited(t.Context(), "u1", RoleMember, false, true, audit) }},
		{"disable", func() error { return db.UpdateUserAudited(t.Context(), "u1", RoleAdmin, true, true, audit) }},
		{"delete", func() error { return db.DeleteUserAudited(t.Context(), "u1", audit) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); !errors.Is(err, ErrOwnerProtected) {
				t.Fatalf("%s the owner = %v, want ErrOwnerProtected", tc.name, err)
			}
			owner, err := db.UserByID(t.Context(), "u1")
			if err != nil || owner == nil {
				t.Fatalf("owner after a refused %s = %v, %v", tc.name, owner, err)
			}
			if owner.Role != RoleAdmin || owner.Disabled {
				t.Fatalf("owner after a refused %s is %s, disabled=%v", tc.name, owner.Role, owner.Disabled)
			}
		})
	}
}

// TestOwnerStaysWritableOtherwise: the guard refuses three specific changes, not every
// write. A password reset on the owner is an ordinary admin action.
func TestOwnerStaysWritableOtherwise(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.CreateFirstAdmin(t.Context(), "u1", "ada", "hash", time.Now()); err != nil {
		t.Fatal(err)
	}
	audit := &AuditEntry{UserID: "u1", Action: AuditUsersPasswordReset}
	if err := db.SetUserPasswordAudited(t.Context(), "u1", "new-hash", audit); err != nil {
		t.Fatalf("resetting the owner's password: %v", err)
	}
	if err := db.UpdateUserAudited(t.Context(), "u1", RoleAdmin, false, false, audit); err != nil {
		t.Fatalf("a no-op update on the owner: %v", err)
	}
}

// Asserts an account made or reset by an administrator is flagged to choose its own password, and
// that the owner's own change, and a recovery from the command line, leave it unflagged.
func TestPasswordChangeRequiredFollowsWhoChoseThePassword(t *testing.T) {
	t.Parallel()
	db := open(t)
	required := func(id string) bool {
		t.Helper()
		u, err := db.UserByID(t.Context(), id)
		if err != nil || u == nil {
			t.Fatalf("load %s: %v %v", id, u, err)
		}
		return u.PasswordChangeRequired
	}

	if err := db.CreateUser(t.Context(), "own", "own", "h", RoleMember, time.Now()); err != nil {
		t.Fatal(err)
	}
	if required("own") {
		t.Error("an account created without an administrator is flagged")
	}
	audit := &AuditEntry{UserID: "own", Action: AuditUsersCreate, Detail: "{}"}
	if err := db.CreateUserAudited(t.Context(), "given", "given", "h", RoleMember, time.Now(), audit); err != nil {
		t.Fatal(err)
	}
	if !required("given") {
		t.Error("an account an administrator created is not flagged")
	}

	if _, err := db.SetUserPasswordKeepingSession(t.Context(), "given", "mine", "", false, &AuditEntry{
		UserID: "given", Action: AuditUsersPasswordChange, Detail: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if required("given") {
		t.Error("choosing a password did not clear the flag")
	}
	if err := db.SetUserPasswordAudited(t.Context(), "given", "issued", &AuditEntry{
		UserID: "own", Action: AuditUsersPasswordReset, Detail: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if !required("given") {
		t.Error("an administrator's reset did not flag the account")
	}
	if err := db.SetUserPasswordByUsername(t.Context(), "given", "recovered"); err != nil {
		t.Fatal(err)
	}
	if required("given") {
		t.Error("a recovery from the command line left the account flagged")
	}

	// Re-hashing a password an account already uses is not choosing one.
	if err := db.SetUserPasswordAudited(t.Context(), "given", "issued-again", &AuditEntry{
		UserID: "own", Action: AuditUsersPasswordReset, Detail: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetUserPassword(t.Context(), "given", "rehashed"); err != nil {
		t.Fatal(err)
	}
	if !required("given") {
		t.Error("re-hashing the issued password cleared the request to replace it")
	}
	if err := db.ClearPasswordChangeRequired(t.Context(), "given"); err != nil {
		t.Fatal(err)
	}
	if required("given") {
		t.Error("ClearPasswordChangeRequired left the flag set")
	}
}
