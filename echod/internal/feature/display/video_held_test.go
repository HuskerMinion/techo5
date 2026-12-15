//go:build !dot

package display

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
)

// An add-on's stream leaves the panel as it is until its first frame, at its start and after a seek,
// and for no longer than streamHeldMax from when that stream was first on the panel.
func TestStreamHeldUntilTheFirstFrame(t *testing.T) {
	d := &Display{}
	at := time.Unix(1000, 0)
	if held, keep := d.streamHeldLocked(1, true, false, at); !held || !keep {
		t.Fatal("a starting stream drew over the panel before its first frame")
	}
	if held, keep := d.streamHeldLocked(1, true, true, at); held || !keep {
		t.Fatal("a stream with its first frame queued: the frame loop draws, the painter still keeps")
	}
	if held, keep := d.streamHeldLocked(1, false, false, at); held || keep {
		t.Fatal("held with no stream on the panel")
	}
	if held, _ := d.streamHeldLocked(1, true, false, at.Add(streamHeldMax-time.Millisecond)); !held {
		t.Fatal("given up early")
	}
	if held, keep := d.streamHeldLocked(1, true, false, at.Add(streamHeldMax)); held || keep {
		t.Fatal("still held after streamHeldMax")
	}
	// The next stream counts afresh, however long ago the last one began.
	if held, _ := d.streamHeldLocked(2, true, false, at.Add(time.Hour)); !held {
		t.Fatal("the next stream inherited the last one's time")
	}
}

// The frame kept from the video before stays across a seek's restart (it is what the panel shows, and
// what the waiting view puts up again), until a frame of the new one replaces it.
func TestPainterKeepsTheLastFrameAcrossARestart(t *testing.T) {
	p := &videoPainter{}
	p.forStream(1, true)
	p.last, p.lastID = &video.Frame{}, p.id
	p.forStream(2, true)
	if p.last == nil {
		t.Fatal("the picture on the panel went at a seek's restart")
	}
	p.forStream(3, false) // nothing keeps the panel for this one: another video's frame goes
	if p.last != nil {
		t.Fatal("another video's frame was kept with nothing keeping the panel")
	}
}

// A video waiting after a seek leaves the panel as it is for streamWaitQuiet, then shows the waiting
// view until the wait is over; a wait off the suspended panel is never either.
func TestStreamWaitQuietThenTheView(t *testing.T) {
	d := &Display{}
	at := time.Unix(1000, 0)
	w := video.State{ID: 7, Phase: video.Loading, Stream: true, Controls: true, Waiting: true}
	if held, view := d.streamWaitLocked(w, true, at); !held || view {
		t.Fatalf("at the start held=%v view=%v, want held", held, view)
	}
	if held, view := d.streamWaitLocked(w, true, at.Add(streamWaitQuiet-time.Millisecond)); !held || view {
		t.Fatalf("just before streamWaitQuiet held=%v view=%v, want held", held, view)
	}
	if held, view := d.streamWaitLocked(w, true, at.Add(streamWaitQuiet)); held || !view {
		t.Fatalf("after streamWaitQuiet held=%v view=%v, want the view", held, view)
	}
	if held, view := d.streamWaitLocked(w, false, at.Add(2*streamWaitQuiet)); held || view {
		t.Fatal("a wait off the suspended panel was shown")
	}
	// A new wait counts afresh.
	if held, _ := d.streamWaitLocked(w, true, at.Add(time.Hour)); !held {
		t.Fatal("a new wait did not start quiet")
	}
	w.Waiting = false
	if held, view := d.streamWaitLocked(w, true, at.Add(time.Hour)); held || view {
		t.Fatal("a stream that is not waiting got the waiting view")
	}
}

// The waiting view's controls answer the first tap, however long it has waited.
func TestWaitingControlsStay(t *testing.T) {
	if !videoControlsStay(video.State{Phase: video.Loading, Stream: true, Controls: true, Waiting: true}) {
		t.Fatal("the waiting view's controls do not stay")
	}
	if videoControlsStay(video.State{Phase: video.Playing, Stream: true, Controls: true, Frames: true}) {
		t.Fatal("a playing stream's controls stay")
	}
}
