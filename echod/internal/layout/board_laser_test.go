//go:build dot && cannoli && brownie && laser

package layout

import "testing"

func TestLaserBoard(t *testing.T) {
	if Model != "Echo 4 (laser)" || DefaultName != "Echo" {
		t.Errorf("model %q, name %q", Model, DefaultName)
	}
	if Board != boardLaser || !Cannoli() || !Brownie() || Churro() || Donut() || Cupcake() {
		t.Errorf("board %q cannoli %v brownie %v churro %v donut %v cupcake %v", Board, Cannoli(), Brownie(),
			Churro(), Donut(), Cupcake())
	}
}
