//go:build !dot

package display

import (
	"path/filepath"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// Bass and treble changed on the screen reach Home Assistant's numbers too (#1212), and stop at the
// ends of their range.
func TestToneChangedOnTheScreenReachesHomeAssistant(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	nums := map[string]*esphome.Number{}
	for _, e := range media.Get().Entities() {
		if n, ok := e.(*esphome.Number); ok && (n.ObjectID == "bass" || n.ObjectID == "treble") {
			nums[n.ObjectID] = n
			was := n.Get()
			t.Cleanup(func() { n.OnCommand(was) })
		}
	}
	d := &Display{}
	for id, saved := range map[string]func() float64{
		"bass":   func() float64 { return config.Get().Speaker.Bass },
		"treble": func() float64 { return config.Get().Speaker.Treble },
	} {
		n := nums[id]
		if n == nil {
			t.Fatalf("no %s number", id)
		}
		n.OnCommand(4)
		for _, c := range []struct {
			p    part
			want float64
		}{{partPlus, 5}, {partPlus, 6}, {partPlus, 6}, {partMinus, 5}} {
			d.rowTap(id, c.p, 0)
			if got := saved(); got != c.want {
				t.Errorf("%s: saved %v, want %v", id, got, c.want)
			}
			if got := n.Get(); float64(got) != c.want {
				t.Errorf("%s: Home Assistant shows %v, want %v", id, got, c.want)
			}
		}
	}
}
