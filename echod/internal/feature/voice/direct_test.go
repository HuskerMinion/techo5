package voice

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// ttsServer is a Wyoming text-to-speech server for one answer: speak sends events with say, and the
// connection closes when it returns. gone is closed once the device has hung up.
func ttsServer(t *testing.T, speak func(say func(typ string, pcm []byte), gone <-chan struct{})) config.Brain {
	t.Helper()
	return ttsServerAt(t, func(say func(string, int, []byte), gone <-chan struct{}) {
		speak(func(typ string, pcm []byte) { say(typ, speaker.VoiceRate, pcm) }, gone)
	})
}

// ttsServerAt is ttsServer for a server that says what rate each event is at.
func ttsServerAt(t *testing.T, speak func(say func(typ string, rate int, pcm []byte), gone <-chan struct{})) config.Brain {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var h struct {
			DataLength int64 `json:"data_length"`
		}
		_ = json.Unmarshal(line, &h)
		_, _ = io.CopyN(io.Discard, r, h.DataLength)
		gone := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, r); close(gone) }()
		speak(func(typ string, rate int, pcm []byte) {
			_, _ = fmt.Fprintf(c, `{"type":%q,"data":{"rate":%d,"width":2,"channels":1},"payload_length":%d}`+"\n",
				typ, rate, len(pcm))
			_, _ = c.Write(pcm)
		}, gone)
	}()
	return config.Brain{TTS: l.Addr().String()}
}

// posts is what a direct turn tells the conversation.
type posts struct {
	mu    sync.Mutex
	audio [][]byte
	first chan struct{}

	// playing says the reply's errand takes each piece as it comes; otherwise none is taken, as while
	// another sound finishes.
	playing bool
}

func newPosts() *posts { return &posts{first: make(chan struct{})} }

func (p *posts) post(e event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e.kind != evStreamAudio {
		return
	}
	if p.playing && e.taken != nil {
		e.taken.Add(1)
	}
	if p.audio = append(p.audio, e.audio); len(p.audio) == 1 {
		close(p.first)
	}
}

func (p *posts) got() (events, bytes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.audio {
		bytes += len(a)
	}
	return len(p.audio), bytes
}

func arrives(t *testing.T, c <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s never came", what)
	}
}

// A long answer is heard from its first sentence, not once the server has made the last.
func TestADirectAnswerIsPostedAsItArrives(t *testing.T) {
	p := newPosts()
	b := ttsServer(t, func(say func(string, []byte), gone <-chan struct{}) {
		say("audio-start", nil)
		say("audio-chunk", make([]byte, 3200))
		select {
		case <-p.first: // the second sentence waits until the first has been posted
		case <-gone:
			return
		}
		say("audio-chunk", make([]byte, 1600))
		say("audio-stop", nil)
	})
	var at time.Time
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		at, err = newDirect(p.post).say(context.Background(), b, "One. Two.")
	}()
	arrives(t, p.first, "the first sentence")
	arrives(t, done, "the end of the answer")
	if err != nil || at.IsZero() {
		t.Fatalf("said at %v, error %v", at, err)
	}
	if _, n := p.got(); n != 4800 {
		t.Fatalf("%d bytes posted, want all 4800", n)
	}
}

// A fast server's burst goes over in few events, so a reply waiting for another sound to finish does not
// overrun its queue and lose words.
func TestADirectAnswersBurstIsNotAFloodOfEvents(t *testing.T) {
	const chunks = 2000
	p := newPosts()
	b := ttsServer(t, func(say func(string, []byte), _ <-chan struct{}) {
		for range chunks {
			say("audio-chunk", make([]byte, 1024))
		}
		say("audio-stop", nil)
	})
	start := time.Now()
	if _, err := newDirect(p.post).say(context.Background(), b, "A long story."); err != nil {
		t.Fatal(err)
	}
	// One at once, one at the end, and one for each turn between.
	events, n := p.got()
	if most := int(time.Since(start)/speechEvery) + 2; events > most {
		t.Errorf("%d events, want at most %d", events, most)
	}
	if n != chunks*1024 {
		t.Errorf("%d bytes posted, want all %d", n, chunks*1024)
	}
}

