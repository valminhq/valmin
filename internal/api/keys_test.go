package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/store"
)

const rotatePath = "/api/v1/admin/keys/rotate"

// rotateKeeper is the key material provisionWorld hands the router, so an envelope written
// here is one the daemon can open.
func rotateKeeper(t *testing.T) *crypto.Keeper {
	t.Helper()
	k, err := crypto.NewKeeper(bytes.Repeat([]byte{7}, crypto.MasterKeyLen), []byte("salt"), "1")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// sealPassword seeds one instance whose password is a real envelope under generation one.
func sealPassword(t *testing.T, db *store.DB, k *crypto.Keeper, name string) *store.Instance {
	t.Helper()
	inst := seedStoppedInstance(t, db, name)
	resealPassword(t, db, k, inst.ID)
	return inst
}

// resealPassword rewrites one password under k's current generation.
func resealPassword(t *testing.T, db *store.DB, k *crypto.Keeper, id string) {
	t.Helper()
	envelope, err := k.Encrypt(
		crypto.PurposeInstancePassword, crypto.InstancePasswordLocation(id), []byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instances SET password = ? WHERE id = ?`, envelope, id)
}

func storedPassword(t *testing.T, db *store.DB, id string) string {
	t.Helper()
	var envelope string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT password FROM instances WHERE id = ?`, id).Scan(&envelope); err != nil {
		t.Fatal(err)
	}
	return envelope
}

func activeKeyID(t *testing.T, db *store.DB) string {
	t.Helper()
	var id string
	if _, err := db.KVGet(t.Context(), "active_key_id", &id); err != nil {
		t.Fatal(err)
	}
	return id
}

func rotate(t *testing.T, rt *Server, u *store.User) jobView {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodPost, rotatePath, http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/api/v1/jobs/") {
		t.Errorf("Location = %q, want the job resource", loc)
	}
	var submitted jobView
	decodeInto(t, rec, &submitted)
	return waitJob(t, rt, u, submitted.JobID)
}

// TestRotatingDerivedKeysReSealsEverySecret asserts the contract of 10 §3.3: the write
// generation moves, every encrypted column is rewritten under it, and the plaintext is
// unchanged.
func TestRotatingDerivedKeysReSealsEverySecret(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)
	k := rotateKeeper(t)
	inst := sealPassword(t, db, k, "rotate-me")

	done := rotate(t, rt, admin)
	if done.Status != "succeeded" {
		t.Fatalf("rotation %s: %+v", done.Status, done)
	}
	if id := activeKeyID(t, db); id != "2" {
		t.Errorf("active key id = %q, want 2", id)
	}

	envelope := storedPassword(t, db, inst.ID)
	if !strings.HasPrefix(envelope, "v1.2.") {
		t.Errorf("password envelope is %q, want the v1.2. generation", envelope)
	}
	plaintext, err := k.Decrypt(
		crypto.PurposeInstancePassword, crypto.InstancePasswordLocation(inst.ID), envelope)
	if err != nil {
		t.Fatalf("decrypt the re-sealed password: %v", err)
	}
	if string(plaintext) != "hunter2" {
		t.Errorf("password = %q, want hunter2", plaintext)
	}
	// Q26: an operator who reaches for this after an incident is told what it does not do.
	if done.Message == nil || !strings.Contains(*done.Message, "master key is unchanged") {
		t.Errorf("completion message = %v, want the master-key caveat", done.Message)
	}
}

// TestEveryRotationMintsAGeneration asserts a rotation that finds a row still on an older
// generation publishes a new one anyway, and moves that row onto it.
func TestEveryRotationMintsAGeneration(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)
	k := rotateKeeper(t)
	inst := sealPassword(t, db, k, "swept")

	if done := rotate(t, rt, admin); done.Status != "succeeded" {
		t.Fatalf("first rotation %s: %+v", done.Status, done)
	}

	// A straggler: a row still sealed under generation one.
	resealPassword(t, db, k, inst.ID)

	if done := rotate(t, rt, admin); done.Status != "succeeded" {
		t.Fatalf("second rotation %s: %+v", done.Status, done)
	}
	if id := activeKeyID(t, db); id != "3" {
		t.Errorf("active key id = %q, want 3", id)
	}
	if envelope := storedPassword(t, db, inst.ID); !strings.HasPrefix(envelope, "v1.3.") {
		t.Errorf("straggler envelope is %q, want the v1.3. generation", envelope)
	}
}

// TestARotationIsAuditedAgainstItsJob asserts the entry links the job, so it reads as the job's
// outcome rather than as done the moment it was requested.
func TestARotationIsAuditedAgainstItsJob(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)

	done := rotate(t, rt, admin)
	rows := auditRecordsFor(t, db, "panel.settings")
	if len(rows) != 1 || rows[0].JobID == nil || *rows[0].JobID != done.JobID {
		t.Fatalf("panel.settings entries = %+v, want one linked to job %s", rows, done.JobID)
	}
	if rows[0].Detail == nil || *rows[0].Detail != `{"operation":"key_rotate"}` {
		t.Errorf("detail = %v, want the key_rotate operation", rows[0].Detail)
	}
}
