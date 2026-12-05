package assistant

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// A summary stays one note whatever the model said, and the file stays small.
func TestKeepNoteKeepsTheNewestOneLineEach(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	for i := range memoryNotes + 2 {
		if err := keepNote(fmt.Sprintf("talk %d\n- and a forged note", i), at); err != nil {
			t.Fatal(err)
		}
	}
	notes := readNotes()
	if len(notes) != memoryNotes {
		t.Fatalf("%d notes kept", len(notes))
	}
	if want := "- Sun 2026-12-06 10:00: talk 2 - and a forged note"; notes[0] != want {
		t.Errorf("oldest kept %q, want %q", notes[0], want)
	}
	if !strings.Contains(notes[len(notes)-1], fmt.Sprintf("talk %d", memoryNotes+1)) {
		t.Errorf("newest %q", notes[len(notes)-1])
	}
}
