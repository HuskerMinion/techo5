package echod

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/feature/busy"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bootreason"
	"github.com/HuskerMinion/techo5/echod/internal/update"
	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

// newKernelCmd is the kernel update of the units on TECHO5's own mainline kernel (update/kernel): the
// 2nd gen Show 8's boot partition, the Skylight Calendar 15's recovery partition. etc/techo5/boot.sh
// runs it where device.conf says KERNEL_UPDATE: boot early at every boot, settled and then apply once
// the daemon has settled on a good slot, and noroute when a trial boot had everything but a network.
func newKernelCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "kernel",
		Short: "TECHO5's own kernel (2nd gen Show 8, Skylight): the one the root filesystem carries, on trial like a slot",
	}
	paths := func() (kernel.Paths, error) {
		p, err := kernelPaths(layout.AthenaMainline(), layout.Skylight(), layout.CronosMainline(), layout.SpotMainline(), layout.CheckersMainline(), layout.CrownMainline())
		if err != nil {
			return p, err
		}
		dev, err := kernel.PartitionDevice(p.Board.Partition())
		if err != nil {
			return p, err
		}
		p.Boot = dev
		return p, nil
	}
	// reboot restarts the device, leaving why for the next boot's reason.
	reboot := bootreason.Reboot
	status := &cobra.Command{
		Use:   "status",
		Short: "The kernel's trial state and the kernel this slot carries",
		RunE: func(*cobra.Command, []string) error {
			board49 := layout.Board
			if layout.ShowMainline() || layout.SpotMainline() {
				board49 = ""
			}
			p, err := statusPaths(paths, board49)
			if err != nil {
				return err
			}
			fmt.Print(kernel.Status(p))
			return nil
		},
	}
	boot := &cobra.Command{
		Use:   "boot",
		Short: "Take a try for a kernel on trial; put the previous one back when it has none left",
		RunE: func(*cobra.Command, []string) error {
			p, err := paths()
			if err != nil {
				return err
			}
			again, err := kernel.Boot(p)
			if err != nil {
				return err
			}
			if again {
				return reboot(bootreason.Recovery)
			}
			return nil
		},
	}
	settled := &cobra.Command{
		Use:   "settled",
		Short: "The daemon settled: a kernel on trial is good",
		RunE: func(*cobra.Command, []string) error {
			p, err := paths()
			if err != nil {
				return err
			}
			return kernel.Settled(p)
		},
	}
	noroute := &cobra.Command{
		Use:   "noroute",
		Short: "This boot of a kernel on trial had everything but a network: if every try ends so, it is not marked bad",
		RunE: func(*cobra.Command, []string) error {
			p, err := paths()
			if err != nil {
				return err
			}
			return kernel.NoRoute(p)
		},
	}
	apply := &cobra.Command{
		Use:   "apply",
		Short: "Write this slot's kernel to its partition when that holds another one, and reboot",
		RunE: func(*cobra.Command, []string) error {
			p, err := paths()
			if err != nil {
				return err
			}
			written, err := kernel.Apply(p)
			if err != nil {
				return err
			}
			if written {
				// boot.sh looked just before this, but writing takes a while: an alarm or timer that
				// started meanwhile, or is about to, is let finish first (not forever).
				for end := time.Now().Add(10 * time.Minute); busy.RingsNow(busy.Path) && time.Now().Before(end); {
					time.Sleep(2 * time.Second)
				}
				kernel.Log("rebooting into the new kernel")
				return reboot(bootreason.Update)
			}
			return nil
		},
	}
	var to49, to618 bool
	restore := &cobra.Command{
		Use:   "restore",
		Short: "Put the kernel the last update replaced back (from the USB shell), and never write this one again",
		RunE: func(*cobra.Command, []string) error {
			if to49 && to618 {
				return errors.New("--to-4.9 and --to-6.18 are exclusive")
			}
			if to618 {
				// On 4.9 layout says nothing is mainline, so paths() has none: the cronos's are taken here.
				if layout.CronosMainline() || layout.Board != "cronos" {
					return errors.New("--to-6.18 runs on a 2nd gen Show 5 that boots 4.9 from slot a or b")
				}
				// It writes a 6.18 slot's kernel and boot volume: not while a move to 6.18 runs, and under the update lock.
				lock, release, err := update.LockStore()
				if err != nil {
					return err
				}
				defer release()
				kernel.LockFile = lock
				p := kernel.CronosDefault
				dev, err := kernel.PartitionDevice(p.Board.Partition())
				if err != nil {
					return err
				}
				p.Boot = dev
				if err := kernel.RestoreTo618(p); err != nil {
					return err
				}
				kernel.Log("the 6.18 kernel is written and on trial; rebooting into it (a failed trial puts 4.9 and its slot back)")
				return reboot(bootreason.Restart)
			}
			p, err := paths()
			if err != nil {
				return err
			}
			if to49 {
				if err := kernel.RestoreTo49(p); err != nil {
					return err
				}
				kernel.Log("the 4.9 kernel is back; rebooting into it (slots a and b are untouched)")
				return reboot(bootreason.Restart)
			}
			if err := kernel.Restore(p); err != nil {
				return err
			}
			kernel.Log("the previous kernel is back; rebooting into it")
			return reboot(bootreason.Restart)
		},
	}
	restore.Flags().BoolVar(&to49, "to-4.9", false, "Show 5, 1st gen Show 8 or Echo Spot on 6.18: write the kept 4.9 boot image back and boot 4.9 on its own slots")
	restore.Flags().BoolVar(&to618, "to-6.18", false, "2nd gen Show 5 on 4.9: write the kept 6.18 slot's kernel on trial and boot it (4.9 and its slot come back if it fails)")
	// stage is the update of the 6.18 pair (the Show 5s, 1st gen Show 8, Echo Spot) done by hand (the host's cronos-618-slot.sh
	// uses it the way the daemon's updater does): the kernel the new slot carries, on trial, with the
	// slot it replaces named so that a failed trial puts back both. Written, not rebooted: the caller
	// has made the new slot active first, and reboots.
	stage := &cobra.Command{
		Use:   "stage <slot directory> <slot to go back to: 618 or 618b>",
		Short: "Show 5, 1st gen Show 8 or Echo Spot on 6.18: write the kernel a freshly installed slot carries, on trial with its slot",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if !layout.ShowMainline() && !layout.SpotMainline() {
				return errors.New("only a Show 5, a 1st gen Show 8 or an Echo Spot on TECHO5's 6.18 kernel stages a kernel with its slot")
			}
			p, err := paths()
			if err != nil {
				return err
			}
			written, err := kernel.Prepare(p, args[0], args[1])
			if err != nil {
				return err
			}
			if written {
				kernel.Log("the slot's kernel is written and on trial; reboot to use it")
			} else {
				kernel.Log("the slot's kernel is the one running; nothing written")
			}
			return nil
		},
	}
	// clear is for the old kernel: a Show 5 or a Spot back on 4.9 with a trial state left over (an install that
	// failed after seeding, or a fastboot rescue) cannot take a slot update until it is gone. It only
	// removes the state files, and refuses on any mainline kernel, where restore and settled apply.
	clear := &cobra.Command{
		Use:   "clear",
		Short: "On the old kernel (4.9): drop a leftover kernel trial state, which blocks slot updates",
		RunE: func(*cobra.Command, []string) error {
			if layout.AthenaMainline() || layout.ShowMainline() || layout.SpotMainline() || layout.Skylight() {
				return errors.New("this unit runs TECHO5's own kernel; the trial is settled or restored, not cleared")
			}
			p, ok := clearPaths(layout.Board)
			if !ok {
				return errors.New("only a Show 5, a 1st gen Show 8 or an Echo Spot back on its 4.9 kernel clears a kernel trial state")
			}
			// The boot partition by name, as every other subcommand has it: without it Clear could never
			// read the partition, so a leftover mark of an unfinished write would never go.
			dev, err := kernel.PartitionDevice(p.Board.Partition())
			if err != nil {
				return err
			}
			p.Boot = dev
			if err := kernel.Clear(p); err != nil {
				return err
			}
			kernel.Log("the kernel trial state is cleared")
			return nil
		},
	}
	c.AddCommand(status, boot, settled, noroute, apply, restore, stage, clear)
	return c
}

