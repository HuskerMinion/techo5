//go:build !dot || !cannoli || brownie || churro || laser

package diag

import (
	"context"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// boardTemp is the Echo Dot 5th gen's ap_ntc0 diagnostic sensor (boardtemp_cannoli.go). Other
// boards do not expose it.
type boardTemp struct{}

func newBoardTemp(metrics.Reader) *boardTemp { return nil }

func (*boardTemp) entities() []esphome.Entity { return nil }

func (*boardTemp) start(context.Context) {}
