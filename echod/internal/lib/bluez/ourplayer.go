//go:build linux

package bluez

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/godbus/dbus/v5"
)

// A speaker asks over AVRCP what the device it is connected to is playing, and its own buttons go by the
// answer. With no media player registered, bluetoothd answers Stopped whatever plays: a Bose SoundLink then
// sends Play for every press of Play/Pause, and nothing at all for its volume buttons (#1128). So the device
// registers one (Media1.RegisterPlayer) and says there whether it plays. It gives no song.

const (
	mediaIfc       = "org.bluez.Media1"
	mprisIfc       = "org.mpris.MediaPlayer2.Player"
	ourPlayerPath  = dbus.ObjectPath("/org/techo5/player")
	statusProperty = "PlaybackStatus"
)

// What the device's own player is doing, as SetPlayback takes it.
const (
	PlaybackPlaying = "Playing"
	PlaybackPaused  = "Paused"
	PlaybackStopped = "Stopped"
)

// ourPlayer is the media player bluetoothd has from this device.
type ourPlayer struct {
	ask func(method string)

	mu     sync.Mutex
	status string
}

// The methods bluetoothd calls for the keys a speaker sends. ask must not block.

func (p *ourPlayer) Play() *dbus.Error      { p.ask("Play"); return nil }
func (p *ourPlayer) Pause() *dbus.Error     { p.ask("Pause"); return nil }
func (p *ourPlayer) PlayPause() *dbus.Error { p.ask("PlayPause"); return nil }
func (p *ourPlayer) Stop() *dbus.Error      { p.ask("Stop"); return nil }
func (p *ourPlayer) Next() *dbus.Error      { p.ask("Next"); return nil }
func (p *ourPlayer) Previous() *dbus.Error  { p.ask("Previous"); return nil }

// OfferPlayer registers the device's media player with bluetoothd, stopped until SetPlayback says
// otherwise, and again whenever bluetoothd puts the adapter back. A speaker asks about it only as it
// connects, so it is offered before one does. ask is told each control asked for, as MPRIS names it; it
// must not block.
func (a *Adapter) OfferPlayer(ask func(method string)) error {
	p := &ourPlayer{ask: ask, status: PlaybackStopped}
	if err := a.conn.Export(p, ourPlayerPath, mprisIfc); err != nil {
		return fmt.Errorf("bluez: export player: %w", err)
	}
	if err := a.registerPlayer(p); err != nil {
		_ = a.conn.Export(nil, ourPlayerPath, mprisIfc)
		return err
	}
	a.mu.Lock()
	a.ours = p
	a.mu.Unlock()
	a.Returned.Listen(func(struct{}) {
		go func() {
			if err := a.registerPlayer(p); err != nil {
				slog.Warn("bluetooth: offering a player again", "err", err)
			}
		}()
	})
	return nil
}

func (a *Adapter) registerPlayer(p *ourPlayer) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	defer cancel()
	yes := dbus.MakeVariant(true)
	err := a.conn.Object(service, a.path).CallWithContext(ctx, mediaIfc+".RegisterPlayer", 0, ourPlayerPath,
		map[string]dbus.Variant{
			statusProperty:  dbus.MakeVariant(p.status),
			"Identity":      dbus.MakeVariant("TECHO5"),
			"CanControl":    yes,
			"CanPlay":       yes,
			"CanPause":      yes,
			"CanGoNext":     yes,
			"CanGoPrevious": yes,
		}).Err
	if err != nil {
		return fmt.Errorf("bluez: register player: %w", err)
	}
	return nil
}

// SetPlayback says what the device's player is doing now (Playback...); bluetoothd passes a change on to
// the speakers that asked. Nothing when no player was offered, or when it is said already.
func (a *Adapter) SetPlayback(status string) {
	a.mu.Lock()
	p := a.ours
	a.mu.Unlock()
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status == status {
		return
	}
	if err := a.conn.Emit(ourPlayerPath, propsIfc+".PropertiesChanged", mprisIfc,
		map[string]dbus.Variant{statusProperty: dbus.MakeVariant(status)}, []string{}); err != nil {
		slog.Debug("bluetooth: saying what plays", "err", err)
		return
	}
	p.status = status
}
