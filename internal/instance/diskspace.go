package instance

import (
	"fmt"
	"math"
	"slices"
	"sync"

	"github.com/valminhq/valmin/internal/errcode"
)

// DiskSpace keeps account of the free space that running jobs are going to use, so that two of them never count
// on the same bytes. It keeps one account for all disks, which can only refuse too early. The zero value is ready
// to use.
type DiskSpace struct {
	// Free reads the free bytes of the disk a directory is on; nil asks the disk.
	Free func(dir string) (uint64, error)

	mu       sync.Mutex
	reserved map[*SpaceReservation]spaceHeld
	// given counts the bytes jobs ever gave back, most of them because they were written.
	given int64
}

// spaceHeld is what one reservation holds: bytes of its own, and shared bytes that every reservation with the
// same key writes only once between them.
type spaceHeld struct {
	own, shared int64
	key         string
}

// SpaceReservation is the space one job is going to use. A nil one holds nothing.
type SpaceReservation struct {
	disk *DiskSpace
	dir  string
	// plan is what Reserve asks for, and also what a part of it needs on other folders' disks.
	plan spaceHeld
	also []folderNeed
	// within is the reservation of the job this one's is a step of, and taken what was moved here from it.
	within *SpaceReservation
	taken  spaceHeld
}

// folderNeed is what a job writes in one folder.
type folderNeed struct {
	dir   string
	bytes int64
}

// NotEnoughSpaceError refuses work that the disk has no room for.
type NotEnoughSpaceError struct {
	NeedBytes, FreeBytes int64
	// ReservedBytes is the part of the free space that other jobs are going to use.
	ReservedBytes int64
}

// Code is the code a job refused with e fails or is skipped under.
func (e *NotEnoughSpaceError) Code() errcode.Code { return errcode.InsufficientDisk }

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
	r := d.Plan(dir, need)
	if err := r.Reserve(); err != nil {
		return nil, err
	}
	return r, nil
}

// Check is Reserve without setting anything aside.
func (d *DiskSpace) Check(dir string, need int64) error { return d.Plan(dir, need).Check() }

// Plan returns a reservation of need bytes that holds nothing until its own Reserve.
func (d *DiskSpace) Plan(dir string, need int64) *SpaceReservation {
	return &SpaceReservation{disk: d, dir: dir, plan: spaceHeld{own: need}}
}

// Sharing adds bytes to the plan r that all jobs naming key write only once between them, such as one download,
// and returns r.
func (r *SpaceReservation) Sharing(key string, bytes int64) *SpaceReservation {
	r.plan.key, r.plan.shared = key, bytes
	return r
}

// Also says that need bytes of the plan r go to dir, which can be on another disk, and returns r.
func (r *SpaceReservation) Also(dir string, need int64) *SpaceReservation {
	r.also = append(r.also, folderNeed{dir: dir, bytes: need})
	return r
}

// Within makes the plan r a step of the job that reserved parent: it takes its bytes from there as far as they
// go. It returns r. A nil parent changes nothing.
func (r *SpaceReservation) Within(parent *SpaceReservation) *SpaceReservation {
	r.within = parent
	return r
}

// Reserve sets the planned bytes aside, as DiskSpace.Reserve does.
func (r *SpaceReservation) Reserve() error { return r.hold(r.plan) }

// Check is Reserve without setting anything aside.
func (r *SpaceReservation) Check() error {
	disks := r.read(r.plan)
	r.disk.mu.Lock()
	defer r.disk.mu.Unlock()
	return r.check(r.plan, disks)
}

// Resize changes the job's own bytes still to be written to need. When they are not free it returns a
// NotEnoughSpaceError and leaves the reservation as it was.
func (r *SpaceReservation) Resize(need int64) error { return r.hold(spaceHeld{own: need}) }

func (r *SpaceReservation) hold(want spaceHeld) error {
	d, disks := r.disk, r.read(want)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := r.check(want, disks); err != nil {
		return err
	}
	if d.reserved == nil {
		d.reserved = map[*SpaceReservation]spaceHeld{}
	}
	d.change(func() {
		if _, held := d.reserved[r]; !held {
			r.take(want)
		}
		d.reserved[r] = want
	})
	return nil
}

// take moves what of want the job r is a step of has reserved here. The caller holds the disk's mu.
func (r *SpaceReservation) take(want spaceHeld) {
	parent, ok := r.disk.reserved[r.within]
	if !ok {
		return
	}
	r.taken = spaceHeld{own: min(parent.own, want.own)}
	if parent.key == want.key {
		r.taken.shared = min(parent.shared, want.shared)
	}
	parent.own -= r.taken.own
	parent.shared -= r.taken.shared
	r.disk.reserved[r.within] = parent
}

// freeSpace is what a disk said it has free, or why it did not, and how much jobs had given back until then.
type freeSpace struct {
	bytes int64
	given int64
	err   error
}

// read asks the disk of each folder that want and the parts of r write to. It runs before mu is taken, so that a
// disk that does not answer holds up nobody else.
func (r *SpaceReservation) read(want spaceHeld) map[string]freeSpace {
	disks := map[string]freeSpace{}
	if want.own+want.shared > 0 {
		disks[r.dir] = r.disk.read(r.dir)
	}
	for _, folder := range r.also {
		if folder.bytes > 0 {
			disks[folder.dir] = r.disk.read(folder.dir)
		}
	}
	return disks
}

