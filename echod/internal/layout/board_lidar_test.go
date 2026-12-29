//go:build dot && lidar

package layout

import "testing"

func TestLidarBoard(t *testing.T) {
	if Board != boardLidar || Model != "Echo Plus 2 (lidar)" || DefaultName != "Echo Plus" {
		t.Fatalf("board %q, model %q, name %q", Board, Model, DefaultName)
	}
	if !Lidar() || Cannoli() || Churro() || Brownie() || Donut() || Cupcake() || Radar() {
		t.Errorf("lidar %v cannoli %v churro %v brownie %v donut %v cupcake %v radar %v",
			Lidar(), Cannoli(), Churro(), Brownie(), Donut(), Cupcake(), Radar())
	}
}