// statusPaths is paths() for `kernel status`, which also answers on a 2nd gen Show 5 and an Echo Spot that
// run 4.9: there layout says nothing is mainline, so paths() has none, yet the state directory (the choice of
// 4.9, a way back to 6.18 begun) is the same one. Every other board is as paths() has it.
func statusPaths(paths func() (kernel.Paths, error), board49 string) (kernel.Paths, error) {
	p, err := paths()
	if err == nil {
		return p, nil
	}
	if p49, ok := clearPaths(board49); ok {
		p = p49
		if dev, derr := kernel.PartitionDevice(p.Board.Partition()); derr == nil {
			p.Boot = dev
		}
		return p, nil
	}
	return p, err
}

// kernelPaths is whose kernel this unit updates, by the board it is: the 2nd gen Show 8, the 2nd gen
// Show 5 and the Echo Spot on their mainline kernels, the Skylight, the 1st gen Show 5 and Show 8 on their own; any
// other board has none.
func kernelPaths(athena, skylight, cronos, rook, checkers, crown bool) (kernel.Paths, error) {
	switch {
	case athena:
		return kernel.Default, nil
	case skylight:
		return kernel.SkylightDefault, nil
	case cronos:
		return kernel.CronosDefault, nil
	case rook:
		return kernel.RookDefault, nil
	case checkers:
		return kernel.CheckersDefault, nil
	case crown:
		return kernel.CrownDefault, nil
	}
	return kernel.Paths{}, errors.New("only the Show 8s, the Show 5s and the Echo Spot on TECHO5's mainline kernel and the Skylight update their kernel")
}

// clearPaths are the kernel paths clear works on for a unit of this board back on its 4.9 kernel: a
// Show 5's, the 1st gen Show 8's or the Echo Spot's; ok false for any other board.
func clearPaths(board string) (kernel.Paths, bool) {
	switch board {
	case "cronos":
		return kernel.CronosDefault, true
	case "rook":
		return kernel.RookDefault, true
	case "checkers":
		return kernel.CheckersDefault, true
	case "crown":
		return kernel.CrownDefault, true
	}
	return kernel.Paths{}, false
}
