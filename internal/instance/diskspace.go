package instance

import (
	"fmt"
	"math"
	"sync"
)

// DiskSpace keeps account of the free space that running jobs are going to use, so that two of them never count
// on the same bytes. It keeps one account for all disks, which can only refuse too early. The zero value is ready
// to use.
type DiskSpace struct {
	// Free reads the free bytes of the disk a directory is on; nil asks the disk.
	Free func(dir string) (uint64, error)

	mu       sync.Mutex
	reserved map[*SpaceReservation]int64
}

// SpaceReservation is the space one job is going to use. A nil one holds nothing.
type SpaceReservation struct {
	disk *DiskSpace
	dir  string
}

// NotEnoughSpaceError refuses work that the disk has no room for.
type NotEnoughSpaceError struct {
	NeedBytes, FreeBytes int64
	// ReservedBytes is the part of the free space that other jobs are going to use.
	ReservedBytes int64
}

func (e *NotEnoughSpaceError) Error() string {
	text := fmt.Sprintf("There is not enough free disk space: this needs about %d MiB, and %d MiB is free",
		e.NeedBytes>>20+1, e.FreeBytes>>20)
	if e.ReservedBytes > 0 {
		text += fmt.Sprintf(", of which other running tasks need %d MiB", e.ReservedBytes>>20+1)
	}
	return text + "."
}

// Reserve sets need bytes aside on the disk dir is on until the reservation is released. It returns a
// NotEnoughSpaceError when they are not free beside what others reserved.
func (d *DiskSpace) Reserve(dir string, need int64) (*SpaceReservation, error) {
	r := &SpaceReservation{disk: d, dir: dir}
	if err := r.Resize(need); err != nil {
		return nil, err
	}
	return r, nil
}

// Check is Reserve without setting anything aside.
func (d *DiskSpace) Check(dir string, need int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.check(dir, need, nil)
}

// check compares need with the space on dir's disk that no reservation but own holds. The caller holds mu.
func (d *DiskSpace) check(dir string, need int64, own *SpaceReservation) error {
	read := d.Free
	if read == nil {
		read = FreeSpace
	}
	size, err := read(dir)
	if err != nil {
		return fmt.Errorf("read the free disk space: %w", err)
	}
	free := int64(min(size, math.MaxInt64))
	var others int64
	for r, size := range d.reserved {
		if r != own {
			others += size
		}
	}
	if free-others < need {
		return &NotEnoughSpaceError{NeedBytes: need, FreeBytes: free, ReservedBytes: others}
	}
	return nil
}

// Resize changes the reservation to the need bytes still to be written. When they are not free it returns a
// NotEnoughSpaceError and leaves the reservation as it was.
func (r *SpaceReservation) Resize(need int64) error {
	d := r.disk
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(r.dir, need, r); err != nil {
		return err
	}
	if d.reserved == nil {
		d.reserved = map[*SpaceReservation]int64{}
	}
	d.reserved[r] = need
	return nil
}

// Release gives the space back. It is safe to repeat.
func (r *SpaceReservation) Release() {
	if r == nil {
		return
	}
	r.disk.mu.Lock()
	defer r.disk.mu.Unlock()
	delete(r.disk.reserved, r)
}
