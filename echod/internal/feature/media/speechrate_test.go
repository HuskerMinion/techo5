package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// toneWAV is a whole mono WAVE file of secs of a sine at hz, sampled at rate, at amplitude.
func toneWAV(hz float64, rate int, secs, amplitude float64) []byte {
	n := int(secs * float64(rate))
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+2*n))
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint32(rate))
	_ = binary.Write(&b, binary.LittleEndian, uint32(rate*2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(2*n))
	for i := range n {
		v := int16(amplitude * math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	return b.Bytes()
}

// toneLevel is the amplitude of the hz component of x, sampled at rate (one Hann-windowed DFT bin).
func toneLevel(x []int16, hz float64, rate int) float64 {
	var re, im, wsum float64
	for i, v := range x {
		w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(len(x)-1))
		a := 2 * math.Pi * hz * float64(i) / float64(rate)
		re += w * float64(v) * math.Cos(a)
		im += w * float64(v) * math.Sin(a)
		wsum += w
	}
	return 2 * math.Hypot(re, im) / wsum
}

func middle(x []int16) []int16 { return x[len(x)/4 : 3*len(x)/4] }

// A voice made at 22.05 kHz keeps what it has above 8 kHz (#858): a 10 kHz tone in a 22.05 kHz WAV,
// served whole, comes out at the speaker's rate at nearly the level it went in at, and then reaches
// the stereo the mix takes. Brought down to the voice rate, as it was, it could not exist at all.
func TestA22kHzAnnouncementKeepsItsTreble(t *testing.T) {
	samples, rate, err := decode(toneWAV(10000, 22050, 0.5, 8000), "audio/wav", "test")
	if err != nil {
		t.Fatal(err)
	}
	if rate != speaker.Rate {
		t.Fatalf("decoded at %d Hz, want the speaker's %d", rate, speaker.Rate)
	}
	if want := speaker.Rate / 2; len(samples) < want-2 || len(samples) > want+2 {
		t.Fatalf("half a second came out as %d samples, want %d", len(samples), want)
	}
	if got := toneLevel(middle(samples), 10000, rate); got < 0.9*8000 {
		t.Fatalf("10 kHz came out at %.0f of 8000", got)
	}

	stereo := speaker.FullRateVoice(samples, nil)
	left := make([]int16, len(samples))
	for i := range left {
		left[i] = stereo[2*i]
	}
	if got := toneLevel(middle(left), 10000, rate); got < 0.8*8000 {
		t.Fatalf("10 kHz reached the mix at %.0f of 8000", got)
	}
}

// The same file streamed in pieces, as an announcement is fetched, is handed on at the speaker's rate
// with its treble, as one signal.
func TestA22kHzAnnouncementStreamsWithItsTreble(t *testing.T) {
	body := toneWAV(10000, 22050, 0.5, 8000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for at := 0; at < len(body); at += 777 {
			_, _ = w.Write(body[at:min(at+777, len(body))])
			w.(http.Flusher).Flush()
		}
	}))
	defer srv.Close()

	out := newFakeOut(1 << 20)
	s := &SpeechStream{Buffer: 50 * time.Millisecond}
	if err := PlaySpeech(context.Background(), srv.URL, s, out); err != nil {
		t.Fatal(err)
	}
	got, _ := out.all()
	for _, r := range out.rates {
		if r != speaker.Rate {
			t.Fatalf("played at %v, want only %d Hz", out.rates, speaker.Rate)
		}
	}
	tail := speaker.Rate * Tail / 1000
	speech := got[:len(got)-tail]
	if want := speaker.Rate / 2; len(speech) < want-100 || len(speech) > want+2 {
		t.Fatalf("half a second played as %d samples, want about %d", len(speech), want)
	}
	if lv := toneLevel(middle(speech), 10000, speaker.Rate); lv < 0.9*8000 {
		t.Fatalf("10 kHz played at %.0f of 8000", lv)
	}
	if secs := s.Seconds(); math.Abs(secs-0.5) > 0.01 {
		t.Fatalf("the stream counts %.3f s, want 0.5", secs)
	}
}

// Speech at the speaker's rate keeps its timing: the cushion is the same length of time, the stream
// counts seconds by its rate, and the tail is the same silence.
func TestSpeechAtTheSpeakersRateKeepsItsTiming(t *testing.T) {
	out := newFakeOut(0)
	s := &SpeechStream{Buffer: 100 * time.Millisecond}
	chunk := func(ms int) []byte { return make([]byte, 2*ms*speaker.Rate/1000) }
	if s.TakeAt(chunk(60), speaker.Rate, out) {
		t.Fatal("60 ms played before a 100 ms cushion filled")
	}
	if !s.TakeAt(chunk(40), speaker.Rate, out) {
		t.Fatal("the cushion did not play once 100 ms had arrived")
	}
	if got := s.Seconds(); math.Abs(got-0.1) > 1e-9 {
		t.Fatalf("100 ms at the speaker's rate counted as %.4f s", got)
	}
	s.Finish(out)
	got, _ := out.all()
	if len(got) != speaker.Rate/10 || out.rates[0] != speaker.Rate {
		t.Fatalf("played %d samples at %v, want %d at %d", len(got), out.rates, speaker.Rate/10, speaker.Rate)
	}

	// The voice rate is counted at its own rate still.
	v := &SpeechStream{}
	v.Take(make([]byte, 2*speaker.VoiceRate/10), newFakeOut(0))
	if got := v.Seconds(); math.Abs(got-0.1) > 1e-9 {
		t.Fatalf("100 ms at the voice rate counted as %.4f s", got)
	}
}

// Louder speech follows a word in the same time at either rate: its attack and release are times,
// not counts of samples.
func TestLouderKeepsItsTimesAtTheSpeakersRate(t *testing.T) {
	step := func(rate int) float64 {
		l := &Louder{rate: rate}
		in := make([]int16, rate/200) // 5 ms of a loud level
		for i := range in {
			in[i] = 16000
		}
		l.Process(in)
		return l.env
	}
	slow, fast := step(speaker.VoiceRate), step(speaker.Rate)
	if math.Abs(slow-fast) > 0.01*slow {
		t.Fatalf("after 5 ms the level followed to %.4f at 16 kHz and %.4f at 48 kHz", slow, fast)
	}
}

// What goes into a call stays at the call's rate, low-passed on the way down: a second at the speaker's
// rate is a second at the voice rate, and a 10 kHz tone does not fold back into the call as 6 kHz.
func TestSpeechAtTheSpeakersRateGoesIntoACallAtTheCallsRate(t *testing.T) {
	var said []int16
	s := &SpeechStream{Say: func(p []int16) { said = append(said, p...) }}
	wav := toneWAV(10000, speaker.Rate, 1, 8000)
	pcm := wav[44:]
	out := newFakeOut(1 << 20)
	for at := 0; at < len(pcm); at += 3072 {
		s.TakeAt(pcm[at:min(at+3072, len(pcm))], speaker.Rate, out)
	}
	s.Finish(out)
	if n := len(said); n < speaker.VoiceRate-2 || n > speaker.VoiceRate {
		t.Fatalf("a second into the call was %d samples, want %d", n, speaker.VoiceRate)
	}
	if lv := toneLevel(middle(said), 6000, speaker.VoiceRate); lv > 0.01*8000 {
		t.Fatalf("10 kHz folded into the call at 6 kHz, level %.0f", lv)
	}
}
