package mic

import "testing"

// A listener's drops are its own: another falling behind does not count against it.
func TestDroppedBy(t *testing.T) {
	s := &Source{listeners: map[int]*listener{}}
	wake, stop := s.Listen("wake")
	defer stop()
	_, stopBaby := s.Listen("babymon")
	defer stopBaby()
	for i := 0; i < 20; i++ { // the baby monitor's channel fills and drops; the wake loop reads its own
		s.mu.Lock()
		for _, l := range s.listeners {
			select {
			case l.ch <- []int16{0}:
			default:
				l.dropped++
				s.dropped.Add(1)
			}
		}
		s.mu.Unlock()
		<-wake
	}
	if got := s.DroppedBy("wake"); got != 0 {
		t.Errorf("wake lost %d", got)
	}
	if got := s.DroppedBy("babymon"); got != 12 {
		t.Errorf("babymon lost %d, want 12", got)
	}
}
