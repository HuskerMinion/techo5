//go:build dot && cannoli && brownie && !laser

package layout

import "testing"

func TestBrownieBoard(t *testing.T) {
	if Board != boardBrownie || !Cannoli() || !Brownie() || Donut() || Cupcake() {
		t.Errorf("board %q cannoli %v brownie %v donut %v cupcake %v", Board, Cannoli(), Brownie(), Donut(), Cupcake())
	}
}
