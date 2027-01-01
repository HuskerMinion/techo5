package vendorwake

import (
	"slices"
	"testing"
)

// The device read keeps to the copy limit the same way as an upload: regional variants of Alexa go, the
// least preferred first, and en-US, the first requested locale and the words stay (#866).
func TestDropVariantsToFit(t *testing.T) {
	f := func(rel string, size int64) plannedFile { return plannedFile{rel: rel, size: size} }
	planned := []plannedFile{
		f("lib/libpryon.so", 30),
		f("system/local/models/keyword/en-US/ALEXA/m.onnx", 20),
		f("system/local/models/keyword/es-ES/ALEXA/m.onnx", 20),
		f("system/local/models/keyword/es-US/ALEXA/m.onnx", 20),
		f("system/local/models/keyword/es-MX/ALEXA/m.onnx", 20),
		f("system/local/models/keyword/es-MX/COMPUTER/m.onnx", 5),
	}
	locales := []string{"en-US", "es-ES", "es-MX", "es-US"}
	requested := []string{"es-ES", "es-US", "es-MX", "en-US"}

	got, gotLocales, dropped, total := dropVariantsToFit(slices.Clone(planned), locales, requested, 115, 100)
	if total != 95 || !slices.Equal(dropped, []string{"es-MX"}) || !slices.Equal(gotLocales, []string{"en-US", "es-ES", "es-US"}) || len(got) != 5 {
		t.Fatalf("one over: total %d dropped %v locales %v files %d", total, dropped, gotLocales, len(got))
	}
	for _, p := range got {
		if p.rel == "system/local/models/keyword/es-MX/ALEXA/m.onnx" {
			t.Fatal("es-MX's Alexa still planned")
		}
	}

	_, gotLocales, dropped, total = dropVariantsToFit(slices.Clone(planned), locales, requested, 115, 75)
	if total != 75 || !slices.Equal(dropped, []string{"es-MX", "es-US"}) || !slices.Equal(gotLocales, []string{"en-US", "es-ES"}) {
		t.Fatalf("two over: total %d dropped %v locales %v", total, dropped, gotLocales)
	}

	// The first requested locale and en-US are never dropped: still over, the caller fails as before.
	_, gotLocales, _, total = dropVariantsToFit(slices.Clone(planned), locales, requested, 115, 10)
	if total != 75 || !slices.Equal(gotLocales, []string{"en-US", "es-ES"}) {
		t.Fatalf("far over: total %d locales %v", total, gotLocales)
	}
	if !slices.Equal(locales, []string{"en-US", "es-ES", "es-MX", "es-US"}) {
		t.Fatalf("the caller's locales were changed: %v", locales)
	}
}
