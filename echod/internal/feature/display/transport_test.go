//go:build !dot

package display

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// stationStepState stands in for the radio, the followed player and the media player in tests of
// stepStation and the Show's Now Playing buttons.
type stationStepState struct {
	radio       home.Radio
	following   bool
	skipReaches bool
	played      []string
	transports  []media.Transport
}

func stubStationStep(t *testing.T, st *stationStepState) {
	t.Helper()
	wasRadio, wasPlay, wasFollow, wasSkip, wasTransport := radioNow, playStation, followingRoom, skipReaches, sendTransport
	radioNow = func() home.Radio { return st.radio }
	playStation = func(station string) {
		st.played = append(st.played, station)
		st.radio.Now = station
		st.radio.Chosen = station
	}
	followingRoom = func() bool { return st.following }
	skipReaches = func() bool { return st.skipReaches }
	sendTransport = func(tr media.Transport) { st.transports = append(st.transports, tr) }
	t.Cleanup(func() {
		radioNow, playStation, followingRoom, skipReaches, sendTransport = wasRadio, wasPlay, wasFollow, wasSkip, wasTransport
	})
}

// stepStation steps forward and back round the current station list, matching station names without
// case and wrapping at both ends.
func TestStepStationStepsAndWraps(t *testing.T) {
	st := &stationStepState{
		radio: home.Radio{
			Now:      "kaaa 90.1",
			Stations: []string{"KAAA 90.1", "KBBB 104.3", "KCCC 88.5"},
		},
	}
	stubStationStep(t, st)

	stepStation(+1)
	stepStation(+1)
	stepStation(+1)
	stepStation(-1)
	stepStation(-1)

	want := []string{"KBBB 104.3", "KCCC 88.5", "KAAA 90.1", "KCCC 88.5", "KBBB 104.3"}
	if !slices.Equal(st.played, want) {
		t.Errorf("played %v, want %v", st.played, want)
	}
	if len(st.transports) != 0 {
		t.Errorf("unexpected transport calls: %v", st.transports)
	}
}

// stepStation falls back to TransportNext and TransportPrevious when following another room or when
// a non-station track can skip, and does nothing on an empty station list.
func TestStepStationFallsBackToTransport(t *testing.T) {
	stations := []string{"KAAA 90.1", "KBBB 104.3"}

	t.Run("non-station that can skip", func(t *testing.T) {
		st := &stationStepState{
			radio:       home.Radio{Now: "Music Assistant", Title: "Africa", Stations: stations},
			skipReaches: true,
		}
		stubStationStep(t, st)

		stepStation(+1)
		stepStation(-1)

		want := []media.Transport{media.TransportNext, media.TransportPrevious}
		if !slices.Equal(st.transports, want) {
			t.Errorf("transports %v, want %v", st.transports, want)
		}
		if len(st.played) != 0 {
			t.Errorf("played stations %v for a non-station track", st.played)
		}
	})

	t.Run("following another room", func(t *testing.T) {
		st := &stationStepState{
			radio:     home.Radio{Now: "KAAA 90.1", Followed: true, Stations: stations},
			following: true,
		}
		stubStationStep(t, st)

		stepStation(+1)
		stepStation(-1)

		want := []media.Transport{media.TransportNext, media.TransportPrevious}
		if !slices.Equal(st.transports, want) {
			t.Errorf("transports %v, want %v", st.transports, want)
		}
		if len(st.played) != 0 {
			t.Errorf("played stations %v while following another room", st.played)
		}
	})

	t.Run("empty station list", func(t *testing.T) {
		st := &stationStepState{radio: home.Radio{Now: "KAAA 90.1"}}
		stubStationStep(t, st)

		stepStation(+1)
		stepStation(-1)

		if len(st.played) != 0 || len(st.transports) != 0 {
			t.Errorf("played %v, transports %v; want neither", st.played, st.transports)
		}
	})
}

func TestCurrentStationPrefersNowOverChosen(t *testing.T) {
	if got := currentStation(home.Radio{Now: "KAAA 90.1", Chosen: "KBBB 104.3"}); got != "KAAA 90.1" {
		t.Errorf("currentStation = %q, want %q", got, "KAAA 90.1")
	}
	if got := currentStation(home.Radio{Chosen: "KBBB 104.3"}); got != "KBBB 104.3" {
		t.Errorf("currentStation = %q, want %q", got, "KBBB 104.3")
	}
}

// Two quick taps on a station not yet playing go two stations on: the step counts from the one tapped
// last (Chosen) until Now catches up.
func TestStepCountsFromTheStationOnItsWay(t *testing.T) {
	rd := home.Radio{Stations: []string{"A", "B", "C", "D"}, Now: "A", Chosen: "B"}
	if got := stationIndex(rd); got != 1 {
		t.Fatalf("stationIndex with B on its way = %d, want 1", got)
	}
	rd.Chosen = ""
	if got := stationIndex(rd); got != 0 {
		t.Fatalf("stationIndex with nothing on its way = %d, want 0", got)
	}
	// When Now is empty, Chosen is still used.
	rd = home.Radio{Stations: []string{"A", "B", "C", "D"}, Chosen: "B"}
	if got := stationIndex(rd); got != 1 {
		t.Fatalf("stationIndex with empty Now and Chosen B = %d, want 1", got)
	}
}

// When non-station audio is playing (Now is not in Stations), a stale Chosen station does not
// hijack stationIndex or stepStation away from TransportNext and TransportPrevious.
func TestStaleChosenIgnoredWhileNonStationPlays(t *testing.T) {
	st := &stationStepState{
		radio: home.Radio{
			Now:      "Music Assistant",
			Chosen:   "KAAA 90.1",
			Stations: []string{"KAAA 90.1", "KBBB 104.3"},
		},
		skipReaches: true,
	}
	stubStationStep(t, st)

	if got := stationIndex(st.radio); got != -1 {
		t.Fatalf("stationIndex with non-station Now and stale Chosen = %d, want -1", got)
	}
	stepStation(+1)
	stepStation(-1)
	want := []media.Transport{media.TransportNext, media.TransportPrevious}
	if !slices.Equal(st.transports, want) {
		t.Errorf("transports = %v, want %v", st.transports, want)
	}
	if len(st.played) != 0 {
		t.Errorf("played stations %v while non-station audio was playing", st.played)
	}
}