// What was said before the server failed stands, and is told apart from an answer that never began.
func TestADirectAnswerThatFails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		bytes int
	}{{"before any of it", 0}, {"part way", 3200}} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPosts()
			b := ttsServer(t, func(say func(string, []byte), _ <-chan struct{}) {
				if tc.bytes > 0 {
					say("audio-chunk", make([]byte, tc.bytes))
				}
			})
			at, err := newDirect(p.post).say(context.Background(), b, "Hello.")
			if err == nil {
				t.Fatal("no error")
			}
			if at.IsZero() != (tc.bytes == 0) {
				t.Errorf("said at %v with %d bytes sent", at, tc.bytes)
			}
			if _, n := p.got(); n != tc.bytes {
				t.Errorf("%d bytes posted, want %d", n, tc.bytes)
			}
		})
	}
}

// A server that goes quiet part way does not hold the turn in its reply for good.
func TestADirectAnswerThatStallsEnds(t *testing.T) {
	was := directStall
	directStall = 200 * time.Millisecond
	t.Cleanup(func() { directStall = was })
	b := ttsServer(t, func(say func(string, []byte), gone <-chan struct{}) {
		say("audio-chunk", make([]byte, 3200))
		<-gone
	})
	done := make(chan struct{})
	var err error
	go func() {
		defer close(done)
		_, err = newDirect(newPosts().post).say(context.Background(), b, "Hello.")
	}()
	arrives(t, done, "the end of a stalled answer")
	if err != errSpeechStalled {
		t.Fatalf("error %v, want %v", err, errSpeechStalled)
	}
}

