//go:build dot && cannoli && churro

package layout

import "testing"

func TestChurroBoard(t *testing.T) {
	if Board != boardChurro || Model != "Echo Pop (churro)" || DefaultName != "Echo Pop" {
		t.Fatalf("board %q, model %q, name %q", Board, Model, DefaultName)
	}
	if !Cannoli() || !Churro() || Brownie() || Donut() || Cupcake() || Radar() {
		t.Errorf("cannoli %v churro %v brownie %v donut %v cupcake %v radar %v",
			Cannoli(), Churro(), Brownie(), Donut(), Cupcake(), Radar())
	}
}
