package config

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// A slot is answered by one of a wake call, realtime voice and an add-on, whichever is written second.
func TestAnAddonAnswersASlotAlone(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	w := func(slot int) WakeWriter { return st.Set().Wake(slot) }
	if err := w(0).Talk("chat"); err != nil {
		t.Fatal(err)
	}
	if w(0).Realtime(true) == nil || w(0).CallContact("Mom") == nil {
		t.Error("an add-on's slot was given to something else too")
	}
	if got := st.Get().Wake.Slot(0); got.Talk != "chat" || got.Realtime || got.CallContact != "" {
		t.Errorf("the slot is %+v", got)
	}
	if err := w(0).Talk(""); err != nil {
		t.Fatal(err)
	}
	for _, other := range []func() error{func() error { return w(0).Realtime(true) }, func() error { return w(0).CallContact("Mom") }} {
		if err := other(); err != nil {
			t.Fatal(err)
		}
		if w(0).Talk("chat") == nil || st.Get().Wake.Slot(0).Talk != "" {
			t.Error("an add-on took a slot chosen for something else")
		}
		_, _ = w(0).Realtime(false), w(0).CallContact("")
	}
	if w(1).Talk("chat") == nil || w(-1).Talk("chat") == nil {
		t.Error("an add-on was given a slot with no wake word")
	}
}

func TestARemovedAddonAnswersNothing(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(c *Config) {
		c.Wake.Words = []WakeWord{{ID: "a", Talk: "chat"}, {ID: "b", Talk: "other"}}
	})
	if err := st.Set().ForgetTalk("chat"); err != nil {
		t.Fatal(err)
	}
	if w := st.Get().Wake.Words; w[0].Talk != "" || w[1].Talk != "other" || w[0].ID != "a" {
		t.Errorf("after the removal: %+v", w)
	}
}

// Which add-on hears a slot is never a settings file's to say, nor to take away.
func TestARestoreKeepsWhoAnswers(t *testing.T) {
	here, from := Defaults(), Defaults()
	here.Wake.Words = []WakeWord{{ID: "a", Talk: "chat"}, {ID: "b"}}
	from.Wake.Words = []WakeWord{{ID: "a"}, {ID: "b", Talk: "theirs"}, {ID: "c", Talk: "theirs"}}
	settings, err := json.Marshal(from)
	if err != nil {
		t.Fatal(err)
	}
	file, err := json.Marshal(File{Format: FileFormat, Version: FileVersion, Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Restored(here, file, "")
	if err != nil {
		t.Fatal(err)
	}
	if w := r.Config.Wake.Words; w[0].Talk != "chat" || w[1].Talk != "" || w[2].Talk != "" {
		t.Errorf("restored: %+v", w)
	}
}

// No add-on answers a wake word that an add-on listens for, whichever is chosen second.
func TestNoAddonAnswersAnAddonsWord(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	w := st.Set().Wake(0)
	if err := w.Choice("word", "chat"); err != nil {
		t.Fatal(err)
	}
	if w.Talk("chat") == nil || st.Get().Wake.Slot(0).Talk != "" {
		t.Error("it answers its own word")
	}
	if w.Talk("other") == nil || st.Get().Wake.Slot(0).Talk != "" {
		t.Error("another add-on answers it")
	}
	if err := w.Choice("ours", ""); err != nil {
		t.Fatal(err)
	}
	if err := w.Talk("other"); err != nil {
		t.Fatal(err)
	}
	if err := w.Choice("theirs", "chat"); err != nil || st.Get().Wake.Slot(0).Talk != "" {
		t.Errorf("still answered by %q, %v", st.Get().Wake.Slot(0).Talk, err)
	}
}
