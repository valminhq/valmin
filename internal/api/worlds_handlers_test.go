package api

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// fwlBytes builds a `.fwl` header in the layout measured in 03 §4.2.
func fwlBytes(version int32, name string) []byte {
	body := make([]byte, 4, 5+len(name))
	binary.LittleEndian.PutUint32(body, uint32(version))
	body = append(body, byte(len(name)))
	body = append(body, name...)
	out := make([]byte, 4, 4+len(body))
	binary.LittleEndian.PutUint32(out, uint32(len(body)))
	return append(out, body...)
}

func dbBytes() []byte { return []byte(strings.Repeat("world save data ", 200)) }

// uploadRequest builds a multipart POST carrying the named files.
func uploadRequest(t *testing.T, target string, files map[string][]byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for name, content := range files {
		part, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func zipOf(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const importPath = "/api/v1/instances/inst-a/worlds/import"

func worldsDirOf(t *testing.T, db *store.DB) string {
	t.Helper()
	return filepath.Join(dataDirOf(t, db), "worlds")
}

func worldsDirOfID(t *testing.T, db *store.DB, id string) string {
	t.Helper()
	return filepath.Join(dataDirOfID(t, db, id), "worlds")
}

// seedExistingWorld puts inst-a's world, World, in place so rule 6's snapshot has something
// to protect.
func seedExistingWorld(t *testing.T, db *store.DB) {
	t.Helper()
	const worldName = "World"
	dir := filepath.Join(worldsDirOf(t, db), "worlds_local")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, worldName+".db"), []byte("THE ORIGINAL WORLD"), 0o664); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, worldName+".fwl"), fwlBytes(34, worldName), 0o664); err != nil {
		t.Fatal(err)
	}
}

// TestImportInstallsThePairUnderTheInstancesWorldName is the happy path, and it asserts the
// rename: `-world` names the *file basename* (03 §1.3), so a world that keeps the uploader's
// name is a world the server never opens.
func TestImportInstallsThePairUnderTheInstancesWorldName(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{
		"Uploaded.db":  dbBytes(),
		"Uploaded.fwl": fwlBytes(37, "Uploaded"),
	}))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("import = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("import job = %+v", final)
	}

	// The instance's world is "World" (seedInstance), not "Uploaded".
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	for _, ext := range []string{".db", ".fwl"} {
		if _, err := os.Stat(filepath.Join(local, "World"+ext)); err != nil {
			t.Errorf("World%s was not installed: %v", ext, err)
		}
		if _, err := os.Stat(filepath.Join(local, "Uploaded"+ext)); err == nil {
			t.Errorf("Uploaded%s was left under the uploader's name", ext)
		}
	}
}

// TestImportRefusesALoneDB is 03 §4.1 rule 1 and the plan's own acceptance criterion:
// nothing is written, and the job says which half is missing.
func TestImportRefusesALoneDB(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedExistingWorld(t, db)

	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{"Lonely.db": dbBytes()}))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("import = %d, want 202 — validation happens in the job (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "failed" {
		t.Fatalf("job = %+v, want failed", final)
	}

	original, err := os.ReadFile(filepath.Join(worldsDirOf(t, db), "worlds_local", "World.db"))
	if err != nil || string(original) != "THE ORIGINAL WORLD" {
		t.Errorf("the existing world was touched by a rejected import: %q, %v", original, err)
	}
}

// TestImportAcceptsAZipAndIgnoresItsPaths is the zip half of rule 1 plus B5. The entry
// named ../../etc/passwd is not "rejected" by a path check — no path from the archive is
// ever used, so it stages as a basename that then fails to be a world file. Structural, not
// vigilant.
func TestImportAcceptsAZipAndIgnoresItsPaths(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	archive := zipOf(t, map[string][]byte{
		"Valheim/worlds_local/Zipped.db":  dbBytes(),
		"Valheim/worlds_local/Zipped.fwl": fwlBytes(37, "Zipped"),
		"../../../etc/passwd":             []byte("root:x:0:0::/root:/bin/sh"),
	})
	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{"backup.zip": archive}))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("zip import = %+v", final)
	}

	if _, err := os.Stat(filepath.Join(worldsDirOf(t, db), "worlds_local", "World.db")); err != nil {
		t.Errorf("the zipped world was not installed: %v", err)
	}
	if _, err := os.Stat("/etc/passwd.imported"); err == nil {
		t.Fatal("a zip entry escaped the staging directory")
	}
}