// A turn that is stopped posts nothing more, or the rest of its answer would be said in the next one, and
// the server is hung up on rather than left speaking to nobody.
func TestAStoppedDirectAnswerPostsNothingMore(t *testing.T) {
	p := newPosts()
	hungUp := make(chan struct{})
	b := ttsServer(t, func(say func(string, []byte), gone <-chan struct{}) {
		defer close(hungUp)
		for {
			select {
			case <-gone:
				return
			case <-time.After(5 * time.Millisecond):
				say("audio-chunk", make([]byte, 320))
			}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = newDirect(p.post).say(ctx, b, "A long story.")
	}()
	arrives(t, p.first, "the first of the answer")
	cancel()
	before, _ := p.got()
	arrives(t, done, "the end of a stopped answer")
	arrives(t, hungUp, "the server being hung up on")
	if after, _ := p.got(); after > before+1 { // one may have been on its way as the turn stopped
		t.Fatalf("%d events after the turn was stopped", after-before)
	}
}

// The conversation plays the pieces as one reply, and the turn ends once the last has been heard.
func TestADirectAnswerPlaysAsOneReply(t *testing.T) {
	c := thinkingTurn(t)
	b := ttsServer(t, func(say func(string, []byte), _ <-chan struct{}) {
		for range 3 {
			say("audio-chunk", make([]byte, 3200))
			time.Sleep(speechEvery)
		}
		say("audio-stop", nil)
	})
	go func() {
		_, _ = newDirect(c.postSure).say(context.Background(), b, "One. Two. Three.")
		c.postSure(event{kind: evStreamEnd})
	}()
	c.handle(next(t, c, evStreamAudio))
	if c.phase != phaseReplying {
		t.Fatalf("phase %s once speech arrived, want replying", c.phase)
	}
	id := c.reply.id
	c.handle(next(t, c, evStreamEnd))
	if c.reply.id != id {
		t.Fatalf("the answer became reply %d part way, was %d", c.reply.id, id)
	}
	if c.reply.stream == nil || !c.reply.stream.ended {
		t.Fatal("the reply was not told that was all")
	}
}

// fastEvery has the direct reply hand over pieces every millisecond for one test, so one that overruns the
// errand's queue shows without a wait of seconds.
func fastEvery(t *testing.T) {
	was := speechEvery
	speechEvery = time.Millisecond
	t.Cleanup(func() { speechEvery = was })
}

// A long burst while the errand takes nothing - another sound finishing - stops at speechAhead pieces,
// and the rest goes over as one: nothing is dropped from a full queue (#1096).
func TestADirectAnswerWaitsForTheErrand(t *testing.T) {
	fastEvery(t)
	const chunks = 400
	p := newPosts()
	b := ttsServer(t, func(say func(string, []byte), _ <-chan struct{}) {
		for range chunks {
			say("audio-chunk", make([]byte, 320))
			time.Sleep(2 * time.Millisecond)
		}
		say("audio-stop", nil)
	})
	if _, err := newDirect(p.post).say(context.Background(), b, "A long story."); err != nil {
		t.Fatal(err)
	}
	events, n := p.got()
	if events > speechAhead+1 || events >= chunkQueue {
		t.Errorf("%d pieces handed over with none taken, want at most %d", events, speechAhead+1)
	}
	if n != chunks*320 {
		t.Errorf("%d bytes posted, want all %d", n, chunks*320)
	}
}

// While the errand keeps up, pieces keep going over at their pace.
func TestADirectAnswerFlowsWhileTaken(t *testing.T) {
	fastEvery(t)
	const chunks = 400
	p := newPosts()
	p.playing = true
	b := ttsServer(t, func(say func(string, []byte), _ <-chan struct{}) {
		for range chunks {
			say("audio-chunk", make([]byte, 320))
			time.Sleep(2 * time.Millisecond)
		}
		say("audio-stop", nil)
	})
	if _, err := newDirect(p.post).say(context.Background(), b, "A long story."); err != nil {
		t.Fatal(err)
	}
	if events, n := p.got(); events <= speechAhead+1 || n != chunks*320 {
		t.Errorf("%d pieces of %d bytes, want more than %d and all %d", events, n, speechAhead+1, chunks*320)
	}
}

// A server that changes rate part way is brought to the rate the answer plays at from there at its new
// rate, not through the first rate's filter: the speech keeps its length, so it plays at the right speed
// (#1096), and all of it is at one rate.
func TestADirectAnswerChangingRate(t *testing.T) {
	for _, c := range []struct{ first, second, want int }{
		{speaker.VoiceRate, 2 * speaker.VoiceRate, speaker.VoiceRate},
		{24000, speaker.VoiceRate, speaker.Rate},
		{24000, 22050, speaker.Rate},
	} {
		b := ttsServerAt(t, func(say func(string, int, []byte), _ <-chan struct{}) {
			say("audio-start", c.first, nil)
			say("audio-chunk", c.first, make([]byte, c.first/2*2)) // half a second
			say("audio-start", c.second, nil)
			say("audio-chunk", c.second, make([]byte, c.second/4*2)) // a quarter
			say("audio-chunk", c.second, make([]byte, c.second/4*2)) // and another
			say("audio-stop", c.second, nil)
		})
		got := 0
		if err := speech(context.Background(), b, "One. Two.", func(pcm []int16, rate int) error {
			if rate != c.want {
				t.Errorf("%d then %d Hz: a piece at %d Hz, want %d", c.first, c.second, rate, c.want)
			}
			got += len(pcm)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		// 22.05 kHz does not divide into quarters, which leaves it two samples short of a second.
		if got < c.want-6 || got > c.want {
			t.Errorf("%d then %d Hz: %d samples at %d Hz, want a second of speech", c.first, c.second, got, c.want)
		}
	}
}

// Speech made above the voice rate is posted at the speaker's rate, as a reply fetched from its url is,
// and plays for as long as it was made to; speech at the voice rate stays at it.
func TestADirectAnswerPlaysAtTheRateItKeepsItsBandAt(t *testing.T) {
	for made, want := range map[int]int{speaker.VoiceRate: speaker.VoiceRate, 22050: speaker.Rate, 24000: speaker.Rate, speaker.Rate: speaker.Rate} {
		c := thinkingTurn(t)
		b := ttsServerAt(t, func(say func(string, int, []byte), _ <-chan struct{}) {
			say("audio-start", made, nil)
			say("audio-chunk", made, make([]byte, made/2*2)) // half a second
			say("audio-stop", made, nil)
		})
		go func() {
			_, _ = newDirect(c.postSure).say(context.Background(), b, "One.")
			c.postSure(event{kind: evStreamEnd})
		}()
		e := next(t, c, evStreamAudio)
		if e.rate != want {
			t.Errorf("made at %d Hz: posted at %d, want %d", made, e.rate, want)
		}
		c.handle(e)
		s := c.reply.stream
		c.handle(next(t, c, evPlayed))
		if got := s.speech.Seconds(); got < 0.49 || got > 0.51 {
			t.Errorf("made at %d Hz: half a second plays for %.2f s", made, got)
		}
	}
}
