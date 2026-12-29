//go:build spot

package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/musicassistant"
)

// The Spot's star follows Music Assistant's favorite when it has said about the track, and otherwise
// fills once pressed for the track, as it always has.
func TestSpotStarFollowsMusicAssistant(t *testing.T) {
	d := &Display{poke: make(chan struct{}, 1)}
	rd := home.Radio{Title: "Song", Now: "Music Assistant"}
	t.Cleanup(func() { spotFaved.Store("") })

	old := maStarClient
	maStarClient = func() (musicassistant.Client, bool) { return musicassistant.Client{}, false }
	resetMAStar()
	spotFaved.Store(spotStarKey(rd))
	if filled, _ := d.spotStarFilled(rd); !filled {
		t.Error("without Music Assistant: a star pressed for the track is not filled")
	}
	maStarClient = old

	s := &starServer{queueItem: plexSong,
		libItem: `{"item_id":"52","provider":"library","name":"Song","media_type":"track","uri":"library://track/52","favorite":false}`}
	useStarServer(t, s)
	if known, _ := waitStar(t, d, rd, spotStarKey(rd)); !known {
		t.Fatal("no word from Music Assistant")
	}
	if filled, _ := d.spotStarFilled(rd); filled {
		t.Error("filled though Music Assistant says the track is no favorite")
	}
}