// TestImportSnapshotsTheExistingWorldFirst is 03 §4.1 rule 6: the world that was there is
// recoverable, and the catalogue row says so.
func TestImportSnapshotsTheExistingWorldFirst(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedExistingWorld(t, db)

	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{
		"New.db": dbBytes(), "New.fwl": fwlBytes(37, "New"),
	}))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("import = %+v", final)
	}

	var trigger, consistent, path string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT trigger, consistent, path FROM backups WHERE instance_id = 'inst-a'`,
	).Scan(&trigger, &consistent, &path); err != nil {
		t.Fatalf("no pre-import backup row: %v", err)
	}
	if trigger != store.TriggerPreImport {
		t.Errorf("trigger = %q, want %q", trigger, store.TriggerPreImport)
	}
	if consistent != "1" && consistent != "true" {
		t.Errorf("consistent = %q, want true — the instance was stopped", consistent)
	}

	// The archive must actually contain the world it replaced, or the row is a lie.
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("archive named by the row is missing: %v", err)
	}
	if !bytes.Contains(body, []byte{0x1f, 0x8b}) {
		t.Error("archive is not gzip")
	}
	if len(body) == 0 {
		t.Error("archive is empty")
	}
}

// TestImportOffersUndoOnlyWhenTheServersWorldWasArchived covers save folders that hold files
// but not the server's own world: the archive is kept, but it is not the job's snapshot, since
// restoring it would fail verification.
func TestImportOffersUndoOnlyWhenTheServersWorldWasArchived(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string][]byte
		undo  bool
	}{
		{name: "the server's world", files: map[string][]byte{
			"worlds_local/World.db": dbBytes(), "worlds_local/World.fwl": fwlBytes(34, "World"),
		}, undo: true},
		{name: "only player lists", files: map[string][]byte{"adminlist.txt": []byte("76561198000000000\n")}},
		{name: "only another world", files: map[string][]byte{
			"worlds_local/Midgard.db": dbBytes(), "worlds_local/Midgard.fwl": fwlBytes(34, "Midgard"),
		}},
		{name: "half the server's world", files: map[string][]byte{"worlds_local/World.db": dbBytes()}},
		{name: "a truncated world", files: map[string][]byte{
			"worlds_local/World.db": {}, "worlds_local/World.fwl": fwlBytes(34, "World"),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			for rel, data := range tt.files {
				path := filepath.Join(worldsDirOf(t, db), rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o775); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0o664); err != nil {
					t.Fatal(err)
				}
			}

			rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{
				"New.db": dbBytes(), "New.fwl": fwlBytes(37, "New"),
			}))
			var stub jobView
			decodeInto(t, rec, &stub)
			final := waitJob(t, rt, admin, stub.JobID)
			if final.Status != "succeeded" {
				t.Fatalf("import = %s / %s", final.Status, deref(final.Error))
			}

			var archived int
			if err := db.Reader.QueryRowContext(t.Context(),
				`SELECT COUNT(*) FROM backups WHERE instance_id = 'inst-a' AND trigger = ?`,
				store.TriggerPreImport).Scan(&archived); err != nil {
				t.Fatal(err)
			}
			if archived != 1 {
				t.Errorf("pre-import archives = %d, want 1", archived)
			}
			if got := final.SnapshotBackupID != nil; got != tt.undo {
				t.Errorf("job snapshot recorded = %v, want %v", got, tt.undo)
			}
		})
	}
}

// TestImportAgainstARunningInstanceIsRefused is C19 — and it is the orphaned acceptance
// criterion, finally testable now that a mod-shaped endpoint exists.
func TestImportAgainstARunningInstanceIsRefused(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "running")

	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{
		"New.db": dbBytes(), "New.fwl": fwlBytes(37, "New"),
	}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("import against running = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "instance_must_be_stopped") {
		t.Errorf("code = %s, want instance_must_be_stopped", rec.Body)
	}
	if c := fake.Get(containerID); c == nil || !c.Running {
		t.Error("the container was stopped by a refused import — C19 forbids an implicit stop")
	}
}

// TestImportRefusesTheEnginesOwnBackupVariant is rule 5 end to end, with the opt-out.
func TestImportRefusesTheEnginesOwnBackupVariant(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	files := map[string][]byte{
		"NewWorld_backup_auto-20240517230012.db":  dbBytes(),
		"NewWorld_backup_auto-20240517230012.fwl": fwlBytes(34, "NewWorld"),
	}
	rec := as(rt, admin, uploadRequest(t, importPath, files))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "failed" {
		t.Errorf("a rolling backup was imported without being picked: %+v", final)
	}

	rec = as(rt, admin, uploadRequest(t, importPath+"?allow_backup_variant=true", files))
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Errorf("an explicitly picked backup was still refused: %+v", final)
	}
}

// TestImportLeavesNoStagingBehind is 12 §9.4: partial staging is deleted, on both paths.
func TestImportLeavesNoStagingBehind(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	staging := filepath.Join(rt.instances.Cfg.Data.Root, "staging")

	for _, files := range []map[string][]byte{
		{"Good.db": dbBytes(), "Good.fwl": fwlBytes(37, "Good")},
		{"Lonely.db": dbBytes()},
	} {
		rec := as(rt, admin, uploadRequest(t, importPath, files))
		var stub jobView
		decodeInto(t, rec, &stub)
		waitJob(t, rt, admin, stub.JobID)
	}

	entries, err := os.ReadDir(staging)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("staging still holds %v", names)
	}
}

// TestImportRejectsANonMultipartBody — the endpoint streams, so it has no other shape.
func TestImportRejectsANonMultipartBody(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	req := httptest.NewRequest(http.MethodPost, importPath, strings.NewReader(`{"world":"nope"}`))
	req.Header.Set("Content-Type", "application/json")
	if rec := as(rt, admin, req); rec.Code != http.StatusBadRequest {
		t.Errorf("json body = %d, want 400 (%s)", rec.Code, rec.Body)
	}
}

// Asserts an upload past the cap is refused rather than written as a prefix. io.Copy over an
// io.LimitReader stops at the limit and reports success, so the cap has to be tested by
// reading one byte past it (11 §8.3).
func TestAnOversizedUploadIsRefusedNotTruncated(t *testing.T) {
	t.Parallel()
	const limit = 64
	dir := t.TempDir()

	over := filepath.Join(dir, "Over.db")
	err := writeStaged(bytes.NewReader(bytes.Repeat([]byte("x"), limit+1)), over, limit)
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != errcode.PayloadTooLarge {
		t.Fatalf("writeStaged past the cap = %v, want payload_too_large", err)
	}

	// Exactly at the cap is the largest thing that is not over it, and must land whole.
	at := filepath.Join(dir, "At.db")
	if err := writeStaged(bytes.NewReader(bytes.Repeat([]byte("x"), limit)), at, limit); err != nil {
		t.Fatalf("writeStaged at the cap = %v, want it accepted", err)
	}
	info, err := os.Stat(at)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != limit {
		t.Errorf("a file at the cap landed as %d bytes, want %d", info.Size(), limit)
	}
}

// Asserts a read failure is not reported as an oversized upload: a disk or network error
// answered with 413 sends the operator looking for a file size that was never the problem.
func TestAFailedUploadReadIsNotReportedAsTooLarge(t *testing.T) {
	t.Parallel()
	err := writeStaged(iotest.ErrReader(io.ErrUnexpectedEOF), filepath.Join(t.TempDir(), "x.db"), 1<<20)
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != errcode.Internal {
		t.Errorf("writeStaged over a broken reader = %v, want internal", err)
	}
}

func TestImportUploadEnforcesAggregateByteLimit(t *testing.T) {
	t.Parallel()
	const limit = 10
	request := uploadRequest(t, importPath, map[string][]byte{
		"World.db":  bytes.Repeat([]byte("d"), 6),
		"World.fwl": bytes.Repeat([]byte("f"), 6),
	})
	err := stageUploadWithLimits(request, t.TempDir(), limit, uploadEntryLimit)
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != errcode.PayloadTooLarge {
		t.Fatalf("stageUploadWithLimits total above %d = %v, want payload_too_large", limit, err)
	}
}

func TestImportUploadEnforcesEntryLimit(t *testing.T) {
	t.Parallel()
	request := uploadRequest(t, importPath, map[string][]byte{
		"One.db": []byte("1"), "One.fwl": []byte("2"), "Two.db": []byte("3"),
	})
	err := stageUploadWithLimits(request, t.TempDir(), 1<<20, 2)
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != errcode.PayloadTooLarge {
		t.Fatalf("stageUploadWithLimits past entry cap = %v, want payload_too_large", err)
	}
}

// oneZeroUpload is a 1.0 world as it leaves a user's machine: a directory named after the
// world, holding the generation's two halves beside the chunk files that carry most of it
// (evidence/world-format-1.0-2026-09-14.md). The names are what a browser sends for a folder
// upload and what a zip of that folder carries.
func oneZeroUpload(world string) map[string][]byte {
	return map[string][]byte{
		world + "/_main.17.db2":      dbBytes(),
		world + "/_main.17.fwl2":     fwlBytes(41, world),
		world + "/_main.17.chunks":   []byte("chunk index"),
		world + "/_main.17.ok":       {0x29, 0, 0, 0},
		world + "/20_20__1_9.chunk":  []byte(strings.Repeat("chunk ", 200)),
		world + "/00_00__0_12.chunk": []byte(strings.Repeat("chunk ", 50)),
	}
}

// A 1.0 world is a directory and its name is the world's name, so an import that flattened
// uploads to basenames threw away the only record of which world it was. It lands under the
// name this instance loads, with its own file names kept: the save counter in `_main.<gen>.*`
// is the game's (ADR-180).
func TestImportInstallsAOneZeroWorld(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	rec := as(rt, admin, uploadRequest(t, importPath, oneZeroUpload("Worild1")))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("import = %s / %s", final.Status, deref(final.Error))
	}

	// "World" is what the seeded instance is configured to load, so the directory is renamed
	// to it and the files inside are not.
	dir := filepath.Join(worldsDirOf(t, db), "worlds_local", "World")
	for _, name := range []string{
		"_main.17.db2", "_main.17.fwl2", "_main.17.chunks",
		"_main.17.ok", "20_20__1_9.chunk", "00_00__0_12.chunk",
	} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was not installed: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(worldsDirOf(t, db), "worlds_local", "Worild1")); err == nil {
		t.Error("the world was installed under its uploaded name rather than the instance's")
	}
}

// The same world as a zip of the folder, which is what a user on Windows will reach for.
func TestImportInstallsAOneZeroWorldFromAZip(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	entries := map[string][]byte{"screenshot.png": []byte("not a world")}
	for name, content := range oneZeroUpload("Worild1") {
		entries["Valheim/worlds_local/"+name] = content
	}
	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{"save.zip": zipOf(t, entries)}))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("zip import = %+v", final)
	}

	dir := filepath.Join(worldsDirOf(t, db), "worlds_local", "World")
	if _, err := os.Stat(filepath.Join(dir, "_main.17.db2")); err != nil {
		t.Errorf("the zipped 1.0 world was not installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "screenshot.png")); err == nil {
		t.Error("a file that is not part of a world was installed")
	}
}

// A 1.0 world's file names carry a save counter, so writing one over another of the same name
// would leave two generations in one directory and the game would load whichever it preferred
// — a world that is neither. The import publishes by the same two renames a restore uses, so
// what is there afterwards is exactly the world that was uploaded (ADR-180).
func TestImportingAOneZeroWorldLeavesNoTraceOfTheOldOne(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	existing := filepath.Join(worldsDirOf(t, db), "worlds_local", "World")
	if err := os.MkdirAll(existing, 0o775); err != nil {
		t.Fatal(err)
	}
	// A later generation than the upload carries, which is the case that matters: left
	// behind, it is the one the game would read.
	for _, name := range []string{"_main.99.db2", "_main.99.fwl2", "ff_ff__9_9.chunk"} {
		if err := os.WriteFile(filepath.Join(existing, name), []byte("THE OLD WORLD"), 0o664); err != nil {
			t.Fatal(err)
		}
	}

	rec := as(rt, admin, uploadRequest(t, importPath, oneZeroUpload("Worild1")))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("import = %+v", final)
	}

	for _, name := range []string{"_main.99.db2", "_main.99.fwl2", "ff_ff__9_9.chunk"} {
		if _, err := os.Stat(filepath.Join(existing, name)); err == nil {
			t.Errorf("%s from the replaced world survived the import", name)
		}
	}
	if _, err := os.Stat(filepath.Join(existing, "_main.17.db2")); err != nil {
		t.Errorf("the imported world is not there: %v", err)
	}
}

// TestImportReplacesTheWorldInEitherFormat asserts an import leaves one copy of the server's world
// whatever format each has, and that the backup taken first still holds the replaced one. Given
// both, the game opens the copy with the highest save number at a later start.
func TestImportReplacesTheWorldInEitherFormat(t *testing.T) {
	t.Parallel()
	pair := map[string][]byte{"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old")}
	for _, tc := range []struct {
		name   string
		seed   func(t *testing.T, db *store.DB)
		upload map[string][]byte
		want   []string
		backup string
	}{
		{
			"an older pair over a 1.0 folder",
			func(t *testing.T, db *store.DB) {
				t.Helper()
				writeWorldDir(t, filepath.Join(worldsDirOf(t, db), "worlds_local", "World"), 99, "")
			},
			pair,
			[]string{"World.db", "World.fwl"},
			"worlds_local/World/_main.99.db2",
		},
		{
			"a 1.0 folder over an older pair",
			func(t *testing.T, db *store.DB) {
				t.Helper()
				seedExistingWorld(t, db)
				local := filepath.Join(worldsDirOf(t, db), "worlds_local")
				if err := os.WriteFile(filepath.Join(local, "World.db.old"), dbBytes(), 0o664); err != nil {
					t.Fatal(err)
				}
			},
			oneZeroUpload("Old"),
			[]string{"World"},
			"worlds_local/World.db",
		},
		{
			"an older pair over another",
			func(t *testing.T, db *store.DB) {
				t.Helper()
				seedExistingWorld(t, db)
				local := filepath.Join(worldsDirOf(t, db), "worlds_local")
				for _, name := range []string{"World.db.old", "World.fwl.old"} {
					if err := os.WriteFile(filepath.Join(local, name), dbBytes(), 0o664); err != nil {
						t.Fatal(err)
					}
				}
			},
			pair,
			[]string{"World.db", "World.fwl"},
			"worlds_local/World.db",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			tc.seed(t, db)
			local := filepath.Join(worldsDirOf(t, db), "worlds_local")
			writeWorldDir(t, filepath.Join(local, "Neighbour"), 3, "")

			rec := as(rt, admin, uploadRequest(t, importPath, tc.upload))
			var stub jobView
			decodeInto(t, rec, &stub)
			if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
				t.Fatalf("import = %+v", final)
			}

			want := append([]string{"Neighbour"}, tc.want...)
			if got := namesIn(t, local); !slices.Equal(got, want) {
				t.Errorf("worlds_local holds %v, want %v", got, want)
			}
			if held := archivedNames(t, db); !slices.Contains(held, tc.backup) {
				t.Errorf("the pre-import backup holds %v, not the replaced %s", held, tc.backup)
			}
		})
	}
}

// TestDeletingAWorldRemovesBothFormats asserts no copy of a deleted world is left for the next start
// to open.
func TestDeletingAWorldRemovesBothFormats(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedExistingWorld(t, db)
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "World"), 99, "")

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a/worlds/World", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("delete = %+v", final)
	}
	if left := namesIn(t, local); len(left) != 0 {
		t.Errorf("worlds_local still holds %v", left)
	}
}

// TestAFailedImportKeepsItsBackup asserts the backup taken before an import is in the list even when
// the world could not be installed.
func TestAFailedImportKeepsItsBackup(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "World"), 99, "")
	blockPair(t, local)

	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{
		"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old"),
	}))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "failed" {
		t.Fatalf("import = %+v, want failed", final)
	}
	if held := archivedNames(t, db); !slices.Contains(held, "worlds_local/World/_main.99.db2") {
		t.Errorf("the pre-import backup holds %v, not the world that was there", held)
	}
	if _, err := os.Stat(filepath.Join(local, "World", "_main.99.db2")); err != nil {
		t.Errorf("the world a failed import should leave alone is gone: %v", err)
	}
}

// blockPair puts a folder where the pair's .db file goes, which can be neither replaced nor removed as
// a file.
func blockPair(t *testing.T, local string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(local, "World.db", "in the way"), 0o775); err != nil {
		t.Fatal(err)
	}
}

// TestAFailedDeleteKeepsItsBackup asserts a delete that stops halfway still lists the backup that
// holds what it had removed by then.
func TestAFailedDeleteKeepsItsBackup(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "World"), 99, "")
	blockPair(t, local)

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a/worlds/World", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "failed" {
		t.Fatalf("delete = %+v, want failed", final)
	}
	if held := archivedNames(t, db); !slices.Contains(held, "worlds_local/World/_main.99.db2") {
		t.Errorf("the backup holds %v, not the deleted world", held)
	}
}

// TestAnImportThatCannotRemoveTheOldWorldSaysSo asserts a world that was imported counts as the
// server's world, never played, when the one it replaced could not be removed.
func TestAnImportThatCannotRemoveTheOldWorldSaysSo(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	blockPair(t, local)
	writeWorldDir(t, filepath.Join(local, "World"), 99, "")
	seed(t, db, `UPDATE instances SET world_game_build = '100' WHERE id = 'inst-a'`)

	rec := as(rt, admin, uploadRequest(t, importPath, oneZeroUpload("Old")))
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "failed" || final.Error == nil ||
		!strings.HasPrefix(*final.Error, "the world was imported, but") {
		t.Fatalf("import = %+v, want a failure that says the world was imported", final)
	}
	if _, err := os.Stat(filepath.Join(local, "World", "_main.17.db2")); err != nil {
		t.Errorf("the imported world is not there: %v", err)
	}
	if got, err := db.WorldPlayed(t.Context(), "inst-a"); err != nil || got.GameBuild != "" {
		t.Errorf("the imported world's build = %q, %v, want unknown", got.GameBuild, err)
	}
	if held := archivedNames(t, db); !slices.Contains(held, "worlds_local/World/_main.99.db2") {
		t.Errorf("the backup holds %v, not the replaced world", held)
	}
}

// startedOnce reports the server as running from the moment path exists.
type startedOnce struct {
	runtime.Runtime
	path string
}

func (r *startedOnce) Inspect(ctx context.Context, id string) (runtime.Container, error) {
	c, err := r.Runtime.Inspect(ctx, id)
	if _, statErr := os.Stat(r.path); statErr == nil {
		c.Running = true
	}
	return c, err
}

// TestAnImportNeverRemovesTheWorldOfARunningServer asserts a server started outside the panel while
// the import copies its files keeps the world it may have opened.
func TestAnImportNeverRemovesTheWorldOfARunningServer(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "World"), 99, "")
	worlds := rt.instances.ctl.Worlds
	worlds.Runtime = &startedOnce{Runtime: worlds.Runtime, path: filepath.Join(local, "World.db")}

	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{
		"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old"),
	}))
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "failed" || final.ErrorCode == nil || *final.ErrorCode != "instance_must_be_stopped" {
		t.Errorf("import = %+v, want instance_must_be_stopped", final)
	}
	if _, err := os.Stat(filepath.Join(local, "World", "_main.99.db2")); err != nil {
		t.Errorf("the world of the running server is gone: %v", err)
	}
}

// TestAnImportRefusesAWorldNameThatIsAPath asserts a server whose world name is not one file name is
// refused before anything is written.
func TestAnImportRefusesAWorldNameThatIsAPath(t *testing.T) {
	t.Parallel()
	for format, upload := range map[string]map[string][]byte{
		"pair":   {"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old")},
		"folder": oneZeroUpload("Old"),
	} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			seedExistingWorld(t, db)
			seed(t, db, `UPDATE instances SET world_name = 'a/b' WHERE id = 'inst-a'`)

			rec := as(rt, admin, uploadRequest(t, importPath, upload))
			var stub jobView
			decodeInto(t, rec, &stub)
			if final := waitJob(t, rt, admin, stub.JobID); final.Status != "failed" {
				t.Errorf("import = %+v, want failed", final)
			}
			local := filepath.Join(worldsDirOf(t, db), "worlds_local")
			if got, want := namesIn(t, local), []string{"World.db", "World.fwl"}; !slices.Equal(got, want) {
				t.Errorf("worlds_local holds %v, want %v", got, want)
			}
		})
	}
}

// namesIn lists dir's entries, sorted.
func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// archivedNames lists the files in the only catalogued backup of inst-a.
func archivedNames(t *testing.T, db *store.DB) []string {
	t.Helper()
	var path string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT path FROM backups WHERE instance_id = 'inst-a'`).Scan(&path); err != nil {
		t.Fatalf("no backup row: %v", err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tr := tar.NewReader(gz); ; {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			names = append(names, hdr.Name)
		}
	}
}

