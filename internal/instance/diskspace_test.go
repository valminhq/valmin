package instance

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestTwoJobsNeverCountOnTheSameSpace asserts a reservation is refused what another one holds, says so, and gets
// it once the other is resized or released.
func TestTwoJobsNeverCountOnTheSameSpace(t *testing.T) {
	const mib = 1 << 20
	disk := &DiskSpace{Free: func(string) (uint64, error) { return 100 * mib, nil }}
	first, err := disk.Reserve("/data", 70*mib)
	if err != nil {
		t.Fatalf("Reserve(70 of 100 MiB) = %v", err)
	}
	_, err = disk.Reserve("/data", 40*mib)
	var full *NotEnoughSpaceError
	if !errors.As(err, &full) || full.ReservedBytes != 70*mib {
		t.Fatalf("Reserve(40 MiB) beside 70 of 100 = %v, want a refusal naming the 70 MiB", err)
	}
	if err := disk.Check("/data", 40*mib); !errors.As(err, &full) {
		t.Errorf("Check(40 MiB) beside 70 of 100 = %v, want a refusal", err)
	}
	if err := first.Resize(110 * mib); !errors.As(err, &full) || full.ReservedBytes != 0 {
		t.Errorf("Resize(110 of 100 MiB) = %v, want a refusal that does not count itself", err)
	}
	if err := first.Resize(60 * mib); err != nil {
		t.Errorf("Resize(60 MiB) = %v", err)
	}
	second, err := disk.Reserve("/data", 40*mib)
	if err != nil {
		t.Fatalf("Reserve(40 MiB) beside 60 of 100 = %v", err)
	}
	first.Release()
	first.Release()
	if err := second.Resize(100 * mib); err != nil {
		t.Errorf("Resize(100 MiB) once alone = %v", err)
	}
}

// TestAPlannedReservationHoldsWhatIsStillToBeWritten asserts a plan holds nothing until it is reserved, only
// shrinks, and is left out of the unreserved space meanwhile.
func TestAPlannedReservationHoldsWhatIsStillToBeWritten(t *testing.T) {
	disk := &DiskSpace{Free: func(string) (uint64, error) { return 100, nil }}
	want := func(step string, free uint64) {
		t.Helper()
		if got, err := disk.Unreserved("/data"); err != nil || got != free {
			t.Errorf("unreserved %s = %d, %v, want %d", step, got, err, free)
		}
	}
	plan := disk.Plan("/data", 70)
	plan.Keep(10)
	want("before it is reserved", 100)
	if err := plan.Reserve(); err != nil {
		t.Fatal(err)
	}
	want("once it is", 30)
	var full *NotEnoughSpaceError
	if err := disk.Plan("/data", 31).Reserve(); !errors.As(err, &full) {
		t.Errorf("a second plan of 31 of the 30 left = %v, want a refusal", err)
	}
	plan.Keep(20)
	want("after a part is written", 80)
	plan.Keep(50)
	want("after a larger rest", 80)
	disk.Free = func(string) (uint64, error) { return 5, nil }
	want("on a disk that filled up", 0)
	plan.Release()
	want("at the end", 5)
	var none *SpaceReservation
	none.Keep(1)
	none.Release()
}

// TestASharedDownloadCountsOnce asserts jobs that share a download reserve it once between them, for as long as
// one of them still waits for it, and that another download counts beside it.
func TestASharedDownloadCountsOnce(t *testing.T) {
	disk := &DiskSpace{Free: func(string) (uint64, error) { return 100, nil }}
	want := func(step string, free uint64) {
		t.Helper()
		if got, err := disk.Unreserved("/data"); err != nil || got != free {
			t.Errorf("unreserved %s = %d, %v, want %d", step, got, err, free)
		}
	}
	first := disk.Plan("/data", 10).Sharing("game", 50)
	second := disk.Plan("/data", 10).Sharing("game", 50)
	if err := errors.Join(first.Reserve(), second.Reserve()); err != nil {
		t.Fatal(err)
	}
	want("with one download for two", 30)
	var full *NotEnoughSpaceError
	other := disk.Plan("/data", 0).Sharing("beta", 31)
	if err := errors.Join(other.Check()); !errors.As(err, &full) || full.NeedBytes != 31 || full.ReservedBytes != 70 {
		t.Errorf("another download of 31 beside 70 of 100 = %v, want a refusal with those numbers", err)
	}
	first.Release()
	want("once the first gave up", 40)
	second.Shared()
	want("once it is downloaded", 90)
}

