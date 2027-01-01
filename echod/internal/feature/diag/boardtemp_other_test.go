//go:build !dot || !cannoli || churro || (brownie && !laser)

package diag

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

func TestBoardTempNotOfferedOnOtherBoards(t *testing.T) {
	if got := newBoardTemp(metrics.Reader{Root: t.TempDir()}).entities(); len(got) != 0 {
		t.Errorf("entities = %v, want none", got)
	}
	for _, e := range Get().Entities() {
		if e.Object() == "board_temperature" {
			t.Error("board_temperature should not be offered on this board")
		}
	}
}
