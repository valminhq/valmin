package instance

import (
	"errors"
	"testing"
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
