package addonapi

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"
)

func TestTalkVoiceRoundTrip(t *testing.T) {
	var b bytes.Buffer
	in := []TalkVoice{{Epoch: 3, Rate: 24000, Samples: []int16{1, -2, 32767, -32768}}, {Epoch: 3, Rate: 24000, Last: true}}
	for _, v := range in {
		if err := WriteTalkVoice(&b, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range in {
		got, err := ReadTalkVoice(&b)
		if err != nil || got.Epoch != want.Epoch || got.Rate != want.Rate || got.Last != want.Last || !slices.Equal(got.Samples, want.Samples) {
			t.Fatalf("got %+v, %v, want %+v", got, err, want)
		}
	}
	if _, err := ReadTalkVoice(&b); !errors.Is(err, io.EOF) {
		t.Errorf("at the end: %v", err)
	}
}

func TestTalkVoiceBounds(t *testing.T) {
	for _, v := range []TalkVoice{{Rate: 8000, Samples: []int16{1}}, {Rate: 24000}, {Rate: 24000, Samples: make([]int16, TalkMaxSamples+1)}} {
		if WriteTalkVoice(io.Discard, v) == nil {
			t.Errorf("%d samples at %d written", len(v.Samples), v.Rate)
		}
	}
	head := func(rate uint32, flags, n uint16) []byte {
		h := make([]byte, TalkHeaderSize)
		binary.BigEndian.PutUint32(h[4:], rate)
		binary.BigEndian.PutUint16(h[8:], flags)
		binary.BigEndian.PutUint16(h[10:], n)
		return h
	}
	for name, h := range map[string][]byte{"rate": head(44100, 0, 1), "huge rate": head(1<<32-1, 0, 1),
		"none": head(24000, 0, 0), "too many": head(24000, 0, TalkMaxSamples+1)} {
		if _, err := ReadTalkVoice(bytes.NewReader(h)); err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v, want it refused by its header", name, err)
		}
	}
	if _, err := ReadTalkVoice(bytes.NewReader(head(24000, 0, 5))); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("cut short: %v", err)
	}
}

// A long answer goes in pieces, and what is left of it when a flush comes is not sent.
func TestTalkSayStopsAtAFlush(t *testing.T) {
	near, far := net.Pipe()
	tk := &Talk{conn: near}
	done := make(chan error, 1)
	go func() { done <- tk.Say(make([]int16, 3*TalkMaxSamples), 24000, true) }()
	if v, err := ReadTalkVoice(far); err != nil || len(v.Samples) != TalkMaxSamples || v.Last {
		t.Fatalf("first piece: %d samples, last %v, %v", len(v.Samples), v.Last, err)
	}
	flushed := make(chan struct{})
	go func() { tk.mu.Lock(); tk.epoch = 1; tk.mu.Unlock(); close(flushed) }()
	pieces := 1
	for {
		select {
		case err := <-done:
			if err != nil || pieces > 3 {
				t.Errorf("%d pieces, %v", pieces, err)
			}
			<-flushed
			_ = far.SetReadDeadline(time.Now().Add(5 * time.Second))
			go func() { _ = tk.Say([]int16{7}, 24000, true) }()
			if v, err := ReadTalkVoice(far); err != nil || v.Epoch != 1 || !v.Last {
				t.Errorf("after the flush: %+v, %v", v, err)
			}
			return
		default:
			_ = far.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			if _, err := ReadTalkVoice(far); err == nil {
				pieces++
			}
		}
	}
}

func TestTalkEventsAndMarks(t *testing.T) {
	b, _ := json.Marshal(TalkStart{Turn: 4, Language: "en-US", Seconds: 300})
	if st, ok := TalkStartOf(Event{EventTalkStart, b}); !ok || st.Turn != 4 || st.Seconds != 300 {
		t.Errorf("%+v %v", st, ok)
	}
	if _, ok := TalkEndedOf(Event{EventTalkStart, b}); ok {
		t.Error("a start read as an end")
	}
	for flags, want := range map[uint16][2]bool{0: {false, false}, TalkFlagNearSpeech: {false, false},
		TalkFlagNearKnown: {false, true}, TalkFlagNearKnown | TalkFlagNearSpeech: {true, true}} {
		if near, known := (MicFrame{Flags: flags}).NearSpeech(); near != want[0] || known != want[1] {
			t.Errorf("flags %#x: %v %v", flags, near, known)
		}
	}
	if (MicFlagSpeakerPlaying|MicFlagVoiceTurn)&(TalkFlagNearKnown|TalkFlagNearSpeech) != 0 {
		t.Error("the marks share a bit with room audio's")
	}
}
