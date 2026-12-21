package serve

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// uploadsGrant is a grant of sound and sound.upload, with its uploads folder in the rig's.
func uploadsGrant(caps ...string) func(dir string) Grant {
	return func(dir string) Grant {
		g := everything(dir)
		g.Caps = caps
		g.UploadsDir = filepath.Join(dir, "uploads")
		return g
	}
}

// stereoWAV is a 16-bit stereo WAVE file, which a sound may not be.
func stereoWAV(rate, frames int) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+4*frames))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(2), uint32(rate), uint32(rate * 4), uint16(4), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(4*frames))
	b.Write(make([]byte, 4*frames))
	return b.Bytes()
}

// uploads.list needs sound.upload, and so does sound.play's upload, whatever else is granted; the uploads
// event goes only to an add-on granted it.
func TestUploadsNeedTheirCapability(t *testing.T) {
	r := newRig(t, uploadsGrant(addonapi.CapSound))
	dir := filepath.Join(r.dir, "uploads")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rain.wav"), wavBytes(16000, 8000), 0o600); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	if _, err := c.Uploads(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("uploads.list: %v", err)
	}
	if err := c.PlayUpload(ctx(t), "rain.wav"); code(err) != addonapi.CodeDenied {
		t.Errorf("sound.play's upload: %v", err)
	}
	r.s.UploadsChanged("meals")
	noEvent(t, c, addonapi.EventUploads, 30*time.Millisecond)
	if len(r.d.sounds) != 0 {
		t.Errorf("played %v", r.d.sounds)
	}
}

// An uploaded sound is kept checked as a pinned sound is, listed by name, told to the add-on when the list
// changes, played by name, and deleted.
func TestAnUploadedSoundIsListedAndPlayed(t *testing.T) {
	r := newRig(t, uploadsGrant(addonapi.CapSound, addonapi.CapSoundUpload))
	r.freeze()
	dir := filepath.Join(r.dir, "uploads")
	c := r.dial()
	got, err := c.Uploads(ctx(t))
	if err != nil || len(got.Uploads) != 0 || got.Quota != addonapi.UploadQuota || got.Max != addonapi.MaxUploads {
		t.Fatalf("before any: %+v %v", got, err)
	}
	if err := SaveUpload(dir, "rain.wav", bytes.NewReader(wavBytes(16000, 8000))); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the folder: %v %v", fi, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "rain.wav")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the sound: %v %v", fi, err)
	}
	r.s.UploadsChanged("meals")
	var ev addonapi.Uploads
	if err := nextEvent(t, c, addonapi.EventUploads).Decode(&ev); err != nil || len(ev.Uploads) != 1 || ev.Uploads[0].Name != "rain.wav" || ev.Used != int64(len(wavBytes(16000, 8000))) {
		t.Fatalf("the event: %+v %v", ev, err)
	}
	if got, err := c.Uploads(ctx(t)); err != nil || len(got.Uploads) != 1 || got.Uploads[0] != ev.Uploads[0] {
		t.Errorf("uploads.list: %+v %v", got, err)
	}
	if err := c.PlayUpload(ctx(t), "rain.wav"); err != nil {
		t.Fatalf("playing it: %v", err)
	}
	r.advance(time.Second)
	for _, name := range []string{"snow.wav", "../rain.wav", "Rain.wav", ".rain.wav", "rain", "/etc/passwd"} {
		if err := c.PlayUpload(ctx(t), name); code(err) != addonapi.CodeNotFound && code(err) != addonapi.CodeBadRequest {
			t.Errorf("%q: %v", name, err)
		}
	}
	// Name and upload at once is neither.
	if err := c.Call(ctx(t), addonapi.OpSoundPlay, addonapi.Sound{Name: "chime", Upload: "rain.wav"}, nil); code(err) != addonapi.CodeBadRequest {
		t.Errorf("two sounds at once: %v", err)
	}
	if got := strings.Join(r.d.sounds, ","); got != "wav:8000" {
		t.Errorf("played %s", got)
	}
	if err := DeleteUpload(dir, "rain.wav"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteUpload(dir, "rain.wav"); err == nil {
		t.Error("deleted it twice")
	}
	if got, _ := c.Uploads(ctx(t)); len(got.Uploads) != 0 || got.Used != 0 {
		t.Errorf("after deleting: %+v", got)
	}
}

// Only a sound that plays is kept, under a name that is a name and never a path, and nothing is left of
// one refused.
func TestAnUploadIsChecked(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "uploads")
	good := wavBytes(16000, 8000)
	for name, body := range map[string][]byte{
		"not a wave":       []byte("ID3 an mp3, say"),
		"stereo":           stereoWAV(16000, 8000),
		"six seconds":      wavBytes(8000, 8000*6),
		"past the most":    append(wavBytes(48000, 48000*5), make([]byte, addonapi.MaxWAV)...),
		"empty":            nil,
		"a header, no pcm": wavBytes(16000, 0),
	} {
		if err := SaveUpload(dir, "rain.wav", bytes.NewReader(body)); err == nil {
			t.Errorf("%s: kept", name)
		}
	}
	for _, name := range []string{"../rain.wav", "a/b.wav", "Rain.wav", ".rain.wav", "-rain.wav", "rain.WAV", "rain.mp3", ".wav", "",
		strings.Repeat("a", addonapi.MaxUploadName) + ".wav", "rain .wav", "rain\x00.wav"} {
		if err := SaveUpload(dir, name, bytes.NewReader(good)); err == nil {
			t.Errorf("name %q: kept", name)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("kept %d files from uploads that were refused", len(entries))
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "rain.wav")); err == nil {
		t.Error("a name became a path")
	}
	// The folder of an add-on that is not installed is not made.
	if err := SaveUpload(filepath.Join(t.TempDir(), "gone", "uploads"), "rain.wav", bytes.NewReader(good)); err == nil {
		t.Error("kept for an add-on that is not there")
	}
}

