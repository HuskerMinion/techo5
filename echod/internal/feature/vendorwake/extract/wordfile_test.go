package extract

import (
	"archive/tar"
	"bytes"
	"path/filepath"
	"slices"
	"testing"
)

// A word file (vendorwake.WriteWordFile's layout: system/build.prop naming the board, then the words'
// keyword folders) is read as a backup, holds no engine, and gives its words alone.
func TestWordFileLayout(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name, data string) {
		typ := byte(tar.TypeReg)
		if data == "" {
			typ = tar.TypeDir
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: typ, Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if data != "" {
			tw.Write([]byte(data))
		}
	}
	add("system/", "")
	add("system/build.prop", "# TECHO5 word file\nro.product.device=athena\nro.build.display.id=B1\n")
	for _, d := range []string{"system/local/", "system/local/models/", "system/local/models/keyword/", "system/local/models/keyword/en-US/", "system/local/models/keyword/en-US/COMPUTER/"} {
		add(d, "")
	}
	add("system/local/models/keyword/en-US/COMPUTER/pryon.manifest", "computer")
	tw.Close()

	fsys, info, err := OpenSystemWords(bytes.NewReader(buf.Bytes()), int64(buf.Len()), DefaultLimits(), nil, []string{"COMPUTER"})
	if err != nil {
		t.Fatalf("OpenSystemWords: %v", err)
	}
	if info.Kind != SourceTWRPTar || info.Device != "athena" {
		t.Fatalf("info %+v", info)
	}
	if HoldsEngine(fsys) {
		t.Fatal("a word file holds an engine")
	}
	if HoldsEngine(makeValidStageMemFS()) != true {
		t.Fatal("a system with Pryon holds no engine")
	}
	if wordsOnly, err := CheckBoardWords(info, "biscuit"); err != nil || !wordsOnly {
		t.Fatalf("another model: %v %v", wordsOnly, err)
	}
	if wordsOnly, err := CheckBoardWords(info, "athena"); err != nil || wordsOnly {
		t.Fatalf("this model: %v %v", wordsOnly, err)
	}
	staged, err := StageWordsOnly(fsys, filepath.Join(t.TempDir(), "s"), nil, []string{"COMPUTER"}, DefaultStageLimits())
	if err != nil || !slices.Equal(staged.Words, []string{"COMPUTER"}) || staged.Libs != 0 {
		t.Fatalf("StageWordsOnly %+v %v", staged, err)
	}
	if _, err := Stage(fsys, filepath.Join(t.TempDir(), "f"), nil, DefaultStageLimits()); err == nil {
		t.Fatal("a word file gave an engine")
	}
}
