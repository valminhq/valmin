package store

import (
	"regexp"
	"testing"
)

// Every action is a dotted lowercase name, as the SPA's labels and the audit filter expect.
func TestAuditActionNames(t *testing.T) {
	t.Parallel()
	valid := regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)+$`)
	for _, a := range AuditActions() {
		if !valid.MatchString(a.String()) {
			t.Errorf("audit action %q is not a dotted lowercase name", a)
		}
	}
}

// A second variable cannot take a name another one already holds.
func TestAuditActionDeclaredTwicePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("newAuditAction accepted a name that is already declared")
		}
	}()
	newAuditAction(AuditInstancesStart.String())
}

// An entry that names no action is refused rather than stored with an empty one.
func TestWriteAuditLogRefusesAnEntryWithoutAnAction(t *testing.T) {
	t.Parallel()
	db := open(t)
	if err := db.WriteAuditLog(t.Context(), &AuditEntry{ID: "e1"}); err == nil {
		t.Fatal("WriteAuditLog stored an entry without an action")
	}
	var rows int
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM audit_log`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Errorf("audit rows = %d, want 0", rows)
	}
}
