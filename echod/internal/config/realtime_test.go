package config

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRealtimeTravelsWithoutItsSecretsOrItsSlots(t *testing.T) {
	here := Defaults()
	here.Realtime = Realtime{Provider: "openai", Key: "sk-mine", MCPToken: "ha-token", UsedDay: "2026-10-18", UsedSeconds: 600}
	here.Wake.Words = []WakeWord{DefaultWakeWord()}

	from := Defaults()
	from.Realtime = Realtime{Provider: "openai", Key: "sk-theirs", MCPToken: "their-token", DailyMinutes: 45}
	from.Wake.Words = []WakeWord{DefaultWakeWord()}
	from.Wake.Words[0].Realtime = true
	file, err := Export(from, "", "v0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), "sk-theirs") || strings.Contains(string(file), "their-token") {
		t.Fatal("a key or a token left the device in the file")
	}
	r, err := Restored(here, file, "")
	if err != nil {
		t.Fatal(err)
	}
	got := r.Config.Realtime
	if got.Key != "sk-mine" || got.MCPToken != "ha-token" || got.DailyMinutes != 45 || got.UsedSeconds != 600 {
		t.Errorf("%+v", got)
	}
	if r.Config.Wake.Words[0].Realtime {
		t.Error("a file sent a slot's voice to a company")
	}

	// Another provider in the file: this device's key is not sent there.
	from.Realtime.Provider = "gemini"
	file, _ = Export(from, "", "v0")
	r, _ = Restored(here, file, "")
	if r.Config.Realtime.Key != "" || !strings.Contains(strings.Join(r.Reenter, " "), "realtime") {
		t.Errorf("key %q, reenter %v", r.Config.Realtime.Key, r.Reenter)
	}
	if len(r.Servers) == 0 {
		t.Error("the provider's change was not shown")
	}
}

func TestRealtimeWriter(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	w := st.Set().Realtime()
	_ = w.Set("openai", "", "", "", 20)
	_ = w.SetKey("sk-1")
	_ = w.Set("openai", "", "gpt-realtime", "marin", 9999)
	if r := st.Get().Realtime; r.Key != "sk-1" || r.Daily() != MaxDailyMinutes || !r.Ready() {
		t.Fatalf("%+v", r)
	}
	_ = w.Set("xai", "", "", "", 0)
	if r := st.Get().Realtime; r.Key != "" || r.Ready() || r.Daily() != DefaultDailyMinutes {
		t.Fatalf("another provider kept the key: %+v", r)
	}

	day := time.Date(2026, 10, 18, 9, 0, 0, 0, time.Local)
	_ = w.Used(90, day)
	_ = w.Used(30, day.Add(time.Hour))
	if left := st.Get().Realtime.SecondsLeft(day); left != DefaultDailyMinutes*60-120 {
		t.Fatalf("%d left", left)
	}
	_ = w.Used(10, day.Add(24*time.Hour))
	if r := st.Get().Realtime; r.UsedSeconds != 10 || r.SecondsLeft(day.Add(24*time.Hour)) != DefaultDailyMinutes*60-10 {
		t.Fatalf("a new day did not start over: %+v", r)
	}

	// A slot with no wake word is not made by choosing it.
	n := len(st.Get().Wake.Words)
	if err := st.Set().Wake(n + 1).Realtime(true); err == nil || len(st.Get().Wake.Words) != n {
		t.Fatalf("an empty slot was made: %v, %d words", err, len(st.Get().Wake.Words))
	}
	if err := st.Set().Wake(1).Threshold(0.5); err != nil { // a second slot, with no word yet
		t.Fatal(err)
	}
	if err := st.Set().Wake(1).Realtime(true); err == nil {
		t.Fatal("a slot with no word was chosen")
	}
	if err := st.Set().Wake(1).ID("hey_jarvis"); err != nil {
		t.Fatal(err)
	}
	if err := st.Set().Wake(1).Realtime(true); err != nil {
		t.Fatal(err)
	}
	if ws := st.Get().Wake.Words; len(ws) != 2 || !ws[1].Realtime || ws[0].Realtime {
		t.Fatalf("%+v", ws)
	}
}

// A file that moves realtime voice to another provider or relay leaves every slot off it; one that keeps
// them leaves the device's choice as it was.
func TestARestoreThatMovesRealtimeChoosesNoSlot(t *testing.T) {
	here := Defaults()
	here.Realtime = Realtime{Provider: "openai", Key: "sk-mine"}
	here.Wake.Words = []WakeWord{DefaultWakeWord()}
	here.Wake.Words[0].Realtime = true

	from := Defaults()
	from.Realtime = Realtime{Provider: "openai"}
	from.Wake.Words = []WakeWord{DefaultWakeWord()}
	file, _ := Export(from, "", "v0")
	r, _ := Restored(here, file, "")
	if !r.Config.Wake.Words[0].Realtime {
		t.Fatal("the same provider: the device's choice was lost")
	}
	from.Realtime.Endpoint = "wss://elsewhere.example/rt"
	file, _ = Export(from, "", "v0")
	r, _ = Restored(here, file, "")
	if r.Config.Wake.Words[0].Realtime {
		t.Fatal("a file sent the slot's voice to its own relay")
	}
}

