package linein

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// tone is n pieces of a sine at hz, its peak at level, on an offset.
func tone(n int, hz, level, offset float64) [][]byte {
	out := make([][]byte, n)
	at := 0
	for i := range out {
		out[i] = make([]byte, piece)
		for f := 0; f < speaker.LineInPeriod; f++ {
			v := int16(offset + level*math.Sin(2*math.Pi*hz*float64(at)/speaker.Rate))
			for c := range speaker.Channels {
				out[i][f*frame+c*2], out[i][f*frame+c*2+1] = byte(v), byte(uint16(v)>>8)
			}
			at++
		}
	}
	return out
}

// hearAll gives h the pieces and says how many it took to change, 0 for never.
func hearAll(h *hears, pieces [][]byte) int {
	for i, b := range pieces {
		if h.take(b) {
			return i + 1
		}
	}
	return 0
}

func TestWhatCountsAsPlaying(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pieces [][]byte
		starts bool
	}{
		{"music", tone(50, 1010, 3000, 0), true},
		{"silence", tone(500, 1000, 0, 0), false},
		{"converter noise", tone(500, 3000, 40, 0), false},
		{"an offset", tone(500, 1000, 0, 2000), false},
		{"some hum", tone(500, 60, 500, 0), false},
		{"the click of a plug", append(tone(5, 1010, 20000, 0), tone(200, 1000, 0, 0)...), false},
	} {
		h := &hears{}
		h.peak(tc.pieces[0])
		if got := hearAll(h, tc.pieces) > 0; got != tc.starts {
			t.Errorf("%s: started %v, want %v", tc.name, got, tc.starts)
		}
	}
}

// hum is n pieces of the mains at hz with its harmonics, the fundamental's peak at level.
func hum(n int, hz, level float64) [][]byte {
	out := make([][]byte, n)
	at := 0
	for i := range out {
		out[i] = make([]byte, piece)
		for f := 0; f < speaker.LineInPeriod; f++ {
			var s float64
			for h, part := range map[float64]float64{1: 1, 2: 0.3, 3: 0.6, 5: 0.4, 7: 0.25, 9: 0.15, 15: 0.05} {
				s += part * math.Sin(2*math.Pi*hz*h*float64(at)/speaker.Rate+h)
			}
			v := int16(level * s)
			for c := range speaker.Channels {
				out[i][f*frame+c*2], out[i][f*frame+c*2+1] = byte(v), byte(uint16(v)>>8)
			}
			at++
		}
	}
	return out
}

// The hum of the mains neither starts it nor holds it, with its harmonics, and a little off its pace as
// the mains are; music over the hum does.
func TestHumDoesNotCount(t *testing.T) {
	for _, hz := range []float64{50, 60, 49.98, 60.02} {
		h := &hears{}
		hearAll(h, hum(1, hz, 3000))
		if hearAll(h, hum(500, hz, 3000)) != 0 {
			t.Errorf("%g Hz started it", hz)
		}
		h = &hears{}
		if hearAll(h, tone(50, 1010, 3000, 0)) == 0 {
			t.Fatal("music did not start it")
		}
		if hearAll(h, hum(quietPieces+5, hz, 3000)) == 0 {
			t.Errorf("%g Hz held it", hz)
		}
		over, music := hum(50, hz, 3000), tone(50, 1010, 3000, 0)
		for i := range over {
			for j := 0; j < piece; j += 2 {
				v := int16(uint16(over[i][j])|uint16(over[i][j+1])<<8) + int16(uint16(music[i][j])|uint16(music[i][j+1])<<8)
				over[i][j], over[i][j+1] = byte(v), byte(uint16(v)>>8)
			}
		}
		if hearAll(&hears{}, over) == 0 {
			t.Errorf("music over %g Hz did not start it", hz)
		}
	}
}

