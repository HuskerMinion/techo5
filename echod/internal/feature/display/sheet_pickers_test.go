//go:build !dot

package display

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Every row that shows a choice and has a list of choices opens that list when tapped. Quiet hours
// once had its list and no way to it: the row read "Never" and a tap did nothing; Night clock digits
// did the same (#1037), and this missed it because its row shows only while the night clock is on. So
// the rows are looked at twice: with the settings as they start, and with the night clock on.
func TestEveryChoiceRowOpensItsList(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	n := 0
	for pass := 0; pass < 2; pass++ {
		if pass == 1 {
			if err := config.Set().Screen().NightByHA(true); err != nil {
				t.Fatal(err)
			}
			if err := config.Set().Screen().AtNight(true, true); err != nil {
				t.Fatal(err)
			}
			if !nightClockOn() {
				t.Fatal("the night clock did not come on")
			}
		}
		n += choiceRowsOpenTheirLists(t)
	}
	if n < 12 {
		t.Errorf("only %d choice rows checked", n)
	}
}

// choiceRowsOpenTheirLists taps every choice row with a list in every category, and says how many.
func choiceRowsOpenTheirLists(t *testing.T) int {
	t.Helper()
	n := 0
	for cat := category(0); cat < categories; cat++ {
		sv := sheetView{st: settings{cat: cat}}
		rows, _ := categoryRows(sv)
		for _, row := range rows {
			if row.kind != ctlChoice {
				continue
			}
			if _, ok := pickerFor(row.id, sv); !ok {
				continue
			}
			d := &Display{}
			d.rowTap(row.id, partMain, 0)
			if d.picker != row.id {
				t.Errorf("%s: a tap on %q opened %q", categoryNames[cat], row.id, d.picker)
			}
			n++
		}
	}
	return n
}
