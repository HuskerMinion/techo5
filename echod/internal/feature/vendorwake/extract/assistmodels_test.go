package extract

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type assistFile struct{ name, data string }

type assistSet struct {
	id    string
	files []assistFile
}

func assistSets() []assistSet {
	flat := []assistFile{{"pryon.manifest", "m"}, {"tvm_graph.json", "{}"}, {"tvm_weights.params", strings.Repeat("w", 5000)}}
	return []assistSet{
		{"sound", []assistFile{{"pryon.manifest", "s"}}},
		{"wake:alexa-en-GB", []assistFile{{"pryon.manifest", "a"}, {"nttfusionconfig/ntt_visatt/fusion_model.onnx", "x"}}},
		{"wake:computer-en-GB", flat},
		{"wake:ziggy-en-GB", append(slices.Clone(flat), assistFile{"nttfusionconfig/ntt_visatt/fusion_model.onnx", "deep"})},
		{"wake:echo-de-DE", flat},
	}
}

// assistTar lays sets out as echo-dot-assist saves them, under base; edit may change the list or the files.
func assistTar(t *testing.T, base string, sets []assistSet, edit func(list map[string]any, files *[]assistFile)) []byte {
	t.Helper()
	var arts []any
	var files []assistFile
	for _, s := range sets {
		var fl []any
		for _, f := range s.files {
			fl = append(fl, map[string]any{"name": f.name, "size": len(f.data)})
			files = append(files, assistFile{strings.Replace(s.id, ":", "/", 1) + "/" + f.name, f.data})
		}
		arts = append(arts, map[string]any{"id": s.id, "files": fl})
	}
	list := map[string]any{"hassmic_models": 1, "model": "Echo Dot 3 (donut)", "artifacts": arts}
	if edit != nil {
		edit(list, &files)
	}
	j, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range append([]assistFile{{assistModelsName, string(j)}}, files...) {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: base + f.name, Mode: 0o644, Size: int64(len(f.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assistTarHeaders(t *testing.T, hdrs ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range hdrs {
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Bodies passed over are skipped, not read: a budget smaller than the file is enough to list its words.
func TestAssistModelsSkipsBodies(t *testing.T) {
	sets := []assistSet{{"wake:computer-en-US", []assistFile{{"pryon.manifest", "m"}, {"tvm_weights.params", strings.Repeat("w", 8<<20)}}}}
	b := assistTar(t, "", sets, nil)
	cr := &CountingReaderAt{R: bytes.NewReader(b), Max: 64 << 10}
	fsys, _, ok, err := openAssistModels(cr, int64(len(b)), DefaultLimits(), nil)
	if err != nil || !ok || !slices.Equal(stageFoundWords(fsys, []string{"en-US"}, DefaultStageLimits()).Words(), []string{"COMPUTER"}) {
		t.Fatalf("listing: %v, %v", ok, err)
	}
}

func openAssist(b []byte, words ...string) (FS, SourceInfo, error) {
	return OpenSystemWords(bytes.NewReader(b), int64(len(b)), DefaultLimits(), nil, words)
}

// The words of an echo-dot-assist models file are listed and copied as another Echo's are; Alexa and the
// other models are not, and it never counts as an engine.
func TestAssistModels(t *testing.T) {
	for _, base := range []string{"", "./", "my-models/"} {
		b := assistTar(t, base, assistSets(), nil)
		fsys, info, err := openAssist(b, "ZIGGY")
		if err != nil {
			t.Fatalf("%q: %v", base, err)
		}
		if info.Kind != SourceAssistModels || info.Device != "donut" || HoldsEngine(fsys) {
			t.Fatalf("%q: info %+v", base, info)
		}
		for _, board := range []string{"donut", "athena"} { // the Echo that saved it, and another
			if wordsOnly, err := CheckBoardWords(info, board); err != nil || !wordsOnly {
				t.Fatalf("%s: words only %v, %v", board, wordsOnly, err)
			}
			if err := CheckBoard(info, board); !errors.Is(err, ErrWrongBoard) {
				t.Fatalf("%s: a full copy gave %v", board, err)
			}
		}
		// Every word is listed whatever the device's language.
		for _, tc := range []struct{ locales, found []string }{
			{[]string{"en-US"}, []string{"COMPUTER", "ECHO", "ZIGGY"}},
			{[]string{"en-GB", "en-US"}, []string{"COMPUTER", "ECHO", "ZIGGY"}},
			{[]string{"de-DE", "de-AT"}, []string{"COMPUTER", "ECHO", "ZIGGY"}},
		} {
			dst := filepath.Join(t.TempDir(), "s")
			staged, err := StageWordsOnly(fsys, dst, tc.locales, []string{"ZIGGY"}, DefaultStageLimits())
			if err != nil || !slices.Equal(staged.Found.Words(), tc.found) || !slices.Equal(staged.Words, []string{"ZIGGY"}) || staged.ModelFiles != 4 || staged.Libs != 0 {
				t.Fatalf("%q %v: %+v, %v", base, tc.locales, staged, err)
			}
			if deep, _ := filepath.Glob(filepath.Join(dst, "local/models/keyword/en-*/ZIGGY/nttfusionconfig/ntt_visatt/fusion_model.onnx")); len(deep) != 1 {
				t.Fatalf("%q %v: the file two folders down is not there once: %v", base, tc.locales, deep)
			}
		}
	}
}

// A device in US English gets the file's US English where it has one, and else its other English.
func TestAssistModelsEnglish(t *testing.T) {
	set := func(locale string, files ...assistFile) assistSet { return assistSet{"wake:echo-" + locale, files} }
	gb, us, de := assistFile{"pryon.manifest", "GB"}, assistFile{"pryon.manifest", "US"}, assistFile{"pryon.manifest", "DE"}
	for name, tc := range map[string]struct {
		sets []assistSet
		want []string
	}{
		"both":                        {[]assistSet{set("en-GB", gb), set("en-US", us)}, []string{"en-US", "en-GB"}},
		"a US English with no set":    {[]assistSet{set("en-US"), set("de-DE", de), set("en-GB", gb)}, []string{"en-GB", "de-DE"}},
		"another language alone, too": {[]assistSet{set("de-DE", de)}, []string{"de-DE"}},
	} {
		fsys, _, err := openAssist(assistTar(t, "", tc.sets, nil), "ECHO")
		if err != nil {
			t.Fatal(err)
		}
		dst := t.TempDir()
		staged, err := StageWordsOnly(fsys, dst, []string{"en-US"}, []string{"ECHO"}, DefaultStageLimits())
		if err != nil || !slices.Equal(staged.Found["ECHO"], tc.want) {
			t.Fatalf("%s: %+v, %v", name, staged, err)
		}
		if got, _ := filepath.Glob(filepath.Join(dst, "local/models/keyword/*/ECHO")); len(got) != 1 || filepath.Base(filepath.Dir(got[0])) != tc.want[0] {
			t.Errorf("%s: copied %v", name, got)
		}
	}
}

// What the list says must be what the file holds, by safe names.
func TestAssistModelsRefused(t *testing.T) {
	setName := func(list map[string]any, name string) {
		list["artifacts"].([]any)[2].(map[string]any)["files"].([]any)[1].(map[string]any)["name"] = name
	}
	for what, edit := range map[string]func(map[string]any, *[]assistFile){
		"a file missing":        func(_ map[string]any, f *[]assistFile) { *f = (*f)[:len(*f)-1] },
		"another size":          func(_ map[string]any, f *[]assistFile) { (*f)[4].data += "more" },
		"a name that climbs":    func(l map[string]any, _ *[]assistFile) { setName(l, "../../x") },
		"an absolute name":      func(l map[string]any, _ *[]assistFile) { setName(l, "/etc/x") },
		"a name four deep":      func(l map[string]any, _ *[]assistFile) { setName(l, "a/b/c/x") },
		"a file listed twice":   func(l map[string]any, _ *[]assistFile) { setName(l, "pryon.manifest") },
		"a list of another age": func(l map[string]any, _ *[]assistFile) { l["hassmic_models"] = 2 },
	} {
		if _, _, err := openAssist(assistTar(t, "", assistSets(), edit), "COMPUTER"); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", what, err)
		}
	}
	whole := assistTar(t, "", assistSets(), nil)
	if _, _, err := openAssist(whole[:len(whole)/2], "COMPUTER"); !errors.Is(err, ErrFormat) {
		t.Errorf("cut short: %v", err)
	}
	// A header larger than any name needs is refused as over the limit, and not read again as a backup.
	big := assistTarHeaders(t, tar.Header{Typeflag: tar.TypeReg, Name: assistModelsName, PAXRecords: map[string]string{"T5.x": strings.Repeat("x", 200<<10)}})
	if _, _, err := openAssist(big); !errors.Is(err, ErrLimit) {
		t.Errorf("a header of 200 KB: %v", err)
	}
	// Folders without end before the list: not taken for a models file, and left alone after a few.
	var dirs []tar.Header
	for range 5000 {
		dirs = append(dirs, tar.Header{Typeflag: tar.TypeDir, Name: "d/"})
	}
	b := assistTarHeaders(t, dirs...)
	cr := &CountingReaderAt{R: bytes.NewReader(b), Max: 64 << 10}
	if _, _, ok, err := openAssistModels(cr, int64(len(b)), DefaultLimits(), nil); ok || err != nil {
		t.Errorf("folders without end: %v, %v", ok, err)
	}
	// A word whose id is no plain word is not offered.
	fsys, _, err := openAssist(assistTar(t, "", []assistSet{{"wake:../x-en-US", []assistFile{{"pryon.manifest", "m"}}}, {"wake:stop-en-US", []assistFile{{"pryon.manifest", "m"}}}}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if found := stageFoundWords(fsys, []string{"en-US"}, DefaultStageLimits()); len(found) != 0 {
		t.Errorf("offered %v", found)
	}
}
