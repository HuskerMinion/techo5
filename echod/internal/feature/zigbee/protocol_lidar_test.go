//go:build dot && lidar

package zigbee

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The Echo Plus 2nd gen's radio runs one protocol at a time, so it has a choice of one beside the switch.
func TestTheProtocolIsAChoice(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := defaultFeature()
	if f.mode == nil || len(f.Entities()) != 3 {
		t.Fatalf("mode %v, %d entities, want the switch, the protocol and the state", f.mode, len(f.Entities()))
	}
	f.Restore(config.Get())
	if got := f.mode.Get(); got != protocolZigbee {
		t.Errorf("a new device's protocol is %q, want %q", got, protocolZigbee)
	}

	before := f.turn
	f.mode.OnCommand(protocolThread)
	if !config.Get().Zigbee.Thread || f.mode.Get() != protocolThread {
		t.Errorf("Thread: saved %v, shown %q", config.Get().Zigbee.Thread, f.mode.Get())
	}
	if f.turn != before+1 {
		t.Error("the radio is not started afresh for another protocol")
	}
	f.mode.OnCommand(protocolThread) // said twice: the firmware is not loaded again
	if f.turn != before+1 {
		t.Error("the same protocol again starts the radio afresh")
	}

	other := defaultFeature()
	other.Restore(config.Get())
	if got := other.mode.Get(); got != protocolThread {
		t.Errorf("after a restart the protocol is %q, want %q", got, protocolThread)
	}
	f.mode.OnCommand(protocolZigbee)
	if config.Get().Zigbee.Thread {
		t.Error("Zigbee was not saved")
	}
}

func TestTheProtocolIsCheckedAndTriedAgain(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := defaultFeature()
	f.Restore(config.Get())

	before := f.turn
	if f.SetProtocol("Matter") == nil || config.Get().Zigbee.Thread || f.mode.Get() != protocolZigbee || f.turn != before {
		t.Error("a protocol it does not know was taken")
	}
	// The same one again tries a radio that could not be started once more.
	f.problem = sayNoFirmware
	if err := f.SetProtocol(protocolZigbee); err != nil || f.turn != before+1 {
		t.Errorf("after a problem: turn %d, %v", f.turn-before, err)
	}
}
