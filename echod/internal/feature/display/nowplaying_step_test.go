//go:build !dot && !spot

package display

import (
	"image"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

func tapRect(d *Display, b image.Rectangle) {
	d.gesture(touch.Gesture{Kind: touch.Tap, X: (b.Min.X + b.Max.X) / 2, Y: (b.Min.Y + b.Max.Y) / 2})
}

// On the Show, tapping previous or next while one of the device's radio stations plays steps through
// the station list and wraps at both ends, on Classic Now Playing, Modern Now Playing and the music
// strip.
func TestShowNowPlayingStepsRadioStations(t *testing.T) {
	cases := []struct {
		name   string
		modern bool
		strip  bool
	}{
		{name: "classic"},
		{name: "modern", modern: true},
		{name: "strip", strip: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := volumeSwipeDisplay(t)
			d.showingPlaying = !tc.strip
			d.showingStrip = tc.strip
			d.showingModernMusic = tc.modern
			st := &stationStepState{
				radio: home.Radio{
					Configured: true,
					Now:        "KAAA 90.1",
					Playing:    true,
					Stations:   []string{"KAAA 90.1", "KBBB 104.3", "KCCC 88.5"},
				},
			}
			stubStationStep(t, st)

			var back, next image.Rectangle
			if tc.strip {
				back, _, next, _ = d.r.stripButtons(false)
			} else {
				back, _, next = d.r.musicButtons(tc.modern)
			}

			// Next steps through the list and wraps back to the first station.
			tapRect(d, next)
			tapRect(d, next)
			tapRect(d, next)
			// Previous wraps to the last station and steps back.
			tapRect(d, back)
			tapRect(d, back)

			want := []string{"KBBB 104.3", "KCCC 88.5", "KAAA 90.1", "KCCC 88.5", "KBBB 104.3"}
			if !slices.Equal(st.played, want) {
				t.Errorf("played %v, want %v", st.played, want)
			}
			if len(st.transports) != 0 {
				t.Errorf("unexpected transport calls: %v", st.transports)
			}
			if d.radioTapped.IsZero() {
				t.Error("radioTapped was not recorded when stepping stations")
			}
		})
	}
}

// Anything other than one of the device's radio stations (Music Assistant, AirPlay, Spotify, another
// room's player, or a single-station list) keeps sending TransportPrevious and TransportNext.
func TestShowNowPlayingNonStationAndFollowedKeepTransport(t *testing.T) {
	stations := []string{"KAAA 90.1", "KBBB 104.3"}
	cases := []struct {
		name  string
		state stationStepState
	}{
		{
			name: "music assistant queue",
			state: stationStepState{
				radio:       home.Radio{Configured: true, Now: "Music Assistant", Title: "Africa", Playing: true, MA: true, Stations: stations},
				skipReaches: true,
			},
		},
		{
			name: "spotify connect without skip",
			state: stationStepState{
				radio:       home.Radio{Configured: true, Now: "Spotify", Title: "Africa", Playing: true, Stations: stations},
				skipReaches: false,
			},
		},
		{
			name: "following another room",
			state: stationStepState{
				radio:     home.Radio{Configured: true, Now: "KAAA 90.1", Title: "Africa", Playing: true, Followed: true, Stations: stations},
				following: true,
			},
		},
		{
			name: "single station list",
			state: stationStepState{
				radio: home.Radio{Configured: true, Now: "KAAA 90.1", Playing: true, Stations: []string{"KAAA 90.1"}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := volumeSwipeDisplay(t)
			d.showingPlaying = true
			st := tc.state
			stubStationStep(t, &st)

			back, _, next := d.r.musicButtons(false)
			tapRect(d, next)
			tapRect(d, back)

			want := []media.Transport{media.TransportNext, media.TransportPrevious}
			if !slices.Equal(st.transports, want) {
				t.Errorf("transports %v, want %v", st.transports, want)
			}
			if len(st.played) != 0 {
				t.Errorf("played stations %v, want none", st.played)
			}
		})
	}
}

// Now Playing shows the previous and next buttons for radio playback with 2+ stations and updates
// the displayed station name when stepping to the next station.
func TestShowNowPlayingShowsButtonsForRadioStations(t *testing.T) {
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	for _, tc := range []struct {
		name   string
		modern bool
	}{
		{name: "classic"},
		{name: "modern", modern: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := scene{
				now:         at,
				phase:       "idle",
				nowPlaying:  true,
				playing:     true,
				modernMusic: tc.modern,
				radio: home.Radio{
					Configured: true,
					Now:        "KAAA 90.1",
					Playing:    true,
					Stations:   []string{"KAAA 90.1", "KBBB 104.3"},
				},
			}
			plain := testRenderer()
			plain.draw(s)

			back, _, next := plain.musicButtons(tc.modern)
			for name, b := range map[string]image.Rectangle{"previous": back, "next": next} {
				if b.Empty() || !b.In(plain.dst.Rect) {
					t.Fatalf("%s button %v is not on the screen %v", name, b, plain.dst.Rect)
				}
				pressed := testRenderer()
				ps := s
				ps.press = pressView{on: true, at: image.Pt((b.Min.X+b.Max.X)/2, (b.Min.Y+b.Max.Y)/2)}
				pressed.draw(ps)
				box, differs := diffBox(pressed, plain)
				if !differs {
					t.Errorf("%s button is not drawn or did not show a press", name)
				} else if !box.In(b.Inset(-plain.s(8))) {
					t.Errorf("%s press drew over %v, outside %v", name, box, b)
				}
			}

			// Stepping sets Chosen first ("Starting…"), then Now once the stream arrives; both
			// update the rendered screen from the old station.
			for label, rd := range map[string]home.Radio{
				"starting": {Configured: true, Now: "KAAA 90.1", Chosen: "KBBB 104.3", Playing: true, Stations: s.radio.Stations},
				"playing":  {Configured: true, Now: "KBBB 104.3", Playing: true, Stations: s.radio.Stations},
			} {
				after := testRenderer()
				ns := s
				ns.radio = rd
				after.draw(ns)
				if _, differs := diffBox(after, plain); !differs {
					t.Errorf("%s frame did not update for the new station", label)
				}
			}
		})
	}
}
