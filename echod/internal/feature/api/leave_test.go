package api

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
)

// Leaving forgets the access and puts a new key in place of the old one: a real key, never zeros
// (which would let any Home Assistant set its own), and one the device can read back.
func TestLeaveForgetsTheAccessAndChangesTheKey(t *testing.T) {
	dir := t.TempDir()
	config.Use(filepath.Join(dir, "state.json"))
	_ = config.Set().Realtime().SetKey("sk-old-owner")
	_ = config.Set().Realtime().SetMCPToken("ha-old-owner")
	_ = config.Set().Realtime().SetHouseTools([]string{"script__movie_night"})
	_ = config.Set().Zigbee().On(true)
	_ = config.Set().Zigbee().Address("198.51.100.9")
	wasPeers := peers
	peers = &hapeers.Set{}
	t.Cleanup(func() { peers = wasPeers })
	peers.Joined(&net.TCPAddr{IP: net.ParseIP("198.51.100.7")})
	keyPath, hassPath := filepath.Join(dir, "psk"), filepath.Join(dir, "hass.json")
	var old esphome.PSK
	old[0] = 7
	if err := writePSK(keyPath, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hassPath, []byte(`{"url":"http://ha:8123","token":"t"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	discarded := 0
	wasDiscard := discardSendspin
	discardSendspin = func() error { discarded++; return nil }
	t.Cleanup(func() { discardSendspin = wasDiscard })

	var logs bytes.Buffer
	wasLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(wasLog) })

	if err := leave(keyPath, hassPath); err != nil {
		t.Fatal(err)
	}
	slog.SetDefault(wasLog)
	if discarded != 1 {
		t.Errorf("the Sendspin identity was discarded %d times, want once", discarded)
	}
	if _, err := os.Stat(hassPath); !os.IsNotExist(err) {
		t.Errorf("the Home Assistant access is still there (%v)", err)
	}
	if rt := config.Get().Realtime; rt.Key != "" || rt.MCPToken != "" {
		t.Errorf("realtime voice's key or token is still there: %v %v", rt.Key != "", rt.MCPToken != "")
	}
	if got := config.Get().Realtime.HouseTools; len(got) != 0 {
		t.Errorf("realtime voice's house tools are still there for the next Home Assistant: %v", got)
	}
	if !strings.Contains(logs.String(), "script__movie_night") {
		t.Errorf("the log does not name the house tools that were cleared: %s", logs.String())
	}
	if z := config.Get().Zigbee; z.On || z.Address != "" {
		t.Errorf("the radio is still offered: %+v", z)
	}
	if peers.Known(netip.MustParseAddr("198.51.100.7"), time.Hour) {
		t.Error("the old Home Assistant's address is still known, before any restart")
	}
	k, err := loadPSK(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if *k == old || *k == (esphome.PSK{}) {
		t.Errorf("the key after leaving is %v", *k)
	}
	if _, err := os.Stat(keyPath + ".new"); !os.IsNotExist(err) {
		t.Error("the key's temporary file was left behind")
	}

	// A device with no access saved leaves just the same.
	if err := leave(keyPath, hassPath); err != nil {
		t.Errorf("leaving twice: %v", err)
	}
}

// The radio, which has no login, is taken back before anything that can fail.
func TestLeavingTakesTheRadioBackFirst(t *testing.T) {
	dir := t.TempDir()
	config.Use(filepath.Join(dir, "state.json"))
	_ = config.Set().Zigbee().On(true)
	wasPeers, wasDiscard := peers, discardSendspin
	peers = &hapeers.Set{}
	discardSendspin = func() error { return errors.New("no") }
	t.Cleanup(func() { peers, discardSendspin = wasPeers, wasDiscard })
	peers.Joined(&net.TCPAddr{IP: net.ParseIP("198.51.100.7")})
	off := false
	peers.Forgotten.Listen(func(struct{}) { off = !config.Get().Zigbee.On })

	if leave(filepath.Join(dir, "psk"), filepath.Join(dir, "hass.json")) == nil {
		t.Fatal("no error")
	}
	if !off || peers.Known(netip.MustParseAddr("198.51.100.7"), time.Hour) {
		t.Errorf("off when it was told: %v, address still known: %v", off, peers.Known(netip.MustParseAddr("198.51.100.7"), time.Hour))
	}
}