// Clicks with silence between them do not add up to something playing.
func TestClicksDoNotAddUp(t *testing.T) {
	h := &hears{}
	for range 20 {
		if hearAll(h, tone(3, 1010, 20000, 0)) != 0 || hearAll(h, tone(breakPieces+1, 1000, 0, 0)) != 0 {
			t.Fatal("clicks counted as playing")
		}
	}
}

// It stays on through a quiet passage and the gap between songs, and is over after quietPieces of nothing.
func TestItIsOverAfterTheQuiet(t *testing.T) {
	h := &hears{}
	if got := hearAll(h, tone(50, 1010, 3000, 0)); got != startPieces {
		t.Fatalf("started after %d pieces, want %d", got, startPieces)
	}
	if hearAll(h, tone(2*quietPieces, 1010, 180, 0)) != 0 {
		t.Error("a quiet passage ended it")
	}
	if hearAll(h, tone(quietPieces/2, 1000, 0, 0)) != 0 || hearAll(h, tone(1, 1010, 3000, 0)) != 0 {
		t.Error("a gap ended it")
	}
	if got := hearAll(h, tone(2*quietPieces, 1000, 0, 0)); got < quietPieces || got > quietPieces+2 {
		t.Errorf("over after %d pieces of silence, want %d", got, quietPieces)
	}
}

// fed is a feed whose player is the test.
func fed() (*feed, *[]media.PCMSource) {
	var got []media.PCMSource
	return &feed{play: func(s media.PCMSource) { got = append(got, s) }}, &got
}

func all(f *feed, pieces [][]byte) {
	for _, b := range pieces {
		f.take(b)
	}
}

// read reads n bytes of s.
func read(t *testing.T, s media.PCMSource, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	_ = s.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(s, b); err != nil {
		t.Fatal(err)
	}
	return b
}

// The player gets the audio from a cushion before the moment it was known to play, in order and whole, and
// the end once it is over. Silence before it never took the speaker.
func TestTheFeedStartsAndEnds(t *testing.T) {
	f, got := fed()
	all(f, tone(100, 1000, 0, 0))
	if len(*got) != 0 {
		t.Fatal("silence took the speaker")
	}
	music := tone(startPieces+4, 1010, 3000, 0)
	all(f, music)
	if len(*got) != 1 {
		t.Fatalf("%d sources, want 1", len(*got))
	}
	want := bytes.Join(music[startPieces-cushion/piece:], nil)
	if !bytes.Equal(read(t, (*got)[0], len(want)), want) {
		t.Error("what was played is not what was heard")
	}
	f.stop()
	if _, err := (*got)[0].Read(make([]byte, 8)); !errors.Is(err, io.EOF) {
		t.Errorf("after the end: %v", err)
	}
}

// A player that let go of it (a stop, other music) does not get it back until it stops and starts again.
func TestLetGoItIsNotTakenBack(t *testing.T) {
	f, got := fed()
	all(f, tone(startPieces, 1010, 3000, 0))
	_ = (*got)[0].Close()
	all(f, tone(200, 1010, 3000, 0))
	if len(*got) != 1 || f.out != nil {
		t.Fatalf("%d sources, still feeding %v", len(*got), f.out != nil)
	}
	all(f, tone(quietPieces+2, 1000, 0, 0))
	all(f, tone(startPieces+1, 1010, 3000, 0))
	if len(*got) != 2 {
		t.Errorf("%d sources after it played again, want 2", len(*got))
	}
	f.stop()
}

// A player that does not read never holds the input up, and what it gets later is whole pieces.
func TestAPlayerThatDoesNotRead(t *testing.T) {
	f, got := fed()
	all(f, tone(startPieces+60, 1010, 3000, 0))
	f.stop()
	b, err := io.ReadAll((*got)[0])
	if err != nil || len(b) == 0 || len(b)%piece != 0 {
		t.Errorf("read %d bytes, %v", len(b), err)
	}
}