// A file from before realtime voice leaves the device's realtime voice as it was: provider, key and slots.
func TestARestoreFromBeforeRealtimeKeepsIt(t *testing.T) {
	here := Defaults()
	here.Realtime = Realtime{Provider: "gemini", Key: "g-mine", Endpoint: "wss://relay.example/rt"}
	here.Wake.Words = []WakeWord{DefaultWakeWord()}
	here.Wake.Words[0].Realtime = true

	from := Defaults()
	from.Wake.Words = []WakeWord{DefaultWakeWord()}
	file, _ := Export(from, "", "v0")
	var f map[string]json.RawMessage
	_ = json.Unmarshal(file, &f)
	var settings map[string]json.RawMessage
	_ = json.Unmarshal(f["settings"], &settings)
	delete(settings, "realtime")
	f["settings"], _ = json.Marshal(settings)
	old, _ := json.Marshal(f)

	r, err := Restored(here, old, "")
	if err != nil {
		t.Fatal(err)
	}
	if rt := r.Config.Realtime; rt.Provider != "gemini" || rt.Key != "g-mine" || rt.Endpoint != here.Realtime.Endpoint {
		t.Fatalf("%+v", rt)
	}
	if !r.Config.Wake.Words[0].Realtime || slices.Contains(r.Reenter, "realtime voice's key") {
		t.Fatalf("slot %v, re-enter %v", r.Config.Wake.Words[0].Realtime, r.Reenter)
	}
}

func TestHouseTools(t *testing.T) {
	got, err := ParseHouseTools(" script__movie_night \r\n\nscript__volume\nscript__movie_night\nmy-server__lights.on\n")
	if err != nil || !slices.Equal(got, []string{"script__movie_night", "script__volume", "my-server__lights.on"}) {
		t.Fatalf("%v, %v", got, err)
	}
	if got, err := ParseHouseTools(" \n"); err != nil || got != nil {
		t.Fatalf("an empty field: %v, %v", got, err)
	}
	many := make([]string, MaxHouseTools+1)
	for i := range many {
		many[i] = "script__scene_" + strings.Repeat("i", i+1)
	}
	for name, text := range map[string]string{
		"two names on a line":   "script__movie_night script__volume",
		"a comma":               "script__movie_night,script__volume",
		"markup":                "<b>script__movie_night</b>",
		"a letter not in ASCII": "script__filmé",
		"a name too long":       strings.Repeat("a", MaxHouseToolName+1),
		"too many":              strings.Join(many, "\n"),
	} {
		if got, err := ParseHouseTools(text); err == nil {
			t.Errorf("%s was taken: %v", name, got)
		}
	}
	if _, err := ParseHouseTools(strings.Join(many[:MaxHouseTools], "\n") + "\n" + strings.Repeat("a", MaxHouseToolName)); err == nil {
		t.Error("one more than the most was taken")
	}
	if got, err := ParseHouseTools(strings.Join(many[:MaxHouseTools], "\n")); err != nil || len(got) != MaxHouseTools {
		t.Errorf("the most there can be: %d, %v", len(got), err)
	}
	// A name written twice is not one more, at the most there can be either.
	if got, err := ParseHouseTools(strings.Join(append(many[:MaxHouseTools:MaxHouseTools], many[0]), "\n")); err != nil || len(got) != MaxHouseTools {
		t.Errorf("the most there can be and one of them again: %d, %v", len(got), err)
	}

	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	w := st.Set().Realtime()
	if err := w.SetHouseTools([]string{"script__movie_night", "", "script__movie_night"}); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string][]string{
		"a name with spaces":           {"not a name"},
		"a name with a line's end":     {"script__volume\nscript__open_door"},
		"more than the most there are": many,
	} {
		if err := w.SetHouseTools(bad); err == nil {
			t.Errorf("%s was kept: %v", name, st.Get().Realtime.HouseTools)
		}
	}
	// The form's other fields leave the list alone.
	_ = w.Set("openai", "", "", "", 20)
	if got := st.Get().Realtime.HouseTools; !slices.Equal(got, []string{"script__movie_night"}) {
		t.Fatalf("%v", got)
	}
	if err := w.SetHouseTools(nil); err != nil || st.Get().Realtime.HouseTools != nil {
		t.Fatalf("cleared: %v, %v", st.Get().Realtime.HouseTools, err)
	}
}

// House tools loosen a turn's lockout for the tools of this device's Home Assistant: a file neither
// carries them nor changes them.
func TestHouseToolsStayOnTheDevice(t *testing.T) {
	here := Defaults()
	here.Realtime = Realtime{Provider: "openai", Key: "sk-mine", HouseTools: []string{"script__movie_night"}}
	from := Defaults()
	from.Realtime = Realtime{Provider: "openai", HouseTools: []string{"script__open_door"}}
	file, err := Export(from, "", "v0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), "script__open_door") {
		t.Fatal("the house tools left the device in the file")
	}
	// A file written by hand that names some: not taken either.
	var whole map[string]json.RawMessage
	if err := json.Unmarshal(file, &whole); err != nil {
		t.Fatal(err)
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(whole["settings"], &settings); err != nil {
		t.Fatal(err)
	}
	settings["realtime"] = json.RawMessage(`{"provider":"openai","house_tools":["script__open_door"]}`)
	whole["settings"], _ = json.Marshal(settings)
	file, _ = json.Marshal(whole)
	for name, cur := range map[string]Config{"a device with some": here, "a device with none": Defaults()} {
		r, err := Restored(cur, file, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Config.Realtime.HouseTools; !slices.Equal(got, cur.Realtime.HouseTools) {
			t.Errorf("%s: a file made its house tools %v", name, got)
		}
		if slices.Contains(r.Changed, "realtime") && name == "a device with some" {
			t.Errorf("%s: shown as changed: %v", name, r.Changed)
		}
	}
}
