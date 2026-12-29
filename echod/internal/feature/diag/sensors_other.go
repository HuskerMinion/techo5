//go:build !(dot && lidar)

package diag

import (
	"context"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// lidarSensors is the Echo Plus 2nd gen's TSL2540 raw light and TMP108/TMP112 temperature sensors
// (sensors_lidar.go). Other boards do not expose them.
type lidarSensors struct{}

func newLidarSensors(metrics.Reader) *lidarSensors { return nil }

func (*lidarSensors) entities() []esphome.Entity { return nil }

func (*lidarSensors) start(context.Context) {}

func (*lidarSensors) sample() {}
