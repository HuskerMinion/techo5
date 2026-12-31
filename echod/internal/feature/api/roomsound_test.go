package api

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/detect"
)

// Room sound (feature/detect) holds only while a connection is open, and asks the count here.
func TestRoomSoundIsToldWhetherAnythingIsConnected(t *testing.T) {
	a := Get()
	was := a.clients.Load()
	t.Cleanup(func() { a.clients.Store(was) })

	a.clients.Store(0)
	if detect.HomeConnected() {
		t.Error("nothing connected: detect is told Home Assistant is there")
	}
	a.clients.Store(1)
	if !detect.HomeConnected() {
		t.Error("a connection open: detect is told nobody is there")
	}
}
