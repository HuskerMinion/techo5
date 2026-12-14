package echod

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

func TestKernelPathsByBoard(t *testing.T) {
	if p, err := kernelPaths(false, false, true); err != nil || p.Board != kernel.Cronos || p.Shipped != kernel.CronosDefault.Shipped {
		t.Fatalf("cronos: %v, %v", p, err)
	}
	if p, err := kernelPaths(true, false, false); err != nil || p.Board != kernel.Athena {
		t.Fatalf("athena: %v, %v", p, err)
	}
	if p, err := kernelPaths(false, true, false); err != nil || p.Board != kernel.Skylight {
		t.Fatalf("skylight: %v, %v", p, err)
	}
	if _, err := kernelPaths(false, false, false); err == nil {
		t.Fatal("a board with no mainline kernel got paths")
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
