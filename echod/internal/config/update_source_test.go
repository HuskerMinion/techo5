package config

import (
	"strings"
	"testing"
)

func TestNormalizeSource(t *testing.T) {
	for in, want := range map[string]string{
		"":                                  "",
		"   ":                               "",
		"http://198.51.100.7/techo5":        "http://198.51.100.7/techo5/",
		"http://198.51.100.7/techo5/":       "http://198.51.100.7/techo5/",
		" https://mirror.example/a/b ":      "https://mirror.example/a/b/",
		"http://198.51.100.7:8080":          "http://198.51.100.7:8080/",
		"HTTP://Mirror.Example/releases":    "http://Mirror.Example/releases/",
		"http://198.51.100.7/my%20releases": "http://198.51.100.7/my%20releases/",
	} {
		got, err := NormalizeSource(in)
		if err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"ftp://198.51.100.7/x/",
		"file:///srv/techo5/",
		"198.51.100.7/techo5/",
		"//198.51.100.7/techo5/",
		"http:///techo5/",
		"http://user:pass@198.51.100.7/techo5/",
		"http://user@198.51.100.7/techo5/",
		"http://198.51.100.7/techo5/?token=1",
		"http://198.51.100.7/techo5/#top",
		"http://198.51.100.7/techo5/?",
		"http://[::1/techo5/",
	} {
		if got, err := NormalizeSource(in); err == nil {
			t.Errorf("%q was accepted as %q", in, got)
		}
	}
}

func TestSourceIsKeptWipedAndNotShared(t *testing.T) {
	file := t.TempDir() + "/state.json"
	st, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Set().Update().Source("http://198.51.100.7/techo5"); err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Update.Source; got != "http://198.51.100.7/techo5/" {
		t.Fatalf("kept %q", got)
	}
	if err := st.Set().Update().Source("ftp://nope/"); err == nil || st.Get().Update.Source != "http://198.51.100.7/techo5/" {
		t.Errorf("a bad address changed the setting: %v, %q", err, st.Get().Update.Source)
	}

	// Kept across a restart of the daemon, by being in the state file.
	again, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if again.Get().Update.Source != "http://198.51.100.7/techo5/" {
		t.Errorf("not kept in the state file: %q", again.Get().Update.Source)
	}

	// A settings file carries none, and a restore leaves the device's own.
	exported, err := Export(st.Get(), "", "v0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(exported), "198.51.100.7") {
		t.Error("the settings file carries the update source")
	}
	other := Defaults()
	other.Update.Source = "http://198.51.100.99/theirs/"
	exported, err = Export(other, "", "v0")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Restored(st.Get(), exported, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Config.Update.Source != "http://198.51.100.7/techo5/" {
		t.Errorf("a restore changed the update source to %q", got.Config.Update.Source)
	}

	// A reset for someone else puts it back to GitHub.
	if err := st.Set().FirstRun().ForSomeoneElse(); err != nil {
		t.Fatal(err)
	}
	if st.Get().Update.Source != "" {
		t.Errorf("a reset left the update source: %q", st.Get().Update.Source)
	}
}
