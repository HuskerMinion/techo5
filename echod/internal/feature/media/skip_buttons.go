package media

import esphome "github.com/ygelfand/go-esphome-device"

// Home Assistant's media player has no next or previous for this device: the ESPHome API's media
// commands have none. So nothing in Home Assistant could skip here, though the screen and the next song
// word can. Next track and Previous track are that skip as buttons: a press is Transport, as the next
// song word's, so it goes to Music Assistant for a track it sends, to a phone over AVRCP or an iPhone
// over DACP for one received here (ReceiverControl), and does nothing when there is nothing to skip to.
func (p *Player) buildSkipButtons() {
	button := func(t Transport, id, name, icon string) *esphome.Button {
		return &esphome.Button{
			Base:    esphome.Base{ObjectID: id, Name: name, Icon: icon},
			OnPress: func() { p.Transport(t) },
		}
	}
	p.nextTrack = button(TransportNext, "next_track", "Next track", "mdi:skip-next")
	p.previousTrack = button(TransportPrevious, "previous_track", "Previous track", "mdi:skip-previous")
}
