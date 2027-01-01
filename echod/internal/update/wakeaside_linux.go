package update

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/bootreason"
)

// WakeFiles is the store's copy of Amazon's wake engine, which can be held in memory while an update that
// has no room beside it is built (techo5-dot#189). Set by the feature that owns it (feature/firmware).
type WakeFiles struct {
	// Dir is the folder the copy is in, or "" when the unit has none.
	Dir func() string
	// Size is what the copy takes in memory.
	Size func() (int64, error)
	// SetAside moves it into memory, still in use, and frees its room. putBack writes it back; it can be
	// called again where it failed, and does nothing once it has succeeded.
	SetAside func(ctx context.Context) (putBack func() error, err error)
	// Away is whether the files are in memory, or not yet back in their place.
	Away func() bool
	// Recover puts back what is Away, where it can, and removes what an unfinished try left.
	Recover func()
}

// errWakeAside ends an install with nothing else tried in its place: Amazon's wake files are only in memory, or
// the device is going down. Any reboot, an install's own too, would lose imported words.
var errWakeAside = errors.New("update: Amazon's wake files are not back on the store yet")

// The install that has the wake files in memory now, for a restart to end (FinishWakeAside).
var (
	asideMu  sync.Mutex
	asideNow *asideRun
	// asideShut is set once a restart has begun: nothing is set aside any more.
	asideShut bool
)

type asideRun struct {
	stop    context.CancelFunc
	stopped bool // a restart ended it
	done    chan struct{}
}

// beginAside is the context an install sets the wake files aside and builds under, begun before the first of
// them moves. It is refused once a restart has begun.
func beginAside(ctx context.Context) (context.Context, *asideRun, error) {
	asideMu.Lock()
	defer asideMu.Unlock()
	if asideShut {
		return ctx, nil, fmt.Errorf("%w: the device is restarting", errWakeAside)
	}
	ctx, stop := context.WithCancel(ctx)
	r := &asideRun{stop: stop, done: make(chan struct{})}
	asideNow = r
	return ctx, r, nil
}

// end says the files are back, or as far back as the install could bring them, and whether a restart had
// ended the install.
func (r *asideRun) end() (stopped bool) {
	asideMu.Lock()
	defer asideMu.Unlock()
	if asideNow == r {
		asideNow = nil
		close(r.done)
	}
	return r.stopped
}

// FinishWakeAside is called before the device restarts or the daemon ends: an install that has the wake
// files in memory is ended, and waited for until they are back on the store, at most wakeFinishWait.
// Nothing is waited for at any other time. No install sets them aside after it.
func FinishWakeAside() {
	w := TheWakeFiles
	if !wakeAsideBoard || w == nil {
		return
	}
	asideMu.Lock()
	asideShut = true
	r := asideNow
	if r != nil {
		r.stopped = true
		r.stop()
	}
	asideMu.Unlock()
	if r != nil {
		slog.Warn("update: ended for a restart; putting Amazon's wake files back first")
		select {
		case <-r.done:
		case <-time.After(wakeFinishWait):
			slog.Error("update: Amazon's wake files were not back in time")
			return
		}
	}
	w.home()
}

// homeMu keeps two tries at bringing the files back from running at once: the second waits for the first,
// so a daemon that ends never leaves one half done.
var homeMu sync.Mutex

// home brings the files back where they are away and no install has them, clears what a try that was cut off
// left, and reports whether they are back.
func (w *WakeFiles) home() bool {
	homeMu.Lock()
	defer homeMu.Unlock()
	w.Recover()
	return !w.Away()
}

func init() { bootreason.BeforeRebootWait(FinishWakeAside) }

var (
	// TheWakeFiles is the unit's, nil where nothing offers them.
	TheWakeFiles *WakeFiles

	// wakeAsideBoard is a board whose updates may set them aside (inplace_donut_linux.go).
	wakeAsideBoard bool
)

const (
	// wakeAsideFloor is the memory that stays available beside the copy and the blobs held in memory.
	wakeAsideFloor int64 = 64 << 20
	// wakeAsideLeast is what has to be left on the store, as worked out beforehand, once the files are back.
	wakeAsideLeast int64 = 2 << 20
	// wakeBackSpare is what has to be free beyond the files as they are put back beside the new slot, for
	// the unit's own state.
	wakeBackSpare int64 = 1 << 20
)

var (
	// wakeFinishWait bounds the wait of a restart for the files: removing what was built, and about 37 MB
	// written and compressed.
	wakeFinishWait = 2 * time.Minute
	// wakeAgain is how long after a failed try the files are tried again.
	wakeAgain = time.Minute
	// recoverLater goes on trying in the background.
	recoverLater = func() { go recoverWakeAside() }
)

// wakeAsideRoom is whether an update that needs need bytes on the store fits once the wake files (which
// give back wake, held to creditShare) and the other slot (credit, the same) are out of the way, and
// whether the files will fit again beside the new slot. The first is held to the cautious numbers of any
// delta. The second cannot be, or no store it is for would pass: it takes the slot's whole estimate and
// leaves out the margin and the sync interval. It is only a reason not to begin: the files are put back
// before the new slot is used, and where they do not fit the new slot goes, not they.
func wakeAsideRoom(free, need, credit, wake int64) error {
	if free < 0 {
		return errSpaceUnread
	}
	if have := free + credit + wake; have < need {
		return fmt.Errorf("update: even with Amazon's wake files out of the way %d bytes would be free, and the new slot needs about %d", have, need)
	}
	if left := free + credit*100/creditShare - (need - deltaSyncEvery - slotMargin); left < wakeAsideLeast {
		return fmt.Errorf("update: Amazon's wake files would not fit again beside the new slot (%d bytes left)", left)
	}
	return nil
}

// setWakeAside sets the wake files aside for a delta of need bytes that deltaWhere refused, when that
// makes the room. blobs is the largest blob the build holds in memory. An error means that nothing was
// changed, or is errWakeAside. wake is what the files are worked out to take on the store, in full.
func setWakeAside(ctx context.Context, free, need int64, sp spareSlot, blobs int64) (putBack func() error, wake int64, err error) {
	w := TheWakeFiles
	if !wakeAsideBoard || w == nil {
		return nil, 0, errors.New("not on this device")
	}
	dir := w.Dir()
	if dir == "" {
		return nil, 0, errors.New("this unit has no copy of Amazon's wake engine")
	}
	credit := flashEstimate(dir)
	if err := wakeAsideRoom(free, need, spareFreed(sp), credit); err != nil {
		return nil, 0, err
	}
	size, err := w.Size()
	if err != nil {
		return nil, 0, err
	}
	if avail, want := memAvailable(), size+blobs+wakeAsideFloor; avail < want {
		return nil, 0, fmt.Errorf("update: %d bytes of memory available, and holding Amazon's wake files takes %d", avail, want)
	}
	slog.Info("update: setting Amazon's wake files aside in memory to make room", "free", free, "need", need, "bytes", size)
	putBack, err = w.SetAside(ctx)
	if err != nil && w.Away() {
		return nil, 0, fmt.Errorf("%w: %w", errWakeAside, err)
	}
	return putBack, credit * 100 / creditShare, err
}