// TestRestoreAGameBackupFromDisk is the operator's own use of 03 §4.1 rule 5: the game keeps
// rolling saves beside the live world, and rolling back to one should not require downloading
// it and uploading it again.
func TestRestoreAGameBackupFromDisk(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")

	// The live world the instance loads, and one of the game's own backups of it holding
	// different bytes, in 1.0's directory layout.
	writeWorldDir(t, filepath.Join(local, "World"), 22, "current world")
	auto := "World_backup_auto-20260914-081726"
	writeWorldDir(t, filepath.Join(local, auto), 14, "older world")

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost,
		"/api/v1/instances/inst-a/worlds/"+auto+"/restore", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("restore = %s / %s", final.Status, deref(final.Error))
	}

	// The backup's bytes are now the live world, under the name the instance loads.
	got, err := os.ReadFile(filepath.Join(local, "World", "_main.14.db2"))
	if err != nil {
		t.Fatalf("the backup was not installed as the live world: %v", err)
	}
	if !bytes.HasSuffix(got, []byte("older world")) {
		t.Error("_main.14.db2 does not carry the backup's bytes")
	}
	if _, err := os.Stat(filepath.Join(local, "World", "_main.22.db2")); err == nil {
		t.Error("the replaced world's files are still there: the install was not a swap")
	}
	// The backup itself is left alone, so the operator can roll back again.
	if _, err := os.Stat(filepath.Join(local, auto, "_main.14.db2")); err != nil {
		t.Errorf("restoring consumed the game's backup: %v", err)
	}
}

