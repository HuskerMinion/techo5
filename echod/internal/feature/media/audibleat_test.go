package media

import (
	"os"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// A received track's silence does not count as audio arriving (ReceivedAudibleAt, which the Wi-Fi
// watchers read); what is audible does.
func TestReceivedAudibleAtFollowsAudibleAudioOnly(t *testing.T) {
	s := NewStream(speaker.NewDriver(speaker.New()), speaker.New(), func() {}, func(string) {})
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	s.PlayPCM("AirPlay", pipeSrc{r}, speaker.Rate, 2)
	defer s.Stop()

	if _, err := w.Write(make([]byte, speaker.Rate/10*4)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if at := s.ReceivedAudibleAt(); !at.IsZero() {
		t.Fatalf("silence counted as audio at %v", at)
	}

	loud := make([]byte, speaker.Rate/10*4)
	for i := 0; i+1 < len(loud); i += 2 {
		loud[i], loud[i+1] = 0x00, 0x20 // 8192
	}
	before := time.Now()
	if _, err := w.Write(loud); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.ReceivedAudibleAt().Before(before) {
		if time.Now().After(deadline) {
			t.Fatalf("audible audio not noted: %v", s.ReceivedAudibleAt())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
