//go:build !dot && !spot && !panel

package layout

import (
	"strings"
	"testing"
)

// The Lenovo Smart Clock is read from its device tree, which names only the SoC, and only that exact
// name: the MT8516 Dots' trees, which also mention the MT8167, and a name that only starts the same
// are not it.
func TestTheSmartClockIsReadFromTheDeviceTree(t *testing.T) {
	const gone = "/nonexistent/amazon-gating"
	for _, c := range []struct {
		name       string
		compatible []string
		want       string
	}{
		{"the clock's tree", []string{"mediatek,mt8167"}, boardSparrow},
		{"a longer name", []string{"mediatek,mt8167b"}, boardCronos},
		{"another SoC", []string{"mediatek,mt8516"}, boardCronos},
		{"the ThinkSmart before it", []string{"lenovo,cd-18781y", "mediatek,mt8167"}, boardThinkSmart},
	} {
		if got := showBoard("quiet loglevel=0", gone, c.compatible); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The pin table gives each pin's input level from the fourth column, skips what isn't a pin line,
// and says which pin it couldn't find. The lines are laid out as the clock's kernel writes them.
func TestTheSmartClockPinTableIsRead(t *testing.T) {
	const table = `PIN: (MODE)(DIR)(DOUT)(DIN)(DRIVE)(SMT)(IES)(PULL_EN)(PULL_SEL)(R1 R0)
  22: 000000101
  23: 0001101000
  41: 100101100
  42: 1000101000
`
	got, err := sparrowPinLevels(strings.NewReader(table), 23, 42)
	if err != nil {
		t.Fatal(err)
	}
	if !got[23] || got[42] {
		t.Errorf("levels %v, want 23 high and 42 low", got)
	}
	if _, err := sparrowPinLevels(strings.NewReader(table), 23, 99); err == nil || !strings.Contains(err.Error(), "pin 99") {
		t.Errorf("a missing pin gave %v, want an error naming pin 99", err)
	}
	if _, err := sparrowPinLevels(strings.NewReader("  23: 01\n"), 23); err == nil {
		t.Error("a short line gave no error")
	}
}