// TestRestoreAGameBackupOnARunningServer asserts a game backup restored with "stop" stops the
// running server, installs the backup and starts the server again, as one stop_and_restore job;
// without "stop" it is refused, and a name that is not there is a 404 before anything stops.
func TestRestoreAGameBackupOnARunningServer(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "running")
	savesOnStop(fake)
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "World"), 22, "current world")
	auto := "World_backup_auto-20260914-081726"
	writeWorldDir(t, filepath.Join(local, auto), 14, "older world")
	path := "/api/v1/instances/inst-a/worlds/" + auto + "/restore"

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, path, http.NoBody))
	if rec.Code != http.StatusConflict || errCode(t, rec) != "instance_must_be_stopped" {
		t.Errorf("without stop = %d %s, want 409 instance_must_be_stopped", rec.Code, rec.Body)
	}
	rec = as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/worlds/Nope/restore",
		jsonBody(t, map[string]any{"stop": true})))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown world = %d %s, want 404", rec.Code, rec.Body)
	}

	rec = as(rt, admin, httptest.NewRequest(http.MethodPost, path,
		jsonBody(t, map[string]any{"stop": true, "start": true})))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if stub.Kind != "stop_and_restore" {
		t.Errorf("kind = %q, want stop_and_restore", stub.Kind)
	}
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("stop_and_restore = %s / %s", final.Status, deref(final.Error))
	}
	got, err := os.ReadFile(filepath.Join(local, "World", "_main.14.db2"))
	if err != nil || !bytes.HasSuffix(got, []byte("older world")) {
		t.Errorf("the backup is not the live world: %v", err)
	}
	if got := stateOf(t, db); got != "running" {
		t.Errorf("state = %q, want running", got)
	}
}

// A name that is not a world in this instance's savedir is a 404, and nothing is touched. The
// lookup is an exact key into the scan, so a traversal attempt cannot match a world.
func TestRestoreFromDiskRefusesAWorldThatIsNotThere(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	writeWorldDir(t, filepath.Join(worldsDirOf(t, db), "worlds_local", "World"), 22, "current world")

	for _, name := range []string{"Nope", "..%2f..%2fetc"} {
		rec := as(rt, admin, httptest.NewRequest(http.MethodPost,
			"/api/v1/instances/inst-a/worlds/"+name+"/restore", http.NoBody))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 (%s)", name, rec.Code, rec.Body)
		}
	}
}

// TestDeleteTheLoadedWorldResetsTheServer: removing the world an instance loads is the
// supported way to start over, and the savedir is archived first so it is undoable.
func TestDeleteTheLoadedWorldResetsTheServer(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "World"), 22, "current world")

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete,
		"/api/v1/instances/inst-a/worlds/World", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("delete = %s / %s", final.Status, deref(final.Error))
	}

	if _, err := os.Stat(filepath.Join(local, "World")); !os.IsNotExist(err) {
		t.Errorf("the world directory is still there: %v", err)
	}
	backups, err := db.ListBackups(t.Context(), "inst-a", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("catalogued %d backups, want the one taken before the delete", len(backups))
	}
}

// A pre-1.0 pair takes its `.old` fallbacks with it: those classify as no world at all, so
// leaving them behind leaves the deleted world's bytes on disk under names nothing lists.
func TestDeleteAPairTakesItsFallbacks(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	if err := os.MkdirAll(local, 0o775); err != nil {
		t.Fatal(err)
	}
	names := []string{"World.db", "World.fwl", "World.db.old", "World.fwl.old"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(local, name), dbBytes(), 0o664); err != nil {
			t.Fatal(err)
		}
	}
	// A second world, which the delete must leave alone.
	if err := os.WriteFile(filepath.Join(local, "Midgard.db"), dbBytes(), 0o664); err != nil {
		t.Fatal(err)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete,
		"/api/v1/instances/inst-a/worlds/World", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("delete = %s / %s", final.Status, deref(final.Error))
	}

	for _, name := range names {
		if _, err := os.Stat(filepath.Join(local, name)); !os.IsNotExist(err) {
			t.Errorf("%s survived the delete: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(local, "Midgard.db")); err != nil {
		t.Errorf("another world was removed too: %v", err)
	}
}

// A name that is not a world in this instance's savedir is a 404, and a running instance is
// refused before anything is touched (C19).
func TestDeleteWorldRefusesWhatItCannotName(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "World"), 22, "current world")

	for _, name := range []string{"Nope", "..%2f..%2fetc"} {
		rec := as(rt, admin, httptest.NewRequest(http.MethodDelete,
			"/api/v1/instances/inst-a/worlds/"+name, http.NoBody))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 (%s)", name, rec.Code, rec.Body)
		}
	}

	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete,
		"/api/v1/instances/inst-a/worlds/World", http.NoBody))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 on a running instance (%s)", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(local, "World")); err != nil {
		t.Errorf("the world was touched anyway: %v", err)
	}
}

