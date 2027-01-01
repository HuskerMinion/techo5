package detect

import (
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
)

// callWord is a wake word id as an intercom call compares it with the far end's (#948): the spoken word,
// so the unit's own Amazon engine ("vendor_alexa") and our models of Alexa ("alexa", "alexa_v2_extra",
// any "alexa_..." id) are one word, and a trial version on the end of an id does not make a new one.
func callWord(id string) string {
	id = wakeword.SharedName(id)
	if id == "alexa" || strings.HasPrefix(id, "alexa_") {
		return "alexa"
	}
	return id
}

// loadedCallWords are the words this engine's slots listen for, as callWord names them.
func loadedCallWords(e *Engine) []string {
	var out []string
	for n := 0; n < wakeword.Slots; n++ {
		m, ok := e.Loaded(n)
		if !ok {
			continue
		}
		w := callWord(m.ID)
		dup := false
		for _, o := range out {
			dup = dup || o == w
		}
		if !dup {
			out = append(out, w)
		}
	}
	return out
}

// followCallWords keeps phone told which words the slots listen for, so an intercom call can tell its far
// end and compare the far end's.
func followCallWords(e *Engine) {
	e.mu.Lock()
	prev := e.OnSlots
	e.OnSlots = func() {
		if prev != nil {
			prev()
		}
		phone.SetWakeWords(loadedCallWords(e))
	}
	e.mu.Unlock()
}
