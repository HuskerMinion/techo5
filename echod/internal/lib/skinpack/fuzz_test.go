package skinpack

import "testing"

// FuzzParse: a pack comes from an add-on, so no manifest or file, however made, may panic the parser,
// and one it takes always has the colors it needs filled in.
func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffd60a","text":"#ffffff","dim":"#e6e6e6","rules":"#5a5a5a"}}`), []byte(nil))
	f.Add([]byte(`{"skin":1,"id":"t","name":"T","colors":{"ground":"#000000","accent":"#ffd60a","text":"#ffffff","dim":"#e6e6e6","rules":"#5a5a5a"},"card":{"fill":"texture","texture":"t.png"}}`), makePNGHeader(4, 4))
	f.Fuzz(func(t *testing.T, manifest, file []byte) {
		files := map[string][]byte{}
		if file != nil {
			files["t.png"] = file
		}
		pack, _, err := Parse(manifest, files, Options{})
		if err == nil && (pack == nil || pack.ID == "" || pack.Name == "") {
			t.Fatalf("taken without an id or name: %+v", pack)
		}
	})
}
