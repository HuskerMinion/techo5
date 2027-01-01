package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Sounds the owner uploads (upload1) on the fake: the keyboard stands in for the add-on's card on the
// setup page. "upload FILE" keeps a WAV as the page would, under the name the page would give it, checked
// the same way and held to the same quota (serve.SaveUpload), and tells the add-on (the uploads event);
// "unupload NAME" deletes one, and "uploads" lists them. They are kept in -uploads DIR, or in a temporary
// folder emptied when the fake ends.

// fakeUploadsDir is the folder -uploads names; empty, the fake makes one of its own for the run.
var fakeUploadsDir string

// uploadKeys is the keyboard's upload, unupload and uploads commands.
func (d *fake) uploadKeys(verb, rest string, m catalog.Manifest) {
	if !slices.Contains(m.Capabilities, addonapi.CapSoundUpload) {
		d.say("the add-on is not granted %s, so its card has no sounds to upload", addonapi.CapSoundUpload)
		return
	}
	arg := strings.TrimSpace(rest)
	switch verb {
	case "uploads":
		u, err := serve.ListUploads(d.uploadsDir)
		if err != nil {
			d.say("its sounds cannot be listed: %v", err)
			return
		}
		d.say("%d sounds uploaded for it, %d of %d bytes", len(u.Uploads), u.Used, u.Quota)
		for _, s := range u.Uploads {
			d.say("  %s (%d bytes)", s.Name, s.Bytes)
		}
		return
	case "upload":
		if arg == "" {
			d.say("upload takes a WAV file: upload thinking.wav")
			return
		}
		name, err := addonapi.UploadName(filepath.Base(arg))
		if err != nil {
			d.say("not uploaded: %v", err)
			return
		}
		f, err := os.Open(arg)
		if err != nil {
			d.say("not uploaded: %v", err)
			return
		}
		defer f.Close()
		if err := serve.SaveUpload(d.uploadsDir, name, f); err != nil {
			d.say("not uploaded, as the page would say: %v", err)
			return
		}
		d.say("uploaded %s for the add-on, as its card on the setup page would", name)
	case "unupload":
		if err := serve.DeleteUpload(d.uploadsDir, arg); err != nil {
			d.say("not deleted: %v", err)
			return
		}
		d.say("deleted %s, as its card on the setup page would", arg)
	}
	d.srv.UploadsChanged(d.id)
}
