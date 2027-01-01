//go:build !dot && !panel

package touch

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

// Start opens the controller's node and reads its coordinate ranges.
func (s *Screen) Start(context.Context) error {
	find := input.Find
	name := deviceName
	edt := edtNamed(layout.AthenaMainline(), layout.CrownMainline())
	if edt {
		// TECHO5's mainline kernel: edt-ft5x06 names the same FocalTech "generic ft5x06 (<module id>)"
		find, name = input.FindPrefix, "generic ft5x06"
	}
	dev, err := find(name)
	if err != nil && edt {
		// The driver names module ids it knows by the panel instead: 0x43 is "EP0430M09"
		dev, err = input.Find("EP0430M09")
	}
	if layout.ThinkSmartKernel() {
		// The Himax panel's controller, or the FT8201 panel's, which edt-ft5x06 names by its module id.
		if dev, err = input.Find("Himax Touchscreen"); err != nil {
			dev, err = input.FindPrefix("generic ft5x06")
		}
	}
	if err != nil && goodixFallback(layout.Board, layout.CheckersMainline(), layout.SpotMainline()) {
		// A Show 5 or an Echo Spot on TECHO5's mainline kernel: the Goodix driver's own name.
		dev, err = input.Find("Goodix Capacitive TouchScreen")
	}
	if err != nil {
		return fmt.Errorf("touch: %w", err)
	}
	x, errX := dev.Abs(absMTPositionX)
	y, errY := dev.Abs(absMTPositionY)
	if errX != nil || errY != nil || x.Max <= x.Min || y.Max <= y.Min {
		// The panel's raw axes, from the device's hardware notes, when the controller will not say.
		x.Min, x.Max, y.Min, y.Max = 0, int32(rawFallbackW-1), 0, int32(rawFallbackH-1)
		slog.Warn("touch: using the documented ranges", "errX", errX, "errY", errY)
	}
	s.dev = dev
	s.rawW = int(x.Max-x.Min) + 1
	s.rawH = int(y.Max-y.Min) + 1
	slog.Info("touchscreen open", "device", dev.Path, "raw", fmt.Sprintf("%dx%d", s.rawW, s.rawH))
	return nil
}

func (s *Screen) Close() error {
	if s.dev == nil {
		return nil
	}
	err := s.dev.Close()
	s.dev = nil
	return err
}

// Run reads until ctx is canceled; the node is closed from the side to end the blocking read.
func (s *Screen) Run(ctx context.Context) error {
	dev := s.dev
	stop := context.AfterFunc(ctx, func() { _ = dev.Close() })
	defer stop()
	return s.track(ctx, dev.Path, dev.Read)
}

// edtNamed is whether the touchscreen goes by the mainline edt-ft5x06 driver's names: the Show 8s on
// 6.18, both with a FocalTech. That driver reports no keys, so buttons need not leave it out.
func edtNamed(athenaMainline, crownMainline bool) bool { return athenaMainline || crownMainline }

// goodixFallback is whether the board's touchscreen may be the mainline Goodix driver's, named
// "Goodix Capacitive TouchScreen" in place of the vendor kernel's name: the 2nd gen Show 5 (cronos)
// and, on 6.18 only, the 1st gen Show 5 (checkers) and the Echo Spot (rook): either on its 4.9
// kernel keeps exactly the vendor name.
func goodixFallback(board string, checkersMainline, spotMainline bool) bool {
	return board == "cronos" || (board == "checkers" && checkersMainline) || (board == "rook" && spotMainline)
}