// check compares want with the free space in disks that no other reservation holds. The caller holds the disk's
// mu.
func (r *SpaceReservation) check(want spaceHeld, disks map[string]freeSpace) error {
	need := want.own + max(0, want.shared-r.disk.shared(want.key, r))
	if _, held := r.disk.reserved[r]; !held {
		need -= min(r.disk.reserved[r.within].own, want.own)
	}
	if err := r.disk.fits(disks[r.dir], need, r); err != nil {
		return err
	}
	for _, folder := range r.also {
		if err := r.disk.fits(disks[folder.dir], folder.bytes, r, r.within); err != nil {
			return err
		}
	}
	return nil
}

// fits returns a NotEnoughSpaceError when free has no room for need bytes beside every reservation but own.
// Nothing always fits. The caller holds mu.
func (d *DiskSpace) fits(free freeSpace, need int64, own ...*SpaceReservation) error {
	if need <= 0 {
		return nil
	}
	if free.err != nil {
		return free.err
	}
	if others := d.others(own...); d.left(free)-others < need {
		return &NotEnoughSpaceError{NeedBytes: need, FreeBytes: d.left(free), ReservedBytes: others}
	}
	return nil
}

// Grow adds bytes to what r holds without looking at the disk, for a job that is about to delete as much.
func (r *SpaceReservation) Grow(bytes int64) { r.adjust(func(h *spaceHeld) { h.own += bytes }) }

// Keep lowers the job's own bytes to the need bytes still to be written, without looking at the disk. It never
// raises them.
func (r *SpaceReservation) Keep(need int64) {
	r.adjust(func(h *spaceHeld) { h.own = min(h.own, max(need, 0)) })
}

// KeepShared lowers the bytes that r and every other reservation with its key share to the need bytes still to
// be written.
func (r *SpaceReservation) KeepShared(need int64) {
	if r == nil {
		return
	}
	r.disk.mu.Lock()
	defer r.disk.mu.Unlock()
	r.disk.change(func() {
		for other, held := range r.disk.reserved {
			if held.key == r.plan.key {
				held.shared = min(held.shared, max(need, 0))
				r.disk.reserved[other] = held
			}
		}
	})
}

// Shared says the bytes the job shares with others are written.
func (r *SpaceReservation) Shared() { r.adjust(func(h *spaceHeld) { h.shared = 0 }) }

// adjust applies change to what r holds, and does nothing when that is nothing.
func (r *SpaceReservation) adjust(change func(*spaceHeld)) {
	if r == nil {
		return
	}
	r.disk.mu.Lock()
	defer r.disk.mu.Unlock()
	if held, ok := r.disk.reserved[r]; ok {
		change(&held)
		r.disk.change(func() { r.disk.reserved[r] = held })
	}
}

// Cancel is Release for a job that never ran: what it took from the job it is a step of goes back there.
func (r *SpaceReservation) Cancel() {
	if r == nil {
		return
	}
	r.disk.mu.Lock()
	defer r.disk.mu.Unlock()
	delete(r.disk.reserved, r)
	if parent, ok := r.disk.reserved[r.within]; ok {
		parent.own += r.taken.own
		parent.shared += r.taken.shared
		r.disk.reserved[r.within] = parent
	}
	r.taken = spaceHeld{}
}

// Release gives the space back. It is safe to repeat.
func (r *SpaceReservation) Release() {
	if r == nil {
		return
	}
	r.disk.mu.Lock()
	defer r.disk.mu.Unlock()
	r.disk.change(func() { delete(r.disk.reserved, r) })
}

// change runs fn, which changes what is reserved, and counts what it gives back. The caller holds mu.
func (d *DiskSpace) change(fn func()) {
	before := d.others()
	fn()
	d.given += max(before-d.others(), 0)
}

// left is what remains of free now. Bytes that jobs gave back after the disk was asked may have been written
// since, so they count as used. The caller holds mu.
func (d *DiskSpace) left(free freeSpace) int64 { return free.bytes - (d.given - free.given) }

// Unreserved is the free space on dir's disk that no job has reserved.
func (d *DiskSpace) Unreserved(dir string) (uint64, error) {
	free := d.read(dir)
	d.mu.Lock()
	defer d.mu.Unlock()
	return uint64(max(d.left(free)-d.others(), 0)), free.err
}

// read asks the disk dir is on for its free space.
func (d *DiskSpace) read(dir string) freeSpace {
	read := d.Free
	if read == nil {
		read = FreeSpace
	}
	d.mu.Lock()
	given := d.given
	d.mu.Unlock()
	size, err := read(dir)
	if err != nil {
		return freeSpace{err: fmt.Errorf("read the free disk space: %w", err)}
	}
	return freeSpace{bytes: int64(min(size, math.MaxInt64)), given: given}
}

// others is what every reservation but own holds. The caller holds mu.
func (d *DiskSpace) others(own ...*SpaceReservation) int64 {
	var others int64
	keys := map[string]bool{}
	for r, held := range d.reserved {
		if !slices.Contains(own, r) {
			others += held.own
			keys[held.key] = true
		}
	}
	for key := range keys {
		others += d.shared(key, own...)
	}
	return others
}

// shared is the most that any reservation but own holds under key. The caller holds mu.
func (d *DiskSpace) shared(key string, own ...*SpaceReservation) int64 {
	var most int64
	for r, held := range d.reserved {
		if held.key == key && !slices.Contains(own, r) {
			most = max(most, held.shared)
		}
	}
	return most
}