// Asserts import, rollback and delete refuse a server Docker has running while its row still
// says stopped: the job fails with instance_must_be_stopped, the savedir is byte-identical,
// and no archive of the live world is catalogued as consistent.
func TestWorldWritesRefuseAServerRunningInDocker(t *testing.T) {
	t.Parallel()
	const auto = "World_backup_auto-20260914-081726"
	cases := []struct {
		name string
		req  func(t *testing.T) *http.Request
	}{
		{"import", func(t *testing.T) *http.Request {
			return uploadRequest(t, importPath, map[string][]byte{
				"New.db": dbBytes(), "New.fwl": fwlBytes(37, "New"),
			})
		}},
		{"rollback", func(*testing.T) *http.Request {
			return httptest.NewRequest(http.MethodPost,
				"/api/v1/instances/inst-a/worlds/"+auto+"/restore", http.NoBody)
		}},
		{"delete", func(*testing.T) *http.Request {
			return httptest.NewRequest(http.MethodDelete,
				"/api/v1/instances/inst-a/worlds/World", http.NoBody)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, db, fake, admin, _ := lifecycleWorld(t)
			containerID := seedInstance(t, rt, db, fake, "stopped")
			local := filepath.Join(worldsDirOf(t, db), "worlds_local")
			writeWorldDir(t, filepath.Join(local, "World"), 22, "current world")
			writeWorldDir(t, filepath.Join(local, auto), 14, "older world")
			before := fileTree(t, local)
			// Started behind the panel's back: the row still reads `stopped`.
			if err := fake.Start(t.Context(), containerID); err != nil {
				t.Fatal(err)
			}

			rec := as(rt, admin, tc.req(t))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
			}
			var stub jobView
			decodeInto(t, rec, &stub)
			final := waitJob(t, rt, admin, stub.JobID)
			if final.Status != "failed" {
				t.Fatalf("job = %s, want failed: it wrote under a running server", final.Status)
			}
			if final.ErrorCode == nil || *final.ErrorCode != errcode.InstanceMustBeStopped.String() {
				t.Errorf("error_code = %q, want instance_must_be_stopped", deref(final.ErrorCode))
			}
			if after := fileTree(t, local); after != before {
				t.Error("the savedir changed while the server was running")
			}
			backups, err := db.ListBackups(t.Context(), "inst-a", "", "", 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(backups) != 0 {
				t.Errorf("catalogued %d archives of a live world, want none", len(backups))
			}
		})
	}
}

// Asserts installing a 1.0 world asks Docker again after staging and before the swap: a server
// started while the upload was copied in fails the install with instance.ErrServerRunning, the live world
// stays where it is and the staging is gone.
func TestInstallWorldRefusesAServerStartedDuringStaging(t *testing.T) {
	t.Parallel()
	rt, db, fake, _, _ := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "World"), 22, "current world")
	before := fileTree(t, local)

	staging := t.TempDir()
	writeWorldDir(t, filepath.Join(staging, "New"), 30, "imported world")
	world, violations := instance.ValidateImport(staging, false)
	if len(violations) > 0 {
		t.Fatalf("ValidateImport: %v", violations)
	}
	inst, err := db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil || inst == nil {
		t.Fatalf("read instance: %v", err)
	}
	// Started behind the panel's back after the snapshot: the row still reads `stopped`.
	if err := fake.Start(t.Context(), containerID); err != nil {
		t.Fatal(err)
	}

	err = rt.instances.ctl.Worlds.InstallWorld(t.Context(), inst, world, staging)
	if !errors.Is(err, instance.ErrServerRunning) {
		t.Fatalf("installWorld = %v, want instance.ErrServerRunning", err)
	}
	if after := fileTree(t, local); after != before {
		t.Error("the savedir changed while the server was running")
	}
}

// writeWorldDir lays out one world in 1.0's directory layout (03 §4, ADR-179).
func writeWorldDir(t *testing.T, dir string, gen int, data string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		fmt.Sprintf("_main.%d.db2", gen):    append(dbBytes(), data...),
		fmt.Sprintf("_main.%d.fwl2", gen):   fwlBytes(41, filepath.Base(dir)),
		fmt.Sprintf("_main.%d.chunks", gen): []byte("chunk index"),
		fmt.Sprintf("_main.%d.ok", gen):     {0x29, 0, 0, 0},
		"20_20__1_9.chunk":                  []byte(strings.Repeat("chunk ", 200)),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o664); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAnUnplayedWorldHasNoGameBuild asserts that importing over the server's world and deleting it
// each forget the build it was played with, since no build the panel knows played the next one.
func TestAnUnplayedWorldHasNoGameBuild(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedExistingWorld(t, db)
	for _, step := range []struct {
		name string
		req  *http.Request
	}{
		{"import", uploadRequest(t, importPath, map[string][]byte{
			"Uploaded.db":  dbBytes(),
			"Uploaded.fwl": fwlBytes(37, "Uploaded"),
		})},
		{"delete", httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a/worlds/World", http.NoBody)},
	} {
		seed(t, db, `UPDATE instances SET world_game_build = '100' WHERE id = 'inst-a'`)
		rec := as(rt, admin, step.req)
		var accepted jobView
		decodeInto(t, rec, &accepted)
		if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "succeeded" {
			t.Fatalf("%s job = %+v", step.name, job)
		}
		if got, err := db.WorldPlayed(t.Context(), "inst-a"); err != nil || got.GameBuild != "" {
			t.Errorf("after the %s the world's build = %q, %v, want unknown", step.name, got.GameBuild, err)
		}
	}
}

// TestWorldJobsWriteAnAuditEntryNamingTheWorld asserts that an import, a restore from disk and a
// delete each record the world they were about, linked to the job they started.
func TestWorldJobsWriteAnAuditEntryNamingTheWorld(t *testing.T) {
	t.Parallel()
	const backupName = "World_backup_auto-20260914-081726"
	for _, tc := range []struct {
		name, action, detail string
		request              func(t *testing.T, local string) *http.Request
	}{
		{
			"import", "instances.worlds.import", `{"world":"Uploaded"}`,
			func(t *testing.T, _ string) *http.Request {
				return uploadRequest(t, importPath, map[string][]byte{
					"Uploaded.db":  dbBytes(),
					"Uploaded.fwl": fwlBytes(37, "Uploaded"),
				})
			},
		},
		{
			"restore", "instances.worlds.restore", `{"world":"` + backupName + `"}`,
			func(t *testing.T, local string) *http.Request {
				writeWorldDir(t, filepath.Join(local, "World"), 22, "current world")
				writeWorldDir(t, filepath.Join(local, backupName), 14, "older world")
				return httptest.NewRequest(http.MethodPost,
					"/api/v1/instances/inst-a/worlds/"+backupName+"/restore", http.NoBody)
			},
		},
		{
			"delete", "instances.worlds.delete", `{"world":"World"}`,
			func(t *testing.T, local string) *http.Request {
				writeWorldDir(t, filepath.Join(local, "World"), 22, "current world")
				return httptest.NewRequest(http.MethodDelete,
					"/api/v1/instances/inst-a/worlds/World", http.NoBody)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			local := filepath.Join(worldsDirOf(t, db), "worlds_local")

			rec := as(rt, admin, tc.request(t, local))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
			}
			var stub jobView
			decodeInto(t, rec, &stub)
			waitJob(t, rt, admin, stub.JobID)

			want := lifecycleAuditRow{
				UserID: admin.ID, ActorName: admin.Username,
				InstanceID: seededInstanceID, InstanceName: "inst-a",
				Action: tc.action, Detail: tc.detail, IP: "192.0.2.1",
				JobID: stub.JobID, Outcome: store.AuditRequested,
			}
			if got := lifecycleAuditRows(t, db, tc.action); len(got) != 1 || got[0] != want {
				t.Errorf("audit rows = %+v, want exactly %+v", got, want)
			}
		})
	}
}

// Asserts an upload that would take the data root below its free-space floor is refused before
// anything is staged.
func TestImportIsRefusedWhenItWouldCrossTheFreeSpaceFloor(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	rt.instances.Cfg.Data.FreeSpaceFloorBytes = math.MaxInt64 / 2

	rec := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{
		"Uploaded.db":  dbBytes(),
		"Uploaded.fwl": fwlBytes(37, "Uploaded"),
	}))
	if rec.Code != http.StatusConflict || errCode(t, rec) != "insufficient_disk" {
		t.Fatalf("import = %d %s, want 409 insufficient_disk", rec.Code, rec.Body)
	}
	staged, err := filepath.Glob(filepath.Join(instance.ImportStagingRoot(rt.instances.Cfg.Data.Root), "import-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(staged) != 0 {
		t.Errorf("a refused upload left staging behind: %v", staged)
	}
}

