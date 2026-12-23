package backup

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

// catalogue builds newest-first rows from a class sequence, "c" cold, "h" hot and "s" a safety
// snapshot, which is always consistent.
func catalogue(classes string) []Entry {
	out := make([]Entry, 0, len(classes))
	for i, c := range classes {
		out = append(out, Entry{
			ID:         string(c) + string(rune('0'+i)),
			Path:       "/backups/" + string(c) + string(rune('0'+i)) + ".tar.gz",
			Consistent: c != 'h',
			Snapshot:   c == 's',
		})
	}
	return out
}

func doomedIDs(archives []Entry) []string {
	out := make([]string, 0, len(archives))
	for _, a := range archives {
		out = append(out, a.ID)
	}
	return out
}

func TestPrune(t *testing.T) {
	for _, tc := range []struct {
		name    string
		classes string
		policy  Policy
		want    []string
	}{
		{"under the limit keeps everything", "cc", Policy{KeepCold: 2, KeepHot: 5}, nil},
		{"the oldest cold archive goes", "cccc", Policy{KeepCold: 2, KeepHot: 5}, []string{"c2", "c3"}},
		{"the oldest hot copy goes", "hhh", Policy{KeepCold: 2, KeepHot: 2}, []string{"h2"}},
		{"zero keeps everything in that class", "cccc", Policy{KeepCold: 0, KeepHot: 5}, nil},
		{"zero hot keeps every hot copy", "hhhh", Policy{KeepCold: 2, KeepHot: 0}, nil},
		// Zero is "keep everything", not "the other class decides": a count of 0 in one class
		// must not read as a limit the other one is measured against.
		{"zero in one class does not touch the other", "cchh", Policy{KeepCold: 0, KeepHot: 1}, []string{"h3"}},
		{"an empty catalogue prunes nothing", "", Policy{KeepCold: 2, KeepHot: 5}, nil},
		{"a snapshot does not count against cold archives", "cscc", Policy{KeepCold: 2, KeepHot: 5}, []string{"c3"}},
		{"snapshots are capped at the cold count", "ssscc", Policy{KeepCold: 2, KeepHot: 5}, []string{"s2"}},
		{"zero cold keeps every snapshot", "sssc", Policy{KeepCold: 0, KeepHot: 5}, nil},
		{"hot copies do not evict a snapshot", "hhs", Policy{KeepCold: 2, KeepHot: 1}, []string{"h1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := doomedIDs(Prune(catalogue(tc.classes), tc.policy))
			if len(got) != len(tc.want) {
				t.Fatalf("pruned %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("pruned %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// Asserts hot copies are counted against their own limit and can never evict a cold archive.
// Under one shared count this fails: twenty hot copies would push both cold ones out and
// leave a full catalogue with nothing restorable (B12).
func TestPruneNeverLetsHotCopiesEvictAColdArchive(t *testing.T) {
	classes := "cc"
	for range 20 {
		classes += "h"
	}
	doomed := Prune(catalogue(classes), Policy{KeepCold: 2, KeepHot: 5})

	for _, a := range doomed {
		if a.Consistent {
			t.Errorf("prune removed cold archive %s while hot copies were over their limit", a.ID)
		}
	}
	if len(doomed) != 15 {
		t.Errorf("pruned %d archives, want the 15 hot copies over the limit of 5", len(doomed))
	}
}

// Asserts a class is counted by its own flag, not by position, when the two interleave.
func TestPruneCountsEachClassIndependentlyWhenInterleaved(t *testing.T) {
	// c0 h1 c2 h3 c4 h5, newest first: the third cold and the second and third hot are over.
	got := doomedIDs(Prune(catalogue("chchch"), Policy{KeepCold: 2, KeepHot: 1}))
	want := []string{"h3", "c4", "h5"}
	if len(got) != len(want) {
		t.Fatalf("pruned %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("pruned %v, want %v", got, want)
		}
	}
}

func TestPruneExcludesPinnedArchivesFromRetention(t *testing.T) {
	entries := catalogue("ccchh")
	entries[0].Pinned = true
	entries[3].Pinned = true

	got := doomedIDs(Prune(entries, Policy{KeepCold: 1, KeepHot: 1}))
	want := []string{"c2"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("pruned %v, want %v", got, want)
	}
}

func TestRemoveToleratesAnAbsentFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gone.tar.gz")
	if err := Remove(&Entry{ID: "b-1", Path: path}); err != nil {
		t.Fatalf("Remove of an absent archive: %v", err)
	}

	if err := os.WriteFile(path, []byte("archive"), 0o664); err != nil {
		t.Fatal(err)
	}
	if err := Remove(&Entry{ID: "b-1", Path: path}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("Remove left the archive on disk")
	}
}

// Asserts a world that broke and keeps being archived cannot push out the last archive whose
// world passed. Without the rule, five daily archives of a broken world at a count of three
// leave only broken worlds to restore.
func TestPruneKeepsTheLastArchiveWhoseWorldPassed(t *testing.T) {
	entries := catalogue("cccccc")
	for i := range 5 {
		entries[i].Flagged = true
	}

	got := doomedIDs(Prune(entries, Policy{KeepCold: 3, KeepHot: 5}))
	want := []string{"c3", "c4"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("pruned %v, want %v: the flagged c3 and c4 go, and c5 stays as the last that passed", got, want)
	}
}

// Asserts each class keeps its own last good archive, and a snapshot never counts as one.
func TestPruneKeepsTheLastGoodArchivePerClass(t *testing.T) {
	entries := catalogue("hhcchcs")
	for _, i := range []int{0, 1, 2, 3} {
		entries[i].Flagged = true
	}

	got := doomedIDs(Prune(entries, Policy{KeepCold: 1, KeepHot: 1}))
	want := []string{"h1", "c3"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("pruned %v, want %v: h4 and c5 are their classes' last good archives", got, want)
	}
}

// Asserts that once an operator acknowledges a flagged archive, it is the one protected.
func TestPruneMovesProtectionToAnAcknowledgedArchive(t *testing.T) {
	entries := catalogue("ccc")
	entries[1].Flagged = true

	got := doomedIDs(Prune(entries, Policy{KeepCold: 1, KeepHot: 5}))
	want := []string{"c1", "c2"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("pruned %v, want %v: the unflagged newest archive is the last good one", got, want)
	}
}

// Asserts a run of archives nothing could check cannot push out the last archive whose world
// passed, in either class.
func TestPruneKeepsTheLastPassedArchivePastUncheckedOnes(t *testing.T) {
	for _, classes := range []string{"ccccc", "hhhhh"} {
		entries := catalogue(classes)
		for i := range 3 {
			entries[i].Unchecked = true
		}

		got := doomedIDs(Prune(entries, Policy{KeepCold: 1, KeepHot: 1}))
		want := []string{classes[:1] + "1", classes[:1] + "2", classes[:1] + "4"}
		if !slices.Equal(got, want) {
			t.Errorf("pruned %v, want %v: the fourth archive is the last that passed", got, want)
		}
	}
}

// Asserts that when no world can be checked, a world that broke and keeps being archived cannot
// push out the newest archive without a warning, nor the last that passed before it.
func TestPruneKeepsTheLastUnwarnedArchiveAndTheLastPassedOne(t *testing.T) {
	entries := catalogue("cccccc")
	for i := range 5 {
		entries[i].Unchecked = true
		entries[i].Flagged = i < 3
	}

	got := doomedIDs(Prune(entries, Policy{KeepCold: 1, KeepHot: 1}))
	want := []string{"c1", "c2", "c4"}
	if !slices.Equal(got, want) {
		t.Fatalf("pruned %v, want %v: c3 is the newest without a warning and c5 the last that passed", got, want)
	}
}

// monday is a Monday at noon UTC, far from any change of day or week.
var monday = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// tiers is a policy keeping one cold archive by count, and one for each of 7 days and 4 weeks.
var tiers = Policy{KeepCold: 1, KeepHot: 1, KeepDaily: 7, KeepWeekly: 4}

// pruneOnce returns archives, newest first, without what policy removes.
func pruneOnce(archives []Entry, policy Policy) []Entry {
	doomed := doomedIDs(Prune(archives, policy))
	return slices.DeleteFunc(slices.Clone(archives), func(a Entry) bool { return slices.Contains(doomed, a.ID) })
}

// TestPruneAlwaysCoversTheLastDaysAndWeeks asserts that pruning after every one of three backups a
// day for 60 days leaves an archive for each of the 7 days and the 4 weeks before the current one,
// however far into the week the last backup is, and never more than a bounded number.
func TestPruneAlwaysCoversTheLastDaysAndWeeks(t *testing.T) {
	t.Parallel()
	var kept []Entry
	for i := range 60 * 3 {
		at := monday.Add(time.Duration(i) * 8 * time.Hour)
		kept = pruneOnce(slices.Insert(kept, 0, Entry{ID: strconv.Itoa(i), Consistent: true, At: at}), tiers)
		if len(kept) > 12 {
			t.Fatalf("%d archives kept after backup %d, want at most 12", len(kept), i)
		}
		if i < 35*3 {
			continue
		}
		covered := map[string]bool{}
		for _, a := range kept {
			year, week := a.At.ISOWeek()
			covered[a.At.Format(time.DateOnly)] = true
			covered[strconv.Itoa(year)+"-"+strconv.Itoa(week)] = true
		}
		for back := 1; back <= 7; back++ {
			if day := at.AddDate(0, 0, -back).Format(time.DateOnly); !covered[day] {
				t.Fatalf("on %s nothing is left of %s", at, day)
			}
		}
		for back := 1; back <= 4; back++ {
			year, week := at.AddDate(0, 0, -7*back).ISOWeek()
			if !covered[strconv.Itoa(year)+"-"+strconv.Itoa(week)] {
				t.Fatalf("on %s nothing is left of week %d", at, week)
			}
		}
	}
}

// TestPruneKeepsOneArchivePerEarlierDayAndWeek asserts which archive stands for a day or a week:
// the newest of it, by the UTC calendar, counting only periods that have one and not the newest
// archive's own.
func TestPruneKeepsOneArchivePerEarlierDayAndWeek(t *testing.T) {
	t.Parallel()
	const hour, day = time.Hour, 24 * time.Hour
	kyiv := time.FixedZone("Kyiv", 2*60*60)
	for _, tc := range []struct {
		name   string
		policy Policy
		before []time.Duration
		zone   *time.Location
		want   []string
	}{
		{"both off keeps the count only", Policy{KeepCold: 1}, []time.Duration{0, day, 7 * day}, time.UTC, []string{"0"}},
		{
			"the newest of each earlier day",
			Policy{KeepCold: 1, KeepDaily: 2},
			[]time.Duration{0, hour, day, day + hour, 2 * day, 3 * day},
			time.UTC,
			[]string{"0", "2", "4"},
		},
		{
			"days without an archive use no slot",
			Policy{KeepCold: 1, KeepDaily: 2},
			[]time.Duration{0, 5 * day, 9 * day, 10 * day},
			time.UTC,
			[]string{"0", "1", "2"},
		},
		{
			"the newest of each earlier week",
			Policy{KeepCold: 1, KeepWeekly: 2},
			[]time.Duration{0, day, 2 * day, 8 * day, 15 * day},
			time.UTC,
			[]string{"0", "1", "3"},
		},
		{
			"a day is a UTC day",
			Policy{KeepCold: 1, KeepDaily: 1},
			[]time.Duration{0, 11 * hour, 13 * hour},
			kyiv,
			[]string{"0", "2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			archives := make([]Entry, 0, len(tc.before))
			for i, before := range tc.before {
				archives = append(archives, Entry{
					ID: strconv.Itoa(i), Consistent: true, At: monday.Add(-before).In(tc.zone),
				})
			}
			if got := doomedIDs(pruneOnce(archives, tc.policy)); !slices.Equal(got, tc.want) {
				t.Errorf("kept %v, want %v", got, tc.want)
			}
		})
	}
}

// TestOnlyGoodConsistentArchivesStandForADay asserts a flagged archive, a best-effort one, a
// snapshot and a pinned one neither are kept for their day nor take the slot of an older one.
func TestOnlyGoodConsistentArchivesStandForADay(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(*Entry){
		"flagged":     func(a *Entry) { a.Flagged = true },
		"best-effort": func(a *Entry) { a.Consistent = false },
		"a snapshot":  func(a *Entry) { a.Snapshot = true },
		"pinned":      func(a *Entry) { a.Pinned = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			archives := make([]Entry, 0, 12)
			for i := range 12 {
				a := Entry{ID: strconv.Itoa(i), Consistent: true, At: monday.AddDate(0, 0, -i)}
				if i >= 1 && i <= 9 {
					spoil(&a)
				}
				archives = append(archives, a)
			}
			doomed := doomedIDs(Prune(archives, Policy{KeepCold: 1, KeepHot: 1, KeepDaily: 2}))
			if slices.Contains(doomed, "10") || slices.Contains(doomed, "11") {
				t.Errorf("pruned %v, want 10 and 11 kept for their days", doomed)
			}
			if name != "pinned" && !slices.Contains(doomed, "5") {
				t.Errorf("pruned %v, want 5 not kept for its day", doomed)
			}
		})
	}
}