// The quota and the count hold, a sound replaced counts once, and what does not fit is refused whole.
func TestTheUploadQuotaHolds(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "uploads")
	big := wavBytes(48000, 48000*5) // 480,044 bytes: 8 fit in 4 MB, a 9th does not
	n := addonapi.UploadQuota / len(big)
	for i := range n {
		if err := SaveUpload(dir, "s"+string(rune('a'+i))+".wav", bytes.NewReader(big)); err != nil {
			t.Fatalf("sound %d: %v", i, err)
		}
	}
	if err := SaveUpload(dir, "over.wav", bytes.NewReader(big)); err == nil || !strings.Contains(err.Error(), "KB") {
		t.Errorf("past the quota: %v", err)
	}
	// The same name again replaces it, and fits.
	if err := SaveUpload(dir, "sa.wav", bytes.NewReader(big)); err != nil {
		t.Errorf("replacing one: %v", err)
	}
	u, err := ListUploads(dir)
	if err != nil || len(u.Uploads) != n || u.Used != int64(n*len(big)) {
		t.Errorf("listed %d, %d bytes: %v", len(u.Uploads), u.Used, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != n {
		t.Errorf("%d files, a temporary one left behind?", len(entries))
	}

	// The count, with small sounds.
	dir = filepath.Join(t.TempDir(), "uploads")
	small := wavBytes(8000, 800)
	for i := range addonapi.MaxUploads {
		if err := SaveUpload(dir, "s"+strings.Repeat("x", i)+".wav", bytes.NewReader(small)); err != nil {
			t.Fatalf("sound %d: %v", i, err)
		}
	}
	if err := SaveUpload(dir, "one-more.wav", bytes.NewReader(small)); err == nil {
		t.Error("past the most sounds")
	}
}

// A link is never followed: one in the folder is neither listed nor played, deleting it deletes the link
// and not what it points at, and a folder that is a link is refused.
func TestUploadsFollowNoLink(t *testing.T) {
	r := newRig(t, uploadsGrant(addonapi.CapSound, addonapi.CapSoundUpload))
	dir := filepath.Join(r.dir, "uploads")
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.wav")
	if err := os.WriteFile(elsewhere, wavBytes(16000, 8000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "rain.wav")); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	if got, err := c.Uploads(ctx(t)); err != nil || len(got.Uploads) != 0 {
		t.Errorf("listed a link: %+v %v", got, err)
	}
	if err := c.PlayUpload(ctx(t), "rain.wav"); code(err) != addonapi.CodeBadRequest {
		t.Errorf("played a link: %v", err)
	}
	if err := DeleteUpload(dir, "rain.wav"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(elsewhere); err != nil {
		t.Errorf("deleting the link deleted what it pointed at: %v", err)
	}

	// The folder itself a link: refused for keeping and listing alike.
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.Symlink(other, dir); err != nil {
		t.Fatal(err)
	}
	if err := SaveUpload(dir, "rain.wav", bytes.NewReader(wavBytes(16000, 8000))); err == nil {
		t.Error("kept through a folder that is a link")
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Errorf("wrote %d files through the link", len(entries))
	}
	if _, err := c.Uploads(ctx(t)); err == nil {
		t.Error("listed a folder that is a link")
	}

	// RemoveUploads takes the folder away, and one not there is no error.
	if err := RemoveUploads(dir); err != nil {
		t.Fatal(err)
	}
	if err := RemoveUploads(dir); err != nil {
		t.Errorf("again: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("removing the link removed what it pointed at: %v", err)
	}
}

// An add-on granted sound.upload with no folder for it answers unavailable.
func TestUploadsWithNoFolder(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapSound, addonapi.CapSoundUpload))
	c := r.dial()
	if _, err := c.Uploads(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("uploads.list: %v", err)
	}
	if err := c.PlayUpload(ctx(t), "rain.wav"); code(err) != addonapi.CodeUnavailable {
		t.Errorf("sound.play's upload: %v", err)
	}
	if err := SaveUpload("", "rain.wav", bytes.NewReader(wavBytes(16000, 8000))); err == nil {
		t.Error("kept with no folder")
	}
}

// A half-written upload a power cut left behind is swept at the next upload, and a link with that
// name is left alone.
func TestAStaleUploadIsSwept(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "uploads")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, ".old.wav.new")
	if err := os.WriteFile(stale, make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "keep")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, ".link.wav.new")); err != nil {
		t.Fatal(err)
	}
	if err := SaveUpload(dir, "rain.wav", bytes.NewReader(wavBytes(16000, 8000))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Error("the half-written upload is still there")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("the sweep followed a link: %v", err)
	}
}

// While WithUploadsLocked runs, no upload lands; one after it finds the add-on gone.
func TestNoUploadDuringRemoval(t *testing.T) {
	addon := filepath.Join(t.TempDir(), "meals")
	dir := filepath.Join(addon, "uploads")
	if err := os.MkdirAll(addon, 0o700); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	err := WithUploadsLocked(func() error {
		go func() { done <- SaveUpload(dir, "rain.wav", bytes.NewReader(wavBytes(16000, 8000))) }()
		time.Sleep(50 * time.Millisecond)
		return os.RemoveAll(addon)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Error("an upload landed for a removed add-on")
	}
	if _, err := os.Lstat(addon); err == nil {
		t.Error("the removed add-on's folder came back")
	}
}
