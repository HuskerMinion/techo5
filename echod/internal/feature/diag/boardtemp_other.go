//go:build !dot || !cannoli || churro || (brownie && !laser)

package diag

import (
	"context"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// boardTemp is the board temperature sensor of the Echo Dot 5th gen and the Echo 4th gen (boardtemp.go).
// Other boards do not have it.
type boardTemp struct{}

func newBoardTemp(metrics.Reader) *boardTemp { return nil }

func (*boardTemp) entities() []esphome.Entity { return nil }

func (*boardTemp) start(context.Context) {}
