package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func fakeWAV(rate, samples int) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+2*samples))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(2*samples))
	b.Write(make([]byte, 2*samples))
	return b.Bytes()
}

// The keyboard's upload keeps a sound as the setup page would, the add-on is told and can list and play
// it, and unupload deletes it; a file the page would refuse is refused here too.
func TestTheFakeTakesUploads(t *testing.T) {
	c, keys, out, done := fakeWith(t, `"sound","sound.upload"`, "dot")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	src := t.TempDir()
	good := filepath.Join(src, "Thinking Hmm.wav")
	if err := os.WriteFile(good, fakeWAV(16000, 8000), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(src, "stereo.wav")
	if err := os.WriteFile(bad, []byte("not a wave"), 0o644); err != nil {
		t.Fatal(err)
	}
	uploads := func() addonapi.Uploads {
		t.Helper()
		for {
			select {
			case e := <-c.Events():
				if e.Event != addonapi.EventUploads {
					continue
				}
				var u addonapi.Uploads
				if err := e.Decode(&u); err != nil {
					t.Fatal(err)
				}
				return u
			case <-ctx.Done():
				t.Fatal("no uploads event")
			}
		}
	}
	_, _ = io.WriteString(keys, "upload "+bad+"\n")
	waitFor(t, out, "not uploaded, as the page would say")
	_, _ = io.WriteString(keys, "upload "+good+"\n")
	if u := uploads(); len(u.Uploads) != 1 || u.Uploads[0].Name != "thinking-hmm.wav" {
		t.Fatalf("after upload: %+v", u)
	}
	if got, err := c.Uploads(ctx); err != nil || len(got.Uploads) != 1 {
		t.Errorf("uploads.list: %+v %v", got, err)
	}
	if err := c.PlayUpload(ctx, "thinking-hmm.wav"); err != nil {
		t.Errorf("playing it: %v", err)
	}
	waitFor(t, out, "plays its own sound: 500ms at 16000 Hz")
	_, _ = io.WriteString(keys, "unupload thinking-hmm.wav\n")
	if u := uploads(); len(u.Uploads) != 0 {
		t.Errorf("after unupload: %+v", u)
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Without sound.upload, the keyboard's upload says so and the add-on's uploads.list is refused.
func TestTheFakeUploadsNeedTheCapability(t *testing.T) {
	c, keys, out, done := fakeWith(t, `"sound"`, "show")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = io.WriteString(keys, "upload x.wav\n")
	waitFor(t, out, "is not granted sound.upload")
	if _, err := c.Uploads(ctx); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Errorf("uploads.list: %v", err)
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
