//go:build linux && dot && cannoli && churro && !panel

package improv

import (
	"testing"
	"time"
)

func TestRadioHandoff(t *testing.T) {
	m := &Improv{open: true, stop: make(chan struct{}, 1)}
	if m.yieldRadio(0) {
		t.Fatal("took busy radio")
	}
	go func() {
		<-m.stop
		m.mu.Lock()
		m.open = false
		m.mu.Unlock()
	}()
	if !m.yieldRadio(time.Second) {
		t.Fatal("failed to release radio")
	}
}
