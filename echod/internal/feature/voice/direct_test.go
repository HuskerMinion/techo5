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
		speak(func(typ string, pcm []byte) {
			_, _ = fmt.Fprintf(c, `{"type":%q,"data":{"rate":%d,"width":2,"channels":1},"payload_length":%d}`+"\n",
				typ, speaker.VoiceRate, len(pcm))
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
}

func newPosts() *posts { return &posts{first: make(chan struct{})} }

func (p *posts) post(e event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e.kind != evStreamAudio {
		return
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
