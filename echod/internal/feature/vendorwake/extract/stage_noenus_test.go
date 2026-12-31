package extract

import (
	"errors"
	"slices"
	"testing"
)

// A UK Echo Dot 4's Fire OS holds Alexa in en-GB alone.
func TestStageWithoutUSEnglish(t *testing.T) {
	newFS := func(locales ...string) *stageMemFS {
		fsys := makeValidStageMemFS()
		delete(fsys.ensureDir("local/models/keyword").children, "en-US")
		for _, l := range locales {
			fsys.addFile("local/models/keyword/"+l+"/ALEXA/pryon.manifest", []byte("alexa "+l))
		}
		return fsys
	}
	for name, c := range map[string]struct{ held, asked, want []string }{
		"en-GB alone":            {[]string{"en-GB"}, nil, []string{"en-GB"}},
		"asked for and held":     {[]string{"de-DE", "en-GB"}, []string{"de-DE"}, []string{"de-DE"}},
		"asked for and not held": {[]string{"de-DE", "en-GB"}, []string{"fr-FR"}, []string{"en-GB"}},
		"no English at all":      {[]string{"it-IT", "de-DE"}, nil, []string{"de-DE"}},
	} {
		dst := t.TempDir()
		staged, err := Stage(newFS(c.held...), dst, c.asked, DefaultStageLimits())
		if err != nil || !slices.Equal(staged.Locales, c.want) {
			t.Errorf("%s: staged %v, %v; want %v", name, staged.Locales, err, c.want)
			continue
		}
		if f := "local/models/keyword/" + c.want[0] + "/ALEXA/pryon.manifest"; !slices.Contains(assertStageTreeCleanModes(t, dst), f) {
			t.Errorf("%s: %s not staged", name, f)
		}
	}
	if _, err := Stage(newFS(), t.TempDir(), nil, DefaultStageLimits()); !errors.Is(err, ErrNotFound) {
		t.Errorf("no Alexa at all: %v, want ErrNotFound", err)
	}
}