// Asserts one server accepts one upload at a time, so concurrent uploads can't each claim the
// full upload limit of the shared disk.
func TestASecondConcurrentImportToOneServerIsRefused(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	full := uploadRequest(t, importPath, map[string][]byte{
		"Uploaded.db":  dbBytes(),
		"Uploaded.fwl": fwlBytes(37, "Uploaded"),
	})
	body, err := io.ReadAll(full.Body)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	first := httptest.NewRequest(http.MethodPost, importPath, pr)
	first.Header.Set("Content-Type", full.Header.Get("Content-Type"))
	first.ContentLength = int64(len(body))
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- as(rt, admin, first) }()
	// The write returns once the handler is reading the body, which is after it took the
	// server's upload slot.
	if _, err := pw.Write(body[:16]); err != nil {
		t.Fatal(err)
	}

	second := as(rt, admin, uploadRequest(t, importPath, map[string][]byte{
		"Other.db":  dbBytes(),
		"Other.fwl": fwlBytes(37, "Other"),
	}))
	if second.Code != http.StatusConflict || errCode(t, second) != "job_in_progress" {
		t.Errorf("concurrent import = %d %s, want 409 job_in_progress", second.Code, second.Body)
	}

	if _, err := pw.Write(body[16:]); err != nil {
		t.Fatal(err)
	}
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}
	if rec := <-done; rec.Code != http.StatusAccepted {
		t.Fatalf("first import = %d, want 202 (%s)", rec.Code, rec.Body)
	}
}

// TestImportWorksWhenTheReplacedWorldCannotBeDeleted asserts an import that put the new world in place
// succeeds and names what it could not delete, and that the next import is refused before it changes
// anything until that is gone.
func TestImportWorksWhenTheReplacedWorldCannotBeDeleted(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	live, left := filepath.Join(local, "World"), filepath.Join(local, "World.old")
	writeWorldDir(t, live, 99, "")
	if err := os.Mkdir(filepath.Join(live, "locked"), 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(live, "locked", "file"), []byte("x"), 0o664); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(live, "locked"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(left, "locked"), 0o775) })
	upload := func() jobView {
		var stub jobView
		decodeInto(t, as(rt, admin, uploadRequest(t, importPath, oneZeroUpload("Old"))), &stub)
		return waitJob(t, rt, admin, stub.JobID)
	}

	final := upload()
	if final.Status != "succeeded" || !strings.Contains(deref(final.Message), "worlds_local/World.old") {
		t.Errorf("import = %+v, want success naming what is left", final)
	}
	if _, err := os.Stat(filepath.Join(live, "_main.17.db2")); err != nil {
		t.Errorf("the imported world is not in place: %v", err)
	}

	before := namesIn(t, live)
	final = upload()
	if final.Status != "failed" || !strings.Contains(deref(final.Error), "worlds_local/World.old") {
		t.Errorf("import over a stuck leftover = %+v, want a failure naming it", final)
	}
	if after := namesIn(t, live); !slices.Equal(before, after) {
		t.Errorf("the refused import changed the world: %v, want %v", after, before)
	}

	if err := errors.Join(os.Chmod(filepath.Join(left, "locked"), 0o775), os.RemoveAll(left)); err != nil {
		t.Fatal(err)
	}
	if final = upload(); final.Status != "succeeded" || strings.Contains(deref(final.Message), "World.old") {
		t.Errorf("import once the leftover is gone = %+v, want a plain success", final)
	}
}

// TestImportKeepsACopySetAside asserts an import of a 1.0 world is refused before it changes anything while
// a folder has a name it would use for its own, with and without a world in place, and that a pair, which
// uses neither, still imports beside it.
func TestImportKeepsACopySetAside(t *testing.T) {
	t.Parallel()
	pair := map[string][]byte{"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old")}
	for _, tt := range []struct {
		name   string
		copied string
		alone  bool
		upload map[string][]byte
		want   string
		reason string
	}{
		{"beside a world", "World.old", false, oneZeroUpload("Old"), "failed", "Rename or delete it"},
		{"alone", "World.old", true, oneZeroUpload("Old"), "failed", "Rename it to World"},
		{"under the staging name", "World.new", false, oneZeroUpload("Old"), "failed", "Rename or delete it"},
		{"a pair", "World.old", false, pair, "succeeded", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			local := filepath.Join(worldsDirOf(t, db), "worlds_local")
			copied := filepath.Join(local, tt.copied)
			writeWorldDir(t, copied, 98, "")
			if !tt.alone {
				writeWorldDir(t, filepath.Join(local, "World"), 99, "")
			}
			kept, before := filesUnder(t, copied), filesUnder(t, local)

			var stub jobView
			decodeInto(t, as(rt, admin, uploadRequest(t, importPath, tt.upload)), &stub)
			final := waitJob(t, rt, admin, stub.JobID)
			if final.Status != tt.want {
				t.Fatalf("import = %s %q, want %s", final.Status, deref(final.Error), tt.want)
			}
			if after := filesUnder(t, copied); !maps.Equal(kept, after) {
				t.Errorf("the copy set aside is now %v, want %v", after, kept)
			}
			if tt.want == "succeeded" {
				return
			}
			if got := deref(final.Error); !strings.Contains(got, "worlds_local/"+tt.copied+" is in the way") ||
				!strings.Contains(got, tt.reason) {
				t.Errorf("error = %q, want it to name %s and say %q", got, tt.copied, tt.reason)
			}
			if after := filesUnder(t, local); !maps.Equal(before, after) {
				t.Errorf("the refused import left %v, want %v", after, before)
			}
		})
	}
}

// TestRecoverResolvesAnInterruptedImport asserts an import the panel was stopped in the middle of leaves
// exactly one world under the server's world name at the next start of the panel, that nothing is moved
// under a running server, and that one stopped before it replaced anything leaves the folders alone. The
// game build the old world was played with is forgotten exactly when the imported world is the one there, and
// a power cut does not undo that.
func TestRecoverResolvesAnInterruptedImport(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		present []string
		staged  bool
		running bool
		want    string
		started bool
		build   string
	}{
		{"between the two renames", []string{"World.old", "World.new"}, true, false, "worlds_local/World.new", true, ""},
		{"before either rename", []string{"World", "World.new"}, true, false, "worlds_local/World", true, "100"},
		{"after the second rename", []string{"World", "World.old"}, false, false, "worlds_local/World", true, ""},
		{"staging cut in half", []string{"World", "World.new"}, false, false, "worlds_local/World", true, "100"},
		{"staging cut in half, no world", []string{"World.old", "World.new"}, false, false, "worlds_local/World.old", true, "100"},
		{"the staged world is gone", []string{"World.old"}, false, false, "worlds_local/World.old", true, "100"},
		{"the server runs", []string{"World.old", "World.new"}, true, true, "", true, "100"},
		{"before it began", []string{"World", "World.old"}, false, false, "worlds_local/World", false, "100"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake := supervisorWorld(t)
			containerID := seedInstance(t, rt, db, fake, "stopped")
			present := make([]string, len(tt.present))
			for i, name := range tt.present {
				present[i] = filepath.Join("worlds_local", name)
			}
			root := seedInterruptedSwap(t, db, present...)
			live := filepath.Join(root, "worlds_local", "World")
			if tt.staged {
				if err := backup.MarkStaged(live); err != nil {
					t.Fatal(err)
				}
			}
			checkpoint := ""
			if tt.started {
				checkpoint = "replacing"
			}
			seedStaleJob(t, db, "world_import", checkpoint, `{}`)
			seed(t, db, `UPDATE instances SET world_game_build = '100', world_mods_fingerprint = 'old mods'
				WHERE id = 'inst-a'`)
			seed(t, db, `CREATE TABLE commits (synchronous INTEGER)`)
			seed(t, db, `CREATE TRIGGER note AFTER UPDATE OF world_game_build ON instances BEGIN
				INSERT INTO commits SELECT synchronous FROM pragma_synchronous; END`)
			if tt.running {
				if err := fake.Start(t.Context(), containerID); err != nil {
					t.Fatal(err)
				}
			}

			if err := rt.supervisor.Recover(t.Context()); err != nil {
				t.Fatalf("Recover: %v", err)
			}
			played, err := db.WorldPlayed(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			if played.GameBuild != tt.build || (played.ModsFingerprint == "old mods") != (tt.build != "") {
				t.Errorf("the world is recorded as played with %+v, want build %q", played, tt.build)
			}
			var unflushed int
			if err := db.Reader.QueryRowContext(t.Context(),
				`SELECT count(*) FROM commits WHERE synchronous <> 2`).Scan(&unflushed); err != nil {
				t.Fatal(err)
			}
			if unflushed != 0 {
				t.Error("what the world was played with is recorded without the full flush")
			}

			data, err := os.ReadFile(filepath.Join(live, "marker"))
			if tt.running {
				if !os.IsNotExist(err) {
					t.Errorf("recovery moved a world under a running server: %q, %v", data, err)
				}
				return
			}
			if err != nil || string(data) != tt.want {
				t.Errorf("the world is %q, %v, want %q", data, err, tt.want)
			}
			if got := stateOf(t, db); got != "stopped" {
				t.Errorf("state = %q, want stopped", got)
			}
			if !tt.started {
				if _, err := os.Stat(live + ".old"); err != nil {
					t.Errorf("a copy the import did not make is gone: %v", err)
				}
				return
			}
			for _, leftover := range []string{live + ".new", live + ".old"} {
				if _, err := os.Stat(leftover); !os.IsNotExist(err) {
					t.Errorf("%s survived recovery", filepath.Base(leftover))
				}
			}
		})
	}
}

