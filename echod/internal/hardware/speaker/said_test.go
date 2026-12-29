package speaker

import (
	"testing"
	"time"
)

func saidChunk(v int16, frames int) []int16 {
	out := make([]int16, frames*Channels)
	for i := range out {
		out[i] = v
	}
	return out
}

// What a reply played is kept for SaidLength, a gap in it as silence, and nothing of any other sound.
func TestSaidKeepsTheReply(t *testing.T) {
	var s said
	s.note(saidChunk(500, period), false)
	s.note(nil, true)
	if got := s.last(); got != nil {
		t.Fatalf("kept %d samples with no reply", len(got))
	}

	s.note(saidChunk(100, period), true)
	s.note(nil, true)
	s.note(saidChunk(200, period/2), true)
	got := s.last()
	if len(got) != 3*period {
		t.Fatalf("kept %d samples, want %d", len(got), 3*period)
	}
	for i, want := range map[int]int16{0: 100, period: 0, 2 * period: 200, 3*period - 1: 0} {
		if got[i] != want {
			t.Errorf("sample %d is %d, want %d", i, got[i], want)
		}
	}

	// Longer than it keeps: the newest, oldest first.
	n := saidLen/period + 5
	for i := range n {
		s.note(saidChunk(int16(i+1), period), true)
	}
	got = s.last()
	if len(got) != saidLen || got[len(got)-1] != int16(n) {
		t.Fatalf("kept %d samples ending in %d, want %d ending in %d", len(got), got[len(got)-1], saidLen, n)
	}
	for i := 1; i < len(got); i++ {
		if got[i] < got[i-1] {
			t.Fatalf("sample %d is older than the one before it", i)
		}
	}

	// Another sound is silence here, and after enough of it nothing is left.
	for range saidLen/period + 1 {
		s.note(saidChunk(900, period), false)
	}
	if got := s.last(); got != nil {
		t.Fatalf("kept %d samples of silence", len(got))
	}
}

// The reply on its way out is what Said has, at the microphones' rate.
func TestSaidIsWhatTheQueuePlayed(t *testing.T) {
	p := &Player{}
	p.SetRole(RoleVoice)
	const periods = 20
	p.pending = saidChunk(1000, periods*period)
	buf := make([]byte, period*Channels*2)
	for range periods {
		p.fill(buf)
	}
	got := p.Said()
	if want := periods * period / saidFactor; len(got) < want-1 || len(got) > want+1 {
		t.Fatalf("%d samples, want about %d", len(got), want)
	}
	if v := got[len(got)/2]; v < 990 || v > 1010 {
		t.Errorf("the middle is %d, want about 1000", v)
	}
	if d := time.Duration(len(got)) * time.Second / 16000; d > SaidLength {
		t.Errorf("%v kept, more than %v", d, SaidLength)
	}
}

// The level is of what is being heard, not of the newest: it follows `ago` back into the reply, rises
// with the voice, and is nothing in silence or with no reply.
func TestSaidLevelIsOfWhatIsHeard(t *testing.T) {
	var s said
	if got := s.level(0); got != 0 {
		t.Fatalf("no reply reads %v", got)
	}
	const n = 4 // periods of each, longer than levelSpan on every board
	for _, v := range []int16{800, 6000, 0} {
		for range n {
			s.note(saidChunk(v, period), true)
		}
	}
	silent, loud, soft := s.level(0), s.level(n*period), s.level(2*n*period)
	if silent != 0 || soft <= 0 || loud <= soft || loud > 1 {
		t.Errorf("soft %v, loud %v, silent %v", soft, loud, silent)
	}
}

// Words in a reply's first second are still there when a near miss is looked at 3 seconds in (#1219).
func TestSaidStillHasTheStartOfAReply(t *testing.T) {
	var s said
	const word, looked = 9 * Rate / 10, 3 * Rate
	for at := 0; at < looked; at += period {
		v := int16(100)
		if at <= word && word < at+period {
			v = 9000
		}
		s.note(saidChunk(v, period), true)
	}
	for _, v := range s.last() {
		if v == 9000 {
			return
		}
	}
	t.Error("the word at 0.9 seconds is gone after 3")
}
