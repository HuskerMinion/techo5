package setup

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
)

// The wake words an add-on answers are ticked on its card, never one that something else answers, and the
// other pages then say who does.
func TestAddonTalkCard(t *testing.T) {
	was, wasReady := addonTalks, addonTalkReady
	t.Cleanup(func() { addonTalks, addonTalkReady = was, wasReady })
	addonTalks = func(id string) bool { return id != "techo5-other" }
	addonTalkReady = func(string) (bool, string) { return false, "Not <signed> in" }
	f, c := in(t)
	if err := config.Set().Wake(0).ID("one"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).ID("two"); err != nil {
		t.Fatal(err)
	}
	card := func(id string) string {
		w := httptest.NewRecorder()
		addonTalk(w, "tok", addons.Status{ID: id})
		return w.Body.String()
	}
	save := func(id string, slots ...string) string {
		v := url.Values{"what": {"addon-talk"}, "id": {id}}
		for _, s := range slots {
			v.Set(s, "yes")
		}
		return post(t, f, c, v).Query().Get("problem")
	}
	answers := func() string { return config.Get().Wake.Slot(0).Talk + "," + config.Get().Wake.Slot(1).Talk }

	if got := card("techo5-other"); got != "" || save("techo5-other", "slot0") == "" || answers() != "," {
		t.Errorf("an add-on without talk: %q, %s", got, answers())
	}
	if got := card("chat"); strings.Contains(got, "checked") || strings.Contains(got, "disabled") ||
		strings.Count(got, `type="checkbox"`) != 2 || !strings.Contains(got, "Not &lt;signed&gt; in") {
		t.Errorf("at first: %s", got)
	}
	if p := save("chat", "slot0"); p != "" || answers() != "chat," {
		t.Fatalf("saved %s: %s", answers(), p)
	}
	if got := card("chat"); strings.Count(got, " checked") != 1 {
		t.Errorf("chosen: %s", got)
	}
	// Another add-on's card, and the pages of what else can answer a wake word, leave it alone.
	if got := card("second"); strings.Count(got, " disabled") != 1 || strings.Contains(got, " checked") {
		t.Errorf("another's: %s", got)
	}
	if save("second", "slot0", "slot1") == "" || answers() != "chat," {
		t.Errorf("took another's: %s", answers())
	}
	if p := save("second"); p != "" || answers() != "chat," {
		t.Errorf("nothing ticked: %s, %s", answers(), p)
	}
	w := httptest.NewRecorder()
	realtimeSection(w, "tok")
	if got := w.Body.String(); !strings.Contains(got, `name="slot0" value="yes" style="width:auto" disabled>`) || !strings.Contains(got, "Answered by an add-on.") {
		t.Errorf("realtime voice's: %s", got)
	}
	w = httptest.NewRecorder()
	wakeCallSection(w, "tok")
	if got := w.Body.String(); !strings.Contains(got, `name="call0" disabled>`) || strings.Contains(got, `name="call1" disabled>`) || !strings.Contains(got, "Answered by an add-on.") {
		t.Errorf("the wake call's: %s", got)
	}
	if err := config.Set().Wake(1).Realtime(true); err != nil {
		t.Fatal(err)
	}
	if got := card("chat"); strings.Count(got, " disabled") != 1 || !strings.Contains(got, "Answered by realtime voice.") {
		t.Errorf("with realtime voice on the other: %s", got)
	}
	if save("chat", "slot0", "slot1") == "" || answers() != "chat," {
		t.Errorf("took realtime voice's: %s", answers())
	}
	if p := save("chat"); p != "" || answers() != "," {
		t.Errorf("given back: %s, %s", answers(), p)
	}
	// A word it listens for itself is not its to answer; another add-on may.
	if err := config.Set().Wake(0).Choice("addon_chat_hey", "chat"); err != nil {
		t.Fatal(err)
	}
	if got := card("chat"); strings.Count(got, " disabled") != 2 || !strings.Contains(got, "This add-on listens for this word itself.") {
		t.Errorf("its own word: %s", got)
	}
	if save("chat", "slot0") != "This add-on listens for this word itself." || answers() != "," {
		t.Errorf("took its own word: %s", answers())
	}
	if p := save("second", "slot0"); p != "" || answers() != "second," {
		t.Errorf("another's word: %s, %s", answers(), p)
	}
}