// TestImportRecordsItsBackupBeforeItReplacesTheWorld asserts the backup of the replaced world is in the list
// and on the job by the time the import begins to replace it, which is what startup recovery relies on, and
// that a pair, which has no folder to recover, does not claim to have begun.
func TestImportRecordsItsBackupBeforeItReplacesTheWorld(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		upload map[string][]byte
		want   []string
	}{
		{"a folder", oneZeroUpload("Old"), []string{"replacing 1 pre_import"}},
		{"a pair", map[string][]byte{"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old")}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			writeWorldDir(t, filepath.Join(worldsDirOf(t, db), "worlds_local", "World"), 99, "")
			seed(t, db, `CREATE TABLE seen (line TEXT)`)
			seed(t, db, `CREATE TRIGGER see AFTER UPDATE OF checkpoint ON job_runs WHEN NEW.kind = 'world_import'
				BEGIN INSERT INTO seen SELECT NEW.checkpoint || ' ' || count(*) || ' ' || max(trigger)
				FROM backups WHERE id = NEW.snapshot_backup_id; END`)

			var stub jobView
			decodeInto(t, as(rt, admin, uploadRequest(t, importPath, tt.upload)), &stub)
			if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
				t.Fatalf("import = %s %q", final.Status, deref(final.Error))
			}
			var seen []string
			rows, err := db.Reader.QueryContext(t.Context(), `SELECT line FROM seen`)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatal(err)
				}
				seen = append(seen, line)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(seen, tt.want) {
				t.Errorf("checkpoints with the backups listed then = %q, want %q", seen, tt.want)
			}
		})
	}
}

// changeWorld submits a job that replaces or deletes the server's world and waits for it.
type changeWorld func(*testing.T, *Server, *store.User) jobView

// importing is an import of files.
func importing(files map[string][]byte) changeWorld {
	return func(t *testing.T, rt *Server, admin *store.User) jobView {
		t.Helper()
		var stub jobView
		decodeInto(t, as(rt, admin, uploadRequest(t, importPath, files)), &stub)
		return waitJob(t, rt, admin, stub.JobID)
	}
}

// restoring is a restore of the backup id.
func restoring(id string) changeWorld {
	return func(t *testing.T, rt *Server, admin *store.User) jobView {
		t.Helper()
		return runRestoreJob(t, rt, admin, id)
	}
}

// deleting deletes the server's world.
func deleting(t *testing.T, rt *Server, admin *store.User) jobView {
	t.Helper()
	return waitJob(t, rt, admin, submitWorldDelete(t, rt, admin, seededWorldName))
}

// submitWorldDelete asks for world to be deleted and returns the job's id.
func submitWorldDelete(t *testing.T, rt *Server, admin *store.User, world string) string {
	t.Helper()
	var stub jobView
	decodeInto(t, as(rt, admin, httptest.NewRequest(http.MethodDelete,
		"/api/v1/instances/inst-a/worlds/"+world, http.NoBody)), &stub)
	return stub.JobID
}

// TestAReplacedWorldIsRecordedDurably asserts a restore, an import and a delete commit the backup of the world
// they replace with the full flush, and after it what the next world was played with, so a power cut cannot
// undo either.
func TestAReplacedWorldIsRecordedDurably(t *testing.T) {
	t.Parallel()
	const normal, full = "1", "2"
	for name, tt := range map[string]struct {
		change changeWorld
		want   []string
	}{
		"a restore": {
			restoring("b-1"), []string{
				"pre_restore " + normal, "pre_backup_taken " + normal, "staged " + full,
				"played " + full, "swapped " + normal,
			},
		},
		"an import of a folder": {
			importing(oneZeroUpload("Old")), []string{"pre_import " + full, "replacing " + full, "played " + full},
		},
		"an import of a pair": {
			importing(map[string][]byte{"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old")}),
			[]string{"pre_import " + full, "played " + full},
		},
		"a delete": {deleting, []string{"pre_import " + full, "played " + full}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newBackupWorld(t, "stopped")
			backupID := takeBackup(t, w.rt, w.admin)
			seed(t, w.db, `UPDATE backups SET id = 'b-1' WHERE id = ?`, backupID)
			playWorld(t, w.db, "played since the backup")
			seed(t, w.db, `CREATE TABLE commits (line TEXT)`)
			for event, line := range map[string]string{
				`INSERT ON backups`:                       `NEW.trigger`,
				`UPDATE OF checkpoint ON job_runs`:        `NEW.checkpoint`,
				`UPDATE OF world_game_build ON instances`: `'played'`,
			} {
				seed(t, w.db, `CREATE TRIGGER "note `+event+`" AFTER `+event+` BEGIN
					INSERT INTO commits SELECT `+line+` || ' ' || synchronous FROM pragma_synchronous; END`)
			}

			if final := tt.change(t, w.rt, w.admin); final.Status != "succeeded" {
				t.Fatalf("job = %s %q", final.Status, deref(final.Error))
			}
			var got string
			if err := w.db.Reader.QueryRowContext(t.Context(),
				`SELECT group_concat(line, ', ') FROM commits`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if want := strings.Join(tt.want, ", "); got != want {
				t.Errorf("commits with their synchronous = %s; want %s", got, want)
			}
		})
	}
}

// TestAWorldStaysWhenItsBackupCannotBeRecorded asserts a restore, an import and a delete touch no file of the
// world they were to replace when the panel cannot record its backup, or that the replacement begins.
func TestAWorldStaysWhenItsBackupCannotBeRecorded(t *testing.T) {
	t.Parallel()
	const (
		backupRow = `INSERT ON backups WHEN NEW.trigger = 'pre_import'`
		staged    = `UPDATE OF checkpoint ON job_runs WHEN NEW.checkpoint = 'staged'`
		replacing = `UPDATE OF checkpoint ON job_runs WHEN NEW.checkpoint = 'replacing'`
	)
	pair := map[string][]byte{"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old")}
	for _, tt := range []struct {
		name    string
		refused string
		change  changeWorld
	}{
		{"a restore, its checkpoint", staged, restoring("b-1")},
		{"an import of a folder, its backup", backupRow, importing(oneZeroUpload("Old"))},
		{"an import of a folder, its checkpoint", replacing, importing(oneZeroUpload("Old"))},
		{"an import of a pair, its backup", backupRow, importing(pair)},
		{"a delete, its backup", backupRow, deleting},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newBackupWorld(t, "stopped")
			seed(t, w.db, `UPDATE backups SET id = 'b-1' WHERE id = ?`, takeBackup(t, w.rt, w.admin))
			playWorld(t, w.db, "played since the backup")
			local := filepath.Join(worldsDirOf(t, w.db), "worlds_local")
			before := filesUnder(t, local)
			seed(t, w.db, `CREATE TRIGGER refuse BEFORE `+tt.refused+` BEGIN SELECT RAISE(ABORT, 'refused'); END`)

			final := tt.change(t, w.rt, w.admin)
			if final.Status != "failed" || !strings.Contains(deref(final.Error), "refused") {
				t.Fatalf("job = %s %q, want it to fail on the refused record", final.Status, deref(final.Error))
			}
			if after := filesUnder(t, local); !maps.Equal(before, after) {
				t.Errorf("the world's files are %v, want %v", after, before)
			}
		})
	}
}

