//go:build dot && cannoli && brownie && !laser

package layout

import (
	"os"
	"testing"
)

func TestBrownieBoard(t *testing.T) {
	if Board != boardBrownie || !Cannoli() || !Brownie() || Donut() || Cupcake() {
		t.Errorf("board %q cannoli %v brownie %v donut %v cupcake %v", Board, Cannoli(), Brownie(), Donut(), Cupcake())
	}
}

func TestWithClock(t *testing.T) {
	const (
		id   = "/proc/idme/device_type_id"
		tree = "/proc/device-tree/compatible"
	)
	for _, test := range []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"the clock's product id", map[string]string{id: "A2H4LV5GIZ1JFT\x00"}, true},
		{"the clock's device tree", map[string]string{tree: "amzn,ganache-mt8512-nand-pvt\x00mediatek,mt8512\x00"}, true},
		{"the Dot without a clock", map[string]string{id: "A2U21SRK4QGSE1", tree: "amzn,brownie-mt8512\x00mediatek,mt8512\x00"}, false},
		{"nothing to read", nil, false},
	} {
		got := withClock(func(path string) ([]byte, error) {
			if s, ok := test.files[path]; ok {
				return []byte(s), nil
			}
			return nil, os.ErrNotExist
		})
		if got != test.want {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
}
