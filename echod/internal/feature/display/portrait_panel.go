//go:build panel

package display

import "github.com/HuskerMinion/techo5/echod/internal/hardware/screen"

// Portrait on a TECHO5 Panel (docs/panel-portrait-plan.md): a tablet stood on end. These are the calls
// the shared code makes into it. This commit only puts the calls in place: each does here what its
// twin in portrait.go does on every other device, and the commit after it builds portrait behind them.

// portraitBegin is the start of a frame.
func (d *Display) portraitBegin() {}

// portraitAim is whether the frame is to be made again, for a canvas that changed shape: never.
func (d *Display) portraitAim(*scene) bool { return false }

// dashPutBy is whether the streamed dashboard is put by for what is over it: never.
func (d *Display) dashPutBy(_ *scene, streamed bool) bool { return false }

// streamSize is the size the streamed dashboard is asked for at: the renderer's.
func (d *Display) streamSize() (w, h int) { return d.r.w, d.r.h }

// landscapeSize is the panel's size as what goes by size sees it: its own.
func landscapeSize(_ *screen.Device, w, h int) (int, int) { return w, h }

// surfaceSize is the size home is told the screen has: the panel's own.
func surfaceSize(_ *screen.Device, w, h int) (int, int) { return w, h }

// lookSize is the size a renderer's calendar look goes by: its own.
func lookSize(w, h int) (int, int) { return w, h }
