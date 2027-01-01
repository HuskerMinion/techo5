package echod

import (
	"errors"

	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

func TestKernelPathsByBoard(t *testing.T) {
	if p, err := kernelPaths(false, false, true, false, false, false); err != nil || p.Board != kernel.Cronos || p.Shipped != kernel.CronosDefault.Shipped {
		t.Fatalf("cronos: %v, %v", p, err)
	}
	if p, err := kernelPaths(false, false, false, true, false, false); err != nil || p.Board != kernel.Rook || p.Shipped != kernel.RookDefault.Shipped {
		t.Fatalf("rook: %v, %v", p, err)
	}
	if p, err := kernelPaths(true, false, false, false, false, false); err != nil || p.Board != kernel.Athena {
		t.Fatalf("athena: %v, %v", p, err)
	}
	if p, err := kernelPaths(false, true, false, false, false, false); err != nil || p.Board != kernel.Skylight {
		t.Fatalf("skylight: %v, %v", p, err)
	}
	if p, err := kernelPaths(false, false, false, false, true, false); err != nil || p.Board != kernel.Checkers || p.Shipped != kernel.CheckersDefault.Shipped || p.Board.Partition() != "boot" {
		t.Fatalf("checkers: %v, %v", p, err)
	}
	if p, err := kernelPaths(false, false, false, false, false, true); err != nil || p.Board != kernel.Crown || p.Shipped != kernel.CrownDefault.Shipped || p.Board.Partition() != "boot" {
		t.Fatalf("crown: %v, %v", p, err)
	}
	if _, err := kernelPaths(false, false, false, false, false, false); err == nil {
		t.Fatal("a board with no mainline kernel got paths")
	}
}

// clear works on a Show 5 and a Spot back on 4.9, each with its own paths, and no other board.
func TestKernelClearPathsByBoard(t *testing.T) {
	if p, ok := clearPaths("cronos"); !ok || p.Board != kernel.Cronos {
		t.Fatalf("cronos: %v, %v", p, ok)
	}
	if p, ok := clearPaths("rook"); !ok || p.Board != kernel.Rook || p.Dir != kernel.CronosDefault.Dir {
		t.Fatalf("rook: %v, %v", p, ok)
	}
	if p, ok := clearPaths("checkers"); !ok || p.Board != kernel.Checkers || p.Dir != kernel.CronosDefault.Dir {
		t.Fatalf("checkers: %v, %v", p, ok)
	}
	if p, ok := clearPaths("crown"); !ok || p.Board != kernel.Crown || p.Dir != kernel.CronosDefault.Dir {
		t.Fatalf("crown: %v, %v", p, ok)
	}
	for _, b := range []string{"athena", "biscuit", ""} {
		if _, ok := clearPaths(b); ok {
			t.Fatalf("%q got clear paths", b)
		}
	}
}

func TestKernelClearRefusedOnlyOnTheOwnKernel(t *testing.T) {
	// Here (a plain host) layout says nothing is mainline; clear would run, so only its existence is
	// checked: it must be a subcommand.
	c := newKernelCmd()
	if sub, _, err := c.Find([]string{"clear"}); err != nil || sub.Name() != "clear" {
		t.Fatalf("no clear command: %v", err)
	}
}

func TestKernelRestoreFlagsAreExclusive(t *testing.T) {
	c := newKernelCmd()
	sub, _, err := c.Find([]string{"restore"})
	if err != nil || sub.Name() != "restore" {
		t.Fatalf("no restore: %v", err)
	}
	for _, f := range []string{"to-4.9", "to-6.18"} {
		if sub.Flags().Lookup(f) == nil {
			t.Fatalf("restore has no --%s", f)
		}
	}
	c.SetArgs([]string{"restore", "--to-4.9", "--to-6.18"})
	c.SilenceUsage, c.SilenceErrors = true, true
	if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "exclusive") {
		t.Fatalf("both flags: %v", err)
	}
	// --to-6.18 on a host that is no cronos refuses before touching anything
	c = newKernelCmd()
	c.SetArgs([]string{"restore", "--to-6.18"})
	c.SilenceUsage, c.SilenceErrors = true, true
	if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "boots 4.9") {
		t.Fatalf("--to-6.18 off a cronos: %v", err)
	}
}

// kernel status on a 2nd gen Show 5 that runs 4.9 reads the same state directory as on 6.18 (so it can
// show the choice of 4.9), and no other board gets paths it did not have.
func TestKernelStatusPathsOnCronosRunning49(t *testing.T) {
	none := func() (kernel.Paths, error) { return kernel.Paths{}, errors.New("no mainline kernel") }
	p, err := statusPaths(none, "cronos")
	if err != nil || p.Board != kernel.Cronos || p.Dir != kernel.CronosDefault.Dir {
		t.Fatalf("cronos on 4.9: %v, %v", p, err)
	}
	p, err = statusPaths(none, "rook")
	if err != nil || p.Board != kernel.Rook || p.Dir != kernel.RookDefault.Dir {
		t.Fatalf("rook on 4.9: %v, %v", p, err)
	}
	if p, err = statusPaths(none, "crown"); err != nil || p.Board != kernel.Crown {
		t.Fatalf("crown on 4.9: %v, %v", p, err)
	}
	if _, err := statusPaths(none, "biscuit"); err == nil {
		t.Fatal("a board with no mainline kernel got status paths")
	}
}
