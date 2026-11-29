package store

import "testing"

// TestQueueModInstallsIsAllOrNothing asserts a batch is queued in one transaction, rolled back
// whole when one entry is refused, and removed by name.
func TestQueueModInstallsIsAllOrNothing(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()
	id := seedInstance(t, db, NewID(), 2456)
	names := func() []string {
		t.Helper()
		queued, err := db.QueuedModInstalls(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(queued))
		for _, q := range queued {
			out = append(out, q.FullName+"@"+q.Version)
		}
		return out
	}

	if err := db.QueueModInstalls(ctx, []QueuedModInstall{
		{InstanceID: id, FullName: "Ns-A", Version: "1.0.0"},
		{InstanceID: id, FullName: "Ns-B", Version: "1.0.0"},
		{InstanceID: id, FullName: "Ns-C", Version: "1.0.0"},
	}); err != nil {
		t.Fatal(err)
	}

	if err := db.QueueModInstalls(ctx, []QueuedModInstall{
		{InstanceID: id, FullName: "Ns-A", Version: "2.0.0"},
		{InstanceID: "no-such-instance", FullName: "Ns-D", Version: "1.0.0"},
	}); err == nil {
		t.Fatal("a batch naming an unknown instance was accepted")
	}
	if got := names(); len(got) != 3 || got[0] != "Ns-A@1.0.0" {
		t.Fatalf("queue after a refused batch = %v, want the first batch unchanged", got)
	}

	if err := db.UnqueueModInstalls(ctx, id, []string{"Ns-A", "Ns-C", "Ns-Missing"}); err != nil {
		t.Fatal(err)
	}
	if got := names(); len(got) != 1 || got[0] != "Ns-B@1.0.0" {
		t.Errorf("queue after unqueueing two = %v, want Ns-B alone", got)
	}
}

// TestAQueuedChangeReplacesTheLastOneForItsPackage asserts an uninstall queued over a queued
// update replaces it in place, keeping its options, and that an install defaults its action.
func TestAQueuedChangeReplacesTheLastOneForItsPackage(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()
	id := seedInstance(t, db, NewID(), 2456)
	for _, q := range []QueuedModInstall{
		{InstanceID: id, FullName: "Ns-A", Version: "2.0.0"},
		{InstanceID: id, FullName: "Ns-B", Action: ModQueueDisable},
		{InstanceID: id, FullName: "Ns-A", Action: ModQueueUninstall, RemoveOrphans: true, RemoveConfigs: true},
	} {
		if err := db.QueueModInstall(ctx, &q); err != nil {
			t.Fatal(err)
		}
	}
	queued, err := db.QueuedModInstalls(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 2 {
		t.Fatalf("queue = %+v, want two entries", queued)
	}
	a, b := queued[0], queued[1]
	if a.FullName != "Ns-A" || a.Action != ModQueueUninstall || a.Version != "" || !a.RemoveOrphans ||
		!a.RemoveConfigs {
		t.Errorf("first entry = %+v, want Ns-A's uninstall with both options, in the update's place", a)
	}
	if b.FullName != "Ns-B" || b.Action != ModQueueDisable || b.RemoveOrphans || b.RemoveConfigs {
		t.Errorf("second entry = %+v, want Ns-B's disable", b)
	}

	if err := db.QueueModInstall(
		ctx,
		&QueuedModInstall{InstanceID: id, FullName: "Ns-B", Version: "1.0.0"},
	); err != nil {
		t.Fatal(err)
	}
	if queued, err = db.QueuedModInstalls(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := queued[1]; got.Action != ModQueueInstall || got.Version != "1.0.0" {
		t.Errorf("Ns-B after queuing an install = %+v, want an install of 1.0.0", got)
	}

	if err := db.QueueModInstalls(ctx, []QueuedModInstall{
		{InstanceID: id, FullName: "Ns-A", Version: "3.0.0"},
		{InstanceID: id, FullName: "Ns-B", Version: "2.0.0"},
	}); err != nil {
		t.Fatal(err)
	}
	if queued, err = db.QueuedModInstalls(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := queued[0]; got.Action != ModQueueUninstall {
		t.Errorf("Ns-A after a batch of updates = %+v, want its uninstall kept", got)
	}
	if got := queued[1]; got.Version != "2.0.0" {
		t.Errorf("Ns-B after a batch of updates = %+v, want the install replaced with 2.0.0", got)
	}
}
