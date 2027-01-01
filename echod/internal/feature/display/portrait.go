//go:build !dot && !spot && !panel

package display

import "github.com/HuskerMinion/techo5/echod/internal/hardware/screen"

// Portrait is a TECHO5 Panel's alone (portrait_panel.go, docs/panel-portrait-plan.md): a tablet stood
// on end. No Echo's canvas is taller than it is wide, and these are the calls the shared code makes
// into it, each a constant here, so nothing of it is in any other build.

// portraitBegin is the start of a frame.
func (d *Display) portraitBegin() {}

// portraitAim is whether the frame is to be made again, for a canvas that changed shape: never.
func (d *Display) portraitAim(*scene) bool { return false }

// dashPutBy is whether a tall dashboard is put by for what is over it: never.
func (d *Display) dashPutBy(_ *scene, tall bool) bool { return false }

// streamSize is the size the streamed dashboard is asked for at: the renderer's.
func (d *Display) streamSize() (w, h int) { return d.r.w, d.r.h }

// landscapeSize is the panel's size as what goes by size sees it: its own.
func landscapeSize(_ *screen.Device, w, h int) (int, int) { return w, h }

// surfaceSize is the size home is told the screen has: the panel's own.
func surfaceSize(_ *screen.Device, w, h int) (int, int) { return w, h }

// tesseraSize is the size Tessera is told the screen has: the panel's own.
func tesseraSize(_ *screen.Device, w, h int) (int, int) { return w, h }

// lookSize is the size a renderer's calendar look goes by: its own.
func lookSize(w, h int) (int, int) { return w, h }

// touchHeld is f as the touchscreen calls it: f itself. The renderer is set once, at Start.
func touchHeld[T any](f func(T)) func(T) { return f }

// rendererHold and rendererLet are the same for a Bluetooth keyboard's key: nothing.
func rendererHold() {}

func rendererLet() {}
