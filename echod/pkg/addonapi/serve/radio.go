package serve

import (
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The device's built-in radio (radio1, addonapi/radio.go): listing the stations on the Radio page,
// starting one of them, stopping the built-in radio, reading what it is playing, and sending
// radio.state as it changes. A device without a Radio page (a Dot) never registers a Radio sink
// and answers every radio.* op unavailable.

// Radio is the device's side of the built-in radio. Its methods are called outside the server's
// lock, from the goroutine serving the connection or from radioWatch's coalescing timer.
type Radio interface {
	// RadioList returns the stations currently on the device's Radio page.
	RadioList() []addonapi.RadioStation
	// RadioPlay starts playing a station from the device's Radio page. It returns an *addonapi.Error
	// with CodeNotFound when station is not on that list.
	RadioPlay(station string) error
	// RadioStop stops the built-in radio. It returns an *addonapi.Error with CodeBadRequest when
	// no built-in radio station is playing.
	RadioStop() error
	// RadioStatus returns what the built-in radio is playing now, or the zero RadioState when
	// nothing of the built-in radio is playing.
	RadioStatus() addonapi.RadioState
}

// radioCoalesce is addonapi.RadioCoalesce, as a variable for tests.
var radioCoalesce = addonapi.RadioCoalesce

var errNoRadio = addonapi.Errorf(addonapi.CodeUnavailable, "this device has no built-in radio")

// radioWatch coalesces radio.state events so a burst of home or player notifications sends at most
// a few events a second, and suppresses duplicates whose fields match what was last sent. mu is
// held across deciding and queueing so two events cannot reach add-ons out of order.
type radioWatch struct {
	mu      sync.Mutex
	timer   *time.Timer
	hasLast bool
	last    addonapi.RadioState
}

// SetRadio connects the server to the device's built-in radio. Passing nil detaches it, answering
// every radio.* op unavailable (as on a Dot, which has no Radio page).
func (s *Server) SetRadio(r Radio) {
	s.mu.Lock()
	s.radio = r
	s.mu.Unlock()
}

func (s *Server) radioSink() Radio {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.radio
}

// RadioChanged is the device saying the built-in radio's state may have changed: it is looked at
// within radioCoalesce, together with whatever else changes by then, and sent as radio.state to
// every open add-on granted radio.control when it differs from what was last sent.
func (s *Server) RadioChanged() {
	if s.radioSink() == nil || !s.AnyGranted(addonapi.CapRadioControl) {
		s.radioReset()
		return
	}
	w := &s.radioWatch
	w.mu.Lock()
	if w.timer == nil {
		w.timer = time.AfterFunc(radioCoalesce, s.radioFlush)
	}
	w.mu.Unlock()
}

// radioFlush queries the built-in radio's state and emits radio.state when it changed.
func (s *Server) radioFlush() {
	w := &s.radioWatch
	w.mu.Lock()
	defer w.mu.Unlock()
	w.timer = nil
	sink := s.radioSink()
	if sink == nil || !s.AnyGranted(addonapi.CapRadioControl) {
		w.hasLast = false
		return
	}
	st := sink.RadioStatus()
	if w.hasLast && st == w.last {
		return
	}
	w.last = st
	w.hasLast = true
	s.emitWith(addonapi.CapRadioControl, addonapi.EventRadioState, st)
}

// radioReset stops any pending coalescing timer and forgets the last sent state, so once an add-on
// with radio.control opens again the next change is always sent even if it matches what was sent
// before the gap.
func (s *Server) radioReset() {
	w := &s.radioWatch
	w.mu.Lock()
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.hasLast = false
	w.mu.Unlock()
}

// radioClose clears the watch once the last add-on granted radio.control closes.
func (s *Server) radioClose() {
	if !s.AnyGranted(addonapi.CapRadioControl) {
		s.radioReset()
	}
}

// radioOp answers radio.list, radio.play, radio.stop and radio.status.
func (s *Server) radioOp(a *addon, req addonapi.Request) (any, error) {
	sink := s.radioSink()
	switch req.Op {
	case addonapi.OpRadioList:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		if sink == nil {
			return nil, errNoRadio
		}
		list := sink.RadioList()
		if list == nil {
			list = []addonapi.RadioStation{}
		}
		return addonapi.RadioList{Stations: list}, nil

	case addonapi.OpRadioPlay:
		var p addonapi.RadioPlay
		if err := args(req, &p); err != nil {
			return nil, err
		}
		if sink == nil {
			return nil, errNoRadio
		}
		if strings.TrimSpace(p.Station) == "" || strings.ContainsFunc(p.Station, control) {
			return nil, bad("radio.play names a station from radio.list")
		}
		s.mu.Lock()
		ok := a.radioPlays.take(s.Now())
		s.mu.Unlock()
		if !ok {
			s.strike(a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "radio.play %d at once, then once every %v",
				addonapi.RadioPlayBurst, addonapi.RadioPlayEvery)
		}
		if s.Device != nil && s.Device.Quiet() && !s.consumeTapForMedia(a) {
			return nil, addonapi.Errorf(addonapi.CodeBusy, "it is quiet hours on this device")
		}
		if err := sink.RadioPlay(p.Station); err != nil {
			return nil, err
		}
		s.RadioChanged()
		return nil, nil

	case addonapi.OpRadioStop:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		if sink == nil {
			return nil, errNoRadio
		}
		if err := sink.RadioStop(); err != nil {
			return nil, err
		}
		s.RadioChanged()
		return nil, nil

	case addonapi.OpRadioStatus:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		if sink == nil {
			return nil, errNoRadio
		}
		return sink.RadioStatus(), nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q at API level %d", req.Op, addonapi.Version)
}
