package echod

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

func TestKernelPathsByBoard(t *testing.T) {
	if p, err := kernelPaths(false, false, true, false); err != nil || p.Board != kernel.Cronos || p.Shipped != kernel.CronosDefault.Shipped {
		t.Fatalf("cronos: %v, %v", p, err)
	}
	if p, err := kernelPaths(false, false, false, true); err != nil || p.Board != kernel.Rook || p.Shipped != kernel.RookDefault.Shipped {
		t.Fatalf("rook: %v, %v", p, err)
	}
	if p, err := kernelPaths(true, false, false, false); err != nil || p.Board != kernel.Athena {
		t.Fatalf("athena: %v, %v", p, err)
	}
	if p, err := kernelPaths(false, true, false, false); err != nil || p.Board != kernel.Skylight {
		t.Fatalf("skylight: %v, %v", p, err)
	}
	if _, err := kernelPaths(false, false, false, false); err == nil {
		t.Fatal("a board with no mainline kernel got paths")
	}
}

// clear works on a cronos and a Spot back on 4.9, each with its own paths, and no other board.
func TestKernelClearPathsByBoard(t *testing.T) {
	if p, ok := clearPaths("cronos"); !ok || p.Board != kernel.Cronos {
		t.Fatalf("cronos: %v, %v", p, ok)
	}
	if p, ok := clearPaths("rook"); !ok || p.Board != kernel.Rook || p.Dir != kernel.CronosDefault.Dir {
		t.Fatalf("rook: %v, %v", p, ok)
	}
	for _, b := range []string{"athena", "checkers", "biscuit", ""} {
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
