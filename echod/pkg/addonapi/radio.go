package addonapi

import (
	"context"
	"time"
)

// The device's built-in radio (radio1): an add-on granted radio.control can read the stations the
// device's Radio page lists, play one of them on the built-in radio, stop the built-in radio while
// a station is playing, and follow what station, song and artist are playing now (radio.status and
// the radio.state event).
//
// Available on devices that have the Radio page (Shows and Spot), and refused on Dots. Starting a
// station is held to the same quiet-hours rule as media.play (busy in quiet hours unless within
// ScreenOpenWindow of a tap on the add-on's tile, card, page or home face) and to its own rate
// limit (RadioPlayBurst at once, then one every RadioPlayEvery).

// LevelRadio1 is the catalog feature for built-in radio control (radio.control).
const LevelRadio1 = "radio1"

// CapRadioControl ("radio1") lets an add-on list the device's radio stations, play one on the
// built-in radio, stop the built-in radio while a station plays, and follow radio.state.
const CapRadioControl = "radio.control"

// Built-in radio ops and event, with the radio.control capability.
const (
	OpRadioList     = "radio.list"
	OpRadioPlay     = "radio.play"
	OpRadioStop     = "radio.stop"
	OpRadioStatus   = "radio.status"
	EventRadioState = "radio.state"
)

// RadioStation.Source values: which list on the Radio page a station comes from.
const (
	RadioSourceFavorite = "favorite"
	RadioSourceSaved    = "saved"
	RadioSourceNearby   = "nearby"
)

// Radio limits: starting a station is held to RadioPlayBurst at once and one every RadioPlayEvery
// after, and radio.state events coalesce bursts over RadioCoalesce so a flood of metadata or stream
// updates sends at most a few events a second.
const (
	RadioPlayBurst = 3
	RadioPlayEvery = 5 * time.Second
	RadioCoalesce  = 250 * time.Millisecond
)

// RadioStation is one station on the device's Radio page: its name as the page shows it and which
// list it comes from (RadioSourceFavorite, RadioSourceSaved or RadioSourceNearby).
type RadioStation struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// RadioList answers radio.list: the stations the device's Radio page currently lists, in its order.
type RadioList struct {
	Stations []RadioStation `json:"stations"`
}

// RadioPlay is the arguments to radio.play: the exact station name from radio.list.
type RadioPlay struct {
	Station string `json:"station"`
}

// RadioState answers radio.status and is the data of a radio.state event: whether the built-in
// radio is playing now, the station name, the current song title and artist when known, and whether
// the stream is live radio. When something other than the built-in radio is playing (AirPlay,
// Spotify, Music Assistant, Bluetooth, an add-on's media, or another room), Playing and Live are
// false and the text fields are empty.
type RadioState struct {
	Playing bool   `json:"playing"`
	Station string `json:"station"`
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	Live    bool   `json:"live"`
}

// RadioList asks for the stations the device's Radio page currently lists, in its order, with the
// radio.control capability (radio1).
func (c *Client) RadioList(ctx context.Context) ([]RadioStation, error) {
	var r RadioList
	err := c.Call(ctx, OpRadioList, None{}, &r)
	return r.Stations, err
}

// RadioPlay plays a station from radio.list on the device's built-in radio, with the radio.control
// capability (radio1). A name not on the list answers not_found; quiet hours without a recent tap
// on the add-on answer busy.
func (c *Client) RadioPlay(ctx context.Context, station string) error {
	return c.Call(ctx, OpRadioPlay, RadioPlay{Station: station}, nil)
}

// RadioStop stops the device's built-in radio while a station is playing, with the radio.control
// capability (radio1). When no built-in radio station is playing it answers bad_request.
func (c *Client) RadioStop(ctx context.Context) error {
	return c.Call(ctx, OpRadioStop, None{}, nil)
}

// RadioStatus asks what the device's built-in radio is playing now, with the radio.control
// capability (radio1). The radio.state event carries the same fields whenever they change; it
// arrives on Events (Event.Decode).
func (c *Client) RadioStatus(ctx context.Context) (RadioState, error) {
	var st RadioState
	err := c.Call(ctx, OpRadioStatus, None{}, &st)
	return st, err
}
