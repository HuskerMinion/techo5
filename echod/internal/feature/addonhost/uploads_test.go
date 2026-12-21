package addonhost

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func monoWAV(rate, samples int) []byte {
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

// grantUploads gives the rig's add-on sound and sound.upload, agreed, with its folder.
func (r *hostRig) grantUploads() string {
	man := mealsManifest()
	man.Capabilities = append(man.Capabilities, addonapi.CapSound, addonapi.CapSoundUpload)
	dir := filepath.Join(r.root, "meals", "uploads")
	r.mu.Lock()
	r.g.Man = man
	r.g.Agreed = catalog.Asks{Capabilities: man.Capabilities}
	r.g.UploadsDir = dir
	r.mu.Unlock()
	return dir
}

// Only an add-on granted sound.upload takes uploads; one that is is told its list after each change.
func TestUploadsOnlyForAnAddonGrantedThem(t *testing.T) {
	r := newHostRig(t)
	r.g.UploadsDir = filepath.Join(r.root, "meals", "uploads")
	if _, ok := r.h.Uploads("meals"); ok {
		t.Error("an add-on without sound.upload has uploads on its card")
	}
	if err := r.h.SaveUpload("meals", "rain.wav", bytes.NewReader(monoWAV(16000, 1600))); err == nil {
		t.Error("kept a sound for an add-on without sound.upload")
	}
	// Declared but not agreed to: not granted.
	man := mealsManifest()
	man.Capabilities = append(man.Capabilities, addonapi.CapSound, addonapi.CapSoundUpload)
	r.g.Man = man
	if err := r.h.SaveUpload("meals", "rain.wav", bytes.NewReader(monoWAV(16000, 1600))); err == nil {
		t.Error("kept a sound for an add-on whose box did not cover sound.upload")
	}
	if _, err := os.Stat(r.g.UploadsDir); err == nil {
		t.Error("the folder was made")
	}

	dir := r.grantUploads()
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := r.h.SaveUpload("meals", "rain.wav", bytes.NewReader(monoWAV(16000, 1600))); err != nil {
		t.Fatal(err)
	}
	waitUploads := func(n int) {
		t.Helper()
		for {
			select {
			case ev := <-c.Events():
				if ev.Event != addonapi.EventUploads {
					continue
				}
				var u addonapi.Uploads
				if err := ev.Decode(&u); err != nil || len(u.Uploads) != n {
					t.Fatalf("the event: %+v %v", u, err)
				}
				return
			case <-ctx.Done():
				t.Fatal("no uploads event")
			}
		}
	}
	waitUploads(1)
	if u, ok := r.h.Uploads("meals"); !ok || len(u.Uploads) != 1 || u.Uploads[0].Name != "rain.wav" {
		t.Errorf("the card's list: %+v %v", u, ok)
	}
	if got, err := c.Uploads(ctx); err != nil || len(got.Uploads) != 1 {
		t.Errorf("uploads.list: %+v %v", got, err)
	}
	if err := r.h.DeleteUpload("meals", "rain.wav"); err != nil {
		t.Fatal(err)
	}
	waitUploads(0)
	if err := r.h.DeleteUpload("meals", "../settings.json"); err == nil {
		t.Error("deleted a path")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the folder: %v", err)
	}
}

// An update that keeps sound.upload keeps the sounds; one that drops it deletes them.
func TestAnUpdateWithoutSoundUploadDeletesTheSounds(t *testing.T) {
	r := newHostRig(t)
	dir := r.grantUploads()
	if err := r.h.SaveUpload("meals", "rain.wav", bytes.NewReader(monoWAV(16000, 1600))); err != nil {
		t.Fatal(err)
	}
	r.h.Updated(r.g)
	if _, err := os.Stat(filepath.Join(dir, "rain.wav")); err != nil {
		t.Fatalf("an update that keeps sound.upload deleted the sounds: %v", err)
	}
	g := r.g
	g.Man = mealsManifest()
	g.Agreed = catalog.Asks{Capabilities: g.Man.Capabilities}
	r.h.Updated(g)
	if _, err := os.Stat(dir); err == nil {
		t.Error("an update without sound.upload kept the sounds")
	}
	if _, err := os.Stat(filepath.Join(r.root, "meals", "bin")); err != nil {
		t.Errorf("more than the sounds went: %v", err)
	}
}

// Sounds kept from an earlier install go when the version started does not ask for sound.upload, and
// stay when it asks for it, even before the box is ticked.
func TestKeptUploadsGoWithAVersionThatTakesNone(t *testing.T) {
	r := newHostRig(t)
	dir := filepath.Join(r.root, "meals", "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(dir, "rain.wav")
	if err := os.WriteFile(kept, monoWAV(16000, 1600), 0o600); err != nil {
		t.Fatal(err)
	}
	g := r.g
	g.UploadsDir = dir
	g.Man = mealsManifest()
	g.Man.Capabilities = append(g.Man.Capabilities, addonapi.CapSound, addonapi.CapSoundUpload)
	if _, err := r.h.Open(g); err != nil {
		t.Fatal(err)
	}
	r.h.Close("meals")
	if _, err := os.Stat(kept); err != nil {
		t.Error("a version that asks for sound.upload lost the kept sounds")
	}
	g.Man = mealsManifest()
	if _, err := r.h.Open(g); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Error("a version that takes no sounds kept them where nothing shows them")
	}
}