// A queue a reply emptied gets its cushion back, once; one grown long is cut.
func TestTheQueueIsKept(t *testing.T) {
	f, got := fed()
	all(f, tone(startPieces, 1010, 3000, 0))
	read(t, (*got)[0], cushion)
	one := tone(1, 1010, 3000, 0)[0]

	f.since = refillPieces
	f.pending(speaker.OutputLatency)
	f.take(one)
	if b := read(t, (*got)[0], cushion+piece); !bytes.Equal(b[:cushion], make([]byte, cushion)) || !bytes.Equal(b[cushion:], one) {
		t.Error("an empty queue was not given a cushion and then the audio")
	}
	f.pending(speaker.OutputLatency)
	f.take(one) // too soon for another
	if !bytes.Equal(read(t, (*got)[0], piece), one) {
		t.Error("a second cushion right after the first")
	}
	f.pending(speaker.OutputLatency + longQueue + time.Millisecond)
	f.take(one)
	f.pending(speaker.OutputLatency + 100*time.Millisecond)
	f.take(one)
	f.stop()
	if b, _ := io.ReadAll((*got)[0]); !bytes.Equal(b, one) {
		t.Errorf("%d bytes from a long queue, want one piece dropped", len(b))
	}
}

// A cushion dropped because a reply held the track up is not what the next one waits long for: the queue
// is filled within 200 ms of the track going on.
func TestTheCushionAfterAHold(t *testing.T) {
	f, got := fed()
	all(f, tone(startPieces, 1010, 3000, 0))
	for range 100 { // held: whatever is read is dropped, and the queue is empty
		f.pending(speaker.OutputLatency)
		f.take(tone(1, 1010, 3000, 0)[0])
		b := make([]byte, 16*piece)
		_ = (*got)[0].SetReadDeadline(time.Now().Add(time.Second))
		if _, err := (*got)[0].Read(b); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for ; n < 20; n++ {
		f.pending(speaker.OutputLatency)
		f.take(tone(1, 1010, 3000, 0)[0])
		if f.since == 0 {
			break
		}
	}
	if n >= 10 {
		t.Errorf("the cushion came after %d reads, want at most 10", n+1)
	}
	f.stop()
}

var inputMusic = tone(250, 1010, 3000, 0)

// input is a jack that sends music, with an overrun now and then, until it fails.
type input struct {
	n    int
	last error
}

func (i *input) Read(b []byte) (int, error) {
	i.n++
	switch {
	case i.n == 20:
		return 0, alsa.ErrOverrun
	case i.n > 200 && i.last != nil:
		return 0, i.last
	}
	return copy(b, inputMusic[i.n%len(inputMusic)]), nil
}

func TestListenEnds(t *testing.T) {
	f, got := fed()
	in := &input{last: speaker.ErrLineInOver}
	if err := f.listen(context.Background(), in, func() bool { return true }); !errors.Is(err, speaker.ErrLineInOver) {
		t.Errorf("the jack taken: %v", err)
	}
	if len(*got) != 1 {
		t.Errorf("%d sources, want 1, an overrun aside", len(*got))
	}
	f.stop()

	in = &input{}
	if err := f.listen(context.Background(), in, func() bool { return false }); err != nil || in.n >= lookPieces {
		t.Errorf("not wanted: %v after %d reads", err, in.n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.listen(ctx, in, func() bool { return true }); err != nil {
		t.Errorf("canceled: %v", err)
	}
}

// Through the real player: it is what is being received, and it is let go when it is over.
func TestItIsAReceivedTrack(t *testing.T) {
	out := speaker.New()
	s := media.NewStream(speaker.NewDriver(out), out, func() {}, func(string) {})
	f := &feed{play: func(src media.PCMSource) { s.PlayPCM(media.LineInName, src, speaker.Rate, speaker.Channels) }}
	all(f, tone(startPieces, 1010, 3000, 0))
	if s.Receiving() != media.LineInName {
		t.Fatalf("receiving %q", s.Receiving())
	}
	f.stop()
	for end := time.Now().Add(5 * time.Second); s.Receiving() != ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the track did not end with the audio")
		}
	}
}

var _ media.PCMSource = (*os.File)(nil)