// TestADeleteCutShortKeepsItsBackup asserts a world deleted by a job the panel did not live to finish has its
// backup in the list and on that job once the panel starts again, where it can be restored.
func TestADeleteCutShortKeepsItsBackup(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	seed(t, w.db, `UPDATE instances SET world_game_build = '100' WHERE id = 'inst-a'`)
	local := filepath.Join(worldsDirOf(t, w.db), "worlds_local")
	before := filesUnder(t, local)
	// Only the sweep of a panel that starts again can end the job.
	seed(t, w.db, `CREATE TRIGGER die BEFORE UPDATE OF status ON job_runs
		WHEN NEW.kind = 'world_delete' AND NEW.status <> 'running' AND NEW.error_code IS NOT 'interrupted'
		BEGIN SELECT RAISE(ABORT, 'the panel stopped'); END`)

	jobID := submitWorldDelete(t, w.rt, w.admin, seededWorldName)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		played, err := w.db.WorldPlayed(t.Context(), "inst-a")
		if err != nil {
			t.Fatal(err)
		}
		if played.GameBuild == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the job did not record that the next world is a new one")
		}
	}
	if _, err := os.Stat(filepath.Join(local, seededWorldName+".db")); !os.IsNotExist(err) {
		t.Fatalf("the world was not deleted: %v", err)
	}
	seed(t, w.db, `UPDATE job_runs SET lease_owner = 'panel:a-boot-that-died' WHERE id = ?`, jobID)

	if err := w.rt.supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	var status string
	var snapshot sql.NullString
	if err := w.db.Reader.QueryRowContext(t.Context(),
		`SELECT status, snapshot_backup_id FROM job_runs WHERE id = ?`, jobID).Scan(&status, &snapshot); err != nil {
		t.Fatal(err)
	}
	listed := backupsWithTrigger(t, w.rt, w.admin, store.TriggerPreImport)
	if status != "failed" || len(listed) != 1 || snapshot.String != listed[0] {
		t.Fatalf("the job is %s with backup %q; the list has %v", status, snapshot.String, listed)
	}
	if final := runRestoreJob(t, w.rt, w.admin, listed[0]); final.Status != "succeeded" {
		t.Fatalf("restore = %s %q", final.Status, deref(final.Error))
	}
	if after := filesUnder(t, local); !maps.Equal(before, after) {
		t.Errorf("the restored world's files are %v, want %v", after, before)
	}
}

// TestDeletingAnotherWorldKeepsWhatTheServersWasPlayedWith asserts the record of what the server's world was
// last played with outlives the deletion of a world the server does not load.
func TestDeletingAnotherWorldKeepsWhatTheServersWasPlayedWith(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	seed(t, w.db, `UPDATE instances SET world_game_build = '100' WHERE id = 'inst-a'`)
	other := filepath.Join(worldsDirOf(t, w.db), "worlds_local", "Midgard")
	writeWorldDir(t, other, 22, "another world")

	final := waitJob(t, w.rt, w.admin, submitWorldDelete(t, w.rt, w.admin, "Midgard"))
	if _, err := os.Stat(other); final.Status != "succeeded" || !os.IsNotExist(err) {
		t.Fatalf("delete = %s %q; the world's folder: %v", final.Status, deref(final.Error), err)
	}
	if played, err := w.db.WorldPlayed(t.Context(), "inst-a"); err != nil || played.GameBuild != "100" {
		t.Errorf("the server's world is recorded as played with %+v, %v; want build 100", played, err)
	}
}

// TestRecoverDiscardsAnImportThatReplacedNothing asserts an import stopped before its first rename is not
// put in place beside the world pair it was to replace.
func TestRecoverDiscardsAnImportThatReplacedNothing(t *testing.T) {
	t.Parallel()
	rt, db, fake := supervisorWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedExistingWorld(t, db)
	local := filepath.Join(seedInterruptedSwap(t, db, "worlds_local/World.new"), "worlds_local")
	if err := backup.MarkStaged(filepath.Join(local, "World")); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instances SET world_game_build = '100', world_mods_fingerprint = 'mods on 100'
		WHERE id = 'inst-a'`)
	seedStaleJob(t, db, "world_import", "replacing", `{}`)

	if err := rt.supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	wantPlayedOn(t, db, "100")
	if got, want := namesIn(t, local), []string{"World.db", "World.fwl"}; !slices.Equal(got, want) {
		t.Errorf("worlds_local holds %v, want the pair alone", got)
	}
	if got := stateOf(t, db); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}
}

// TestRecoverParksAServerWhoseWorldStaysSetAside asserts a server whose world recovery could not put back
// is not left ready to start, since a start would create an empty world.
func TestRecoverParksAServerWhoseWorldStaysSetAside(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	rt, db, fake := supervisorWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(seedInterruptedSwap(t, db, "worlds_local/World.old"), "worlds_local")
	jobID := seedStaleJob(t, db, "world_import", "replacing", `{}`)
	if err := os.Chmod(local, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(local, 0o775) })

	if err := rt.supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if got := stateOf(t, db); got != "error" {
		t.Errorf("state = %q, want error", got)
	}
	var reason string
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT error FROM job_runs WHERE id = ?`, jobID).
		Scan(&reason); err != nil || !strings.Contains(reason, "worlds_local/World.old") {
		t.Errorf("the job's error = %q, %v, want it to name the folder", reason, err)
	}
}

// TestAFailedSwapDoesNotBlockTheNextImport asserts an import that could not put its world in place clears
// what it staged, so the next one is not refused for it.
func TestAFailedSwapDoesNotBlockTheNextImport(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	local := filepath.Join(worldsDirOf(t, db), "worlds_local")
	writeWorldDir(t, filepath.Join(local, "Neighbour"), 3, "")
	// A link to nothing cannot be replaced by a folder.
	if err := os.Symlink("nowhere", filepath.Join(local, "World")); err != nil {
		t.Fatal(err)
	}
	upload := func() jobView {
		var stub jobView
		decodeInto(t, as(rt, admin, uploadRequest(t, importPath, oneZeroUpload("Old"))), &stub)
		return waitJob(t, rt, admin, stub.JobID)
	}
	if final := upload(); final.Status != "failed" {
		t.Fatalf("import over a dangling link = %s, want failed", final.Status)
	}
	if got, want := namesIn(t, local), []string{"Neighbour", "World"}; !slices.Equal(got, want) {
		t.Errorf("the failed import left %v, want %v", got, want)
	}
	if err := os.Remove(filepath.Join(local, "World")); err != nil {
		t.Fatal(err)
	}
	if final := upload(); final.Status != "succeeded" {
		t.Errorf("the next import = %s %q, want succeeded", final.Status, deref(final.Error))
	}
}

// TestImportForgetsWhatTheReplacedWorldWasPlayedWithAtOnce asserts that is recorded while the import still
// runs, so a panel stopped before the import ends does not keep it for the new world.
func TestImportForgetsWhatTheReplacedWorldWasPlayedWithAtOnce(t *testing.T) {
	t.Parallel()
	for name, upload := range map[string]map[string][]byte{
		"a folder": oneZeroUpload("Old"),
		"a pair":   {"Old.db": dbBytes(), "Old.fwl": fwlBytes(37, "Old")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			writeWorldDir(t, filepath.Join(worldsDirOf(t, db), "worlds_local", "World"), 99, "")
			seed(t, db, `UPDATE instances SET world_game_build = '100' WHERE id = 'inst-a'`)
			// Runs as the job is marked finished, before its own finish step.
			seed(t, db, `CREATE TABLE seen (build TEXT)`)
			seed(t, db, `CREATE TRIGGER see AFTER UPDATE OF status ON job_runs WHEN NEW.kind = 'world_import'
				AND NEW.status = 'succeeded' BEGIN INSERT INTO seen
				SELECT COALESCE(world_game_build, 'none') FROM instances WHERE id = 'inst-a'; END`)

			var stub jobView
			decodeInto(t, as(rt, admin, uploadRequest(t, importPath, upload)), &stub)
			if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
				t.Fatalf("import = %s %q", final.Status, deref(final.Error))
			}
			var build string
			if err := db.Reader.QueryRowContext(t.Context(), `SELECT build FROM seen`).Scan(&build); err != nil {
				t.Fatal(err)
			}
			if build != "none" {
				t.Errorf("as the import ended the world was recorded as played on build %s, want none", build)
			}
		})
	}
}
