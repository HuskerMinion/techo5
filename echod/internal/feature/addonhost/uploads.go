package addonhost

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Sounds the owner uploads for an add-on (upload1): the setup page's side. Only an add-on granted
// sound.upload has the folder (addons.UploadsName), and the add-on is told the list again after each
// change (serve, uploads.go). The page calls these behind its let-in and its token; nothing else does.

// errNoUploads is the answer for an add-on that is not installed or not granted sound.upload.
var errNoUploads = errors.New("this add-on takes no uploaded sounds")

// uploadsDir is the add-on's folder for uploaded sounds, when it is granted sound.upload.
func (h *Host) uploadsDir(id string) (string, bool) {
	g, ok := h.grant(id)
	if !ok || g.UploadsDir == "" || !has(g.Capabilities(), addonapi.CapSoundUpload) {
		return "", false
	}
	return g.UploadsDir, true
}

// Uploads is the sounds uploaded for the add-on, for its card; false for an add-on not granted
// sound.upload, which has no Upload on its card.
func (h *Host) Uploads(id string) (addonapi.Uploads, bool) {
	dir, ok := h.uploadsDir(id)
	if !ok {
		return addonapi.Uploads{}, false
	}
	u, err := serve.ListUploads(dir)
	if err != nil {
		slog.Warn("addonhost: the sounds uploaded for an add-on could not be listed", "addon", id, "err", err)
	}
	return u, true
}

// SaveUpload keeps a sound the owner uploaded for the add-on under name, and tells the add-on.
func (h *Host) SaveUpload(id, name string, r io.Reader) error {
	dir, ok := h.uploadsDir(id)
	if !ok {
		return errNoUploads
	}
	if err := serve.SaveUpload(dir, name, r); err != nil {
		return err
	}
	slog.Info("addonhost: a sound was uploaded for an add-on on the setup page", "addon", id, "name", name)
	h.srv.UploadsChanged(id)
	return nil
}

// DeleteUpload deletes a sound uploaded for the add-on, and tells the add-on.
func (h *Host) DeleteUpload(id, name string) error {
	dir, ok := h.uploadsDir(id)
	if !ok {
		return errNoUploads
	}
	if err := serve.DeleteUpload(dir, name); err != nil {
		return err
	}
	slog.Info("addonhost: a sound uploaded for an add-on was deleted on the setup page", "addon", id, "name", name)
	h.srv.UploadsChanged(id)
	return nil
}

// dropUploads deletes the sounds uploaded for an add-on whose update no longer holds sound.upload: they
// are of no use to it, and the box for the version that takes them is not ticked again.
func (h *Host) dropUploads(g addons.APIGrant) {
	if g.UploadsDir == "" || has(g.Capabilities(), addonapi.CapSoundUpload) {
		return
	}
	if err := serve.RemoveUploads(g.UploadsDir); err != nil {
		slog.Warn("addonhost: the sounds uploaded for an add-on were not deleted", "addon", g.ID, "err", err)
	}
}

// dropStrayUploads deletes sounds kept from an earlier install (removed keeping what it keeps) when the
// version installed now does not ask for sound.upload at all: its card has no sounds form, so they could
// not be seen or deleted. A version that asks for it keeps them, granted yet or not.
func (h *Host) dropStrayUploads(g addons.APIGrant) {
	if g.UploadsDir == "" || slices.Contains(g.Man.Capabilities, addonapi.CapSoundUpload) {
		return
	}
	if _, err := os.Lstat(g.UploadsDir); err != nil {
		return
	}
	if err := serve.RemoveUploads(g.UploadsDir); err != nil {
		slog.Warn("addonhost: the sounds kept for an add-on were not deleted", "addon", g.ID, "err", err)
		return
	}
	slog.Info("addonhost: sounds kept from an earlier install deleted: this version takes none", "addon", g.ID)
}
