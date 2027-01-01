package addonapi

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

// Sounds the owner uploads for an add-on ("upload1"): an add-on with the sound.upload capability gets
// Upload and Delete for WAV files on its card on the setup page. The device keeps them for it, under a
// quota of its own, through its updates; they go when it is removed. The add-on lists them
// (uploads.list, and the uploads event when the owner changes them) and plays one by name
// (sound.play's upload). Nothing is converted: a sound is checked as one of its own pinned files is
// (ParseWAV), mono 16-bit PCM, at most MaxWAV bytes and MaxWAVLength long.

// LevelUpload1 is the catalog requires level for sounds the owner uploads (sound.upload).
const LevelUpload1 = "upload1"

// CapSoundUpload lets the owner upload sounds for the add-on on its card, and the add-on list and play
// them. An ordinary line on the consent screen; it needs CapSound, as playing them is sound.play.
const CapSoundUpload = "sound.upload"

// OpUploadsList is uploads.list's op: the sounds uploaded for the add-on, with how much of its quota
// they use.
const OpUploadsList = "uploads.list"

// EventUploads (sound.upload) is the list again, all of it, after the owner uploaded or deleted a sound.
const EventUploads = "uploads"

// Limits on the sounds uploaded for one add-on. Each one is also held to MaxWAV and MaxWAVLength.
const (
	// UploadQuota is the most bytes the sounds uploaded for one add-on may hold in all.
	UploadQuota = 4 << 20
	// MaxUploads is the most sounds one add-on may have uploaded for it.
	MaxUploads = 32
	// MaxUploadName is the longest an uploaded sound's name may be, ".wav" included.
	MaxUploadName = 48
)

// Upload is one sound uploaded for the add-on: its name, which sound.play's upload takes, and its size.
type Upload struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// Uploads is uploads.list's answer and the uploads event: every sound uploaded for the add-on, by name,
// how many bytes they hold in all, and the most they may.
type Uploads struct {
	Uploads []Upload `json:"uploads"`
	Used    int64    `json:"used"`
	Quota   int64    `json:"quota"`
	Max     int      `json:"max"`
}

// ValidUploadName checks an uploaded sound's name: lowercase letters, digits, '-' and '_', starting
// with a letter or a digit, ending in ".wav", at most MaxUploadName long. So it is always a file's name
// and never a path, a hidden file or a name that differs only in case.
func ValidUploadName(name string) error {
	stem, ok := strings.CutSuffix(name, ".wav")
	switch {
	case !ok || stem == "":
		return fmt.Errorf("%q is not a sound's name: it ends in .wav", name)
	case len(name) > MaxUploadName:
		return fmt.Errorf("%q is longer than %d characters", name, MaxUploadName)
	}
	for i, r := range stem {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case (r == '-' || r == '_') && i > 0:
		default:
			return fmt.Errorf("%q is not a sound's name: lowercase letters, digits, - and _ only", name)
		}
	}
	return nil
}

// UploadName is the name a file uploaded under filename is kept as: its last part, in lowercase, with
// anything but letters, digits, '-' and '_' made '-', cut to MaxUploadName, ending in ".wav". What the
// browser says the file is called is never a path here.
func UploadName(filename string) (string, error) {
	base := strings.ToLower(path.Base(strings.ReplaceAll(filename, `\`, "/")))
	stem, ok := strings.CutSuffix(base, ".wav")
	if !ok {
		return "", errors.New("the file's name does not end in .wav")
	}
	var b strings.Builder
	for _, r := range stem {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	stem = strings.Trim(b.String(), "-_")
	if len(stem) > MaxUploadName-len(".wav") {
		stem = strings.TrimRight(stem[:MaxUploadName-len(".wav")], "-_")
	}
	if stem == "" {
		return "", errors.New("the file's name has no letters or digits")
	}
	name := stem + ".wav"
	return name, ValidUploadName(name)
}

// Uploads lists the sounds uploaded for the add-on, with the sound.upload capability (upload1). The
// uploads event says the list again each time the owner changes it; it arrives on Events (Event.Decode).
func (c *Client) Uploads(ctx context.Context) (Uploads, error) {
	var u Uploads
	err := c.Call(ctx, OpUploadsList, None{}, &u)
	return u, err
}

// PlayUpload plays a sound the owner uploaded for the add-on, by its name in Uploads (sound.upload).
func (c *Client) PlayUpload(ctx context.Context, name string) error {
	return c.Call(ctx, OpSoundPlay, Sound{Upload: name}, nil)
}