// TestAStepTakesItsSpaceFromItsJob asserts a step fits into what its job reserved on an otherwise full disk, that
// the two never count twice, that a step that never ran gives it back, and that one needing more is refused.
func TestAStepTakesItsSpaceFromItsJob(t *testing.T) {
	disk := &DiskSpace{Free: func(string) (uint64, error) { return 100, nil }}
	want := func(step string, free uint64) {
		t.Helper()
		if got, err := disk.Unreserved("/data"); err != nil || got != free {
			t.Errorf("unreserved %s = %d, %v, want %d", step, got, err, free)
		}
	}
	job := disk.Plan("/data", 60).Sharing("game", 40)
	if err := job.Reserve(); err != nil {
		t.Fatal(err)
	}
	step := disk.Plan("/data", 50).Sharing("game", 40).Within(job)
	if err := errors.Join(step.Check(), step.Reserve()); err != nil {
		t.Fatalf("a step within its job = %v", err)
	}
	want("while the step holds its part", 0)
	step.Cancel()
	want("after it did not run", 0)
	var full *NotEnoughSpaceError
	if err := disk.Plan("/data", 61).Within(job).Reserve(); !errors.As(err, &full) {
		t.Errorf("a step of more than its job has = %v, want a refusal", err)
	}
	if err := step.Reserve(); err != nil {
		t.Fatalf("the step again = %v", err)
	}
	step.Release()
	want("after the step wrote its part", 90)
	job.Release()
	want("at the end", 100)
}

// TestNothingAlwaysFits asserts a job that writes nothing is not refused on a full disk, and that a part for
// another folder counts on the disk of that folder.
func TestNothingAlwaysFits(t *testing.T) {
	free := uint64(100)
	disk := &DiskSpace{Free: func(dir string) (uint64, error) {
		if dir == "/backups" {
			return 10, nil
		}
		return free, nil
	}}
	if _, err := disk.Reserve("/data", 100); err != nil {
		t.Fatal(err)
	}
	free = 40
	if err := disk.Check("/data", 0); err != nil {
		t.Errorf("Check(0) with less free than others need = %v, want nil", err)
	}
	disk = &DiskSpace{Free: disk.Free}
	free = 100
	if err := disk.Plan("/data", 50).Also("/backups", 10).Check(); err != nil {
		t.Errorf("10 bytes for a folder with 10 = %v", err)
	}
	var full *NotEnoughSpaceError
	if err := disk.Plan("/data", 50).Also("/backups", 11).Check(); !errors.As(err, &full) || full.FreeBytes != 10 {
		t.Errorf("11 bytes for a folder with 10 = %v, want a refusal", err)
	}
}

// TestAFolderIsMeasuredWhileItsFilesChange asserts a file that is replaced while a folder is measured, as a running
// game does with its world, is no error.
func TestAFolderIsMeasuredWhileItsFilesChange(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "World.db")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = os.WriteFile(name+".new", []byte("world"), 0o600)
				_ = os.Rename(name+".new", name)
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for range 3000 {
		if _, err := DirSize(dir); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSpaceGivenBackWhileTheDiskAnswersIsNotFree asserts bytes a job writes and gives back between the disk's
// answer and the check do not count as free, and do once the disk is asked again.
func TestSpaceGivenBackWhileTheDiskAnswersIsNotFree(t *testing.T) {
	for name, giveBack := range map[string]func(own, shared *SpaceReservation){
		"released":        func(own, shared *SpaceReservation) { own.Release(); shared.Release() },
		"written so far":  func(own, shared *SpaceReservation) { own.Keep(0); shared.KeepShared(0) },
		"download done":   func(own, shared *SpaceReservation) { own.Release(); shared.Shared() },
		"resized to less": func(own, shared *SpaceReservation) { _ = own.Resize(0); shared.Release() },
	} {
		free, during := uint64(100), func() {}
		disk := &DiskSpace{Free: func(string) (uint64, error) {
			answer := free
			during()
			return answer, nil
		}}
		own, shared := disk.Plan("/data", 40), disk.Plan("/data", 0).Sharing("game", 20)
		if err := errors.Join(own.Reserve(), shared.Reserve()); err != nil {
			t.Fatal(err)
		}
		during = func() {
			during = func() {}
			free = 40
			giveBack(own, shared)
		}
		var full *NotEnoughSpaceError
		if _, err := disk.Reserve("/data", 41); !errors.As(err, &full) {
			t.Errorf("%s: 41 bytes with 40 left = %v, want a refusal", name, err)
		}
		if _, err := disk.Reserve("/data", 40); err != nil {
			t.Errorf("%s: 40 bytes with 40 left = %v", name, err)
		}
	}
}

// TestADiskThatHangsHoldsUpNobodyElse asserts a job can give back and reserve space while another waits for a disk
// that does not answer.
func TestADiskThatHangsHoldsUpNobodyElse(t *testing.T) {
	asked, answer := make(chan struct{}), make(chan struct{})
	disk := &DiskSpace{Free: func(dir string) (uint64, error) {
		if dir == "/hangs" {
			close(asked)
			<-answer
		}
		return 100, nil
	}}
	job, err := disk.Reserve("/data", 60)
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan error, 1)
	go func() {
		_, err := disk.Reserve("/hangs", 50)
		waiting <- err
	}()
	<-asked
	other := make(chan error, 1)
	go func() {
		job.Release()
		_, err := disk.Reserve("/data", 60)
		other <- err
	}()
	select {
	case err := <-other:
		if err != nil {
			t.Errorf("a job on another disk = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("a job on another disk waits for the one that hangs")
	}
	close(answer)
	var full *NotEnoughSpaceError
	if err := <-waiting; !errors.As(err, &full) {
		t.Errorf("50 bytes beside 60 of 100 = %v, want a refusal", err)
	}
}
