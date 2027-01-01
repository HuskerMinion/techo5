package diag

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The slideshow's sources and hidden photos are paths in someone's library: the bundle takes them out
// of the log, and leaves a built-in source with no path alone.
func TestSlideshowPathsAreTakenOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	state := `{"home":{"slideshow":{"source":"media-source://media_source/local/Smith Family",` +
		`"sources":["device:photos"],"exclude":["Grandpa","Trips/*/Lake House","Aunt Ruth*","*/2019"],"hidden":["media-source://media_source/local/Smith Family/Grandma/1.jpg"]}}}`
	if err := os.WriteFile(path, []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	config.Use(path)
	got := Redactor().Text(`home: slideshow item hidden id=media-source://media_source/local/Smith Family/Grandma/1.jpg source=device:photos`)
	if strings.Contains(got, "Smith") || strings.Contains(got, "Grandma") {
		t.Errorf("a library path is still there: %q", got)
	}
	if got := Redactor().Text(`home: slideshow folder left out path=media-source://media_source/local/Grandpa trip=Trips/2019/Lake House other=Aunt Ruth 2024/x.jpg`); strings.Contains(got, "Grandpa") || strings.Contains(got, "Lake House") || strings.Contains(got, "Aunt Ruth") {
		t.Errorf("a folder left out is still there: %q", got)
	}
	if got := Redactor().Text("uptime 2019 s"); !strings.Contains(got, "2019") {
		t.Errorf("a number from a wildcard exclude was taken out of ordinary text: %q", got)
	}
	if !strings.Contains(got, "device:photos") {
		t.Errorf("the built-in source went too: %q", got)
	}
}

// The slideshow leaves a folder out whatever its case, so the bundle takes it out whatever its case: an
// exclude typed "grandma ruth*" still hides "Grandma Ruth 2024" in the log.
func TestAFolderLeftOutIsTakenOutWhateverItsCase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	state := `{"home":{"slideshow":{"sources":["device:photos"],"exclude":["grandma ruth*","UNCLE BOB","old","2026","*.jpg"]}}}`
	if err := os.WriteFile(path, []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	config.Use(path)
	got := Redactor().Text(`home: slideshow folder left out path=Photos/Grandma Ruth 2024/x.jpg other=Uncle Bob/y.jpg`)
	if strings.Contains(strings.ToLower(got), "ruth") || strings.Contains(strings.ToLower(got), "bob") {
		t.Errorf("a folder left out in another case is still there: %q", got)
	}
	if got := Redactor().Text("photos folder scan done"); !strings.Contains(got, "folder") {
		t.Errorf("a short folder left out (old) was taken out of the middle of a word: %q", got)
	}
	if got := Redactor().Text("path=Old/z.jpg"); strings.Contains(got, "Old") {
		t.Errorf("a short folder left out is still there as a whole word: %q", got)
	}
	if got := Redactor().Text("2026-12-10T10:00:00Z photo.jpg"); !strings.Contains(got, "2026-12-10") || !strings.Contains(got, ".jpg") {
		t.Errorf("a number or extension left out was taken out of the log: %q", got)
	}
}
