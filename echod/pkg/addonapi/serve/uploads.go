package serve

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Sounds the owner uploads for an add-on ("upload1"). They are kept in a folder of the add-on's
// (Grant.UploadsDir) that the device makes and alone writes: root's and 0700, each sound root's and
// 0600, beside the add-on's state folder rather than in it, since the add-on can write its state folder
// and the daemon, which runs as root, never writes into a folder the add-on could swap for a link. The
// add-on never reads them itself: it lists them (uploads.list) and plays them (sound.play's upload),
// and the daemon reads each one again, through no link, before it plays it.
//
// Storage is written only when the owner uploads or deletes a sound, never by the add-on and never on a
// timer: at most UploadQuota for each add-on, once.

// uploadsMu makes one upload or deletion at a time, so two at once never both fit under the quota.
var uploadsMu sync.Mutex

// ErrNoUploads is the answer for an add-on that has no folder for uploaded sounds: one served over a
// stream, or a device that gives it none.
var ErrNoUploads = errors.New("this add-on has no folder for uploaded sounds")

// ListUploads is the sounds in dir, by name, and how much of the quota they use: only regular files
// whose names are sound names (addonapi.ValidUploadName). A folder not made yet holds none; a folder
// that is a link, or not a folder, is refused.
func ListUploads(dir string) (addonapi.Uploads, error) {
	out := addonapi.Uploads{Uploads: []addonapi.Upload{}, Quota: addonapi.UploadQuota, Max: addonapi.MaxUploads}
	if dir == "" {
		return out, ErrNoUploads
	}
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return out, nil
	case err != nil:
		return out, err
	case !fi.IsDir():
		return out, fmt.Errorf("%s is not a folder", filepath.Base(dir))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out, err
	}
	for _, e := range entries {
		if addonapi.ValidUploadName(e.Name()) != nil || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out.Uploads = append(out.Uploads, addonapi.Upload{Name: e.Name(), Bytes: info.Size()})
		out.Used += info.Size()
	}
	slices.SortFunc(out.Uploads, func(a, b addonapi.Upload) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// SaveUpload keeps the sound in r under name in dir, replacing one of that name: checked first as a
// pinned sound is (addonapi.ParseWAV), never read past the most a sound may be, and kept only if the
// add-on's sounds then fit addonapi.UploadQuota and addonapi.MaxUploads. It goes in whole, through a
// temporary file synced and renamed over the name, so a power cut leaves the old sound or the new.
func SaveUpload(dir, name string, r io.Reader) error {
	if dir == "" {
		return ErrNoUploads
	}
	if err := addonapi.ValidUploadName(name); err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(r, addonapi.MaxWAV+1))
	if err != nil {
		return err
	}
	if _, err := addonapi.ParseWAV(b); err != nil {
		return err
	}
	uploadsMu.Lock()
	defer uploadsMu.Unlock()
	if err := uploadsDir(dir); err != nil {
		return err
	}
	sweepTemps(dir)
	have, err := ListUploads(dir)
	if err != nil {
		return err
	}
	used, count := int64(len(b)), 1
	for _, u := range have.Uploads {
		if u.Name != name {
			used += u.Bytes
			count++
		}
	}
	if count > addonapi.MaxUploads {
		return fmt.Errorf("it has %d sounds already, the most it may have", addonapi.MaxUploads)
	}
	if used > addonapi.UploadQuota {
		return fmt.Errorf("its sounds would hold %d KB, more than the %d KB it may have; delete one first",
			(used+1023)>>10, addonapi.UploadQuota>>10)
	}
	p := filepath.Join(dir, name)
	tmp := filepath.Join(dir, "."+name+".new")
	_ = os.Remove(tmp)
	// O_EXCL: never through a link or into a file already there.
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(dir)
	return nil
}

// DeleteUpload deletes the sound of that name from dir: the name itself, never what a link points at.
func DeleteUpload(dir, name string) error {
	if dir == "" {
		return ErrNoUploads
	}
	if err := addonapi.ValidUploadName(name); err != nil {
		return err
	}
	uploadsMu.Lock()
	defer uploadsMu.Unlock()
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("there is no sound %s", name)
		}
		return err
	}
	syncDir(dir)
	return nil
}

// RemoveUploads deletes the folder and every sound in it, for an add-on removed or no longer granted
// sound.upload. A folder that is not there is no error.
func RemoveUploads(dir string) error {
	if dir == "" {
		return nil
	}
	uploadsMu.Lock()
	defer uploadsMu.Unlock()
	return os.RemoveAll(dir)
}

// WithUploadsLocked runs f with no upload or deletion under way, for removing an add-on's folder: an
// upload that comes after finds the add-on gone (uploadsDir) and writes nothing.
func WithUploadsLocked(f func() error) error {
	uploadsMu.Lock()
	defer uploadsMu.Unlock()
	return f()
}

// sweepTemps deletes upload files a power cut or a failed rename left half written (".<name>.new"): the
// list skips them and the quota does not count them, so nothing else would.
func sweepTemps(dir string) {
	stale, _ := filepath.Glob(filepath.Join(dir, ".*.new"))
	for _, f := range stale {
		if fi, err := os.Lstat(f); err == nil && fi.Mode().IsRegular() {
			_ = os.Remove(f)
		}
	}
}

// uploadsDir makes the folder, root's and 0700, or checks the one there is a folder and not a link.
func uploadsDir(dir string) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(filepath.Dir(dir)); err != nil {
			return errors.New("the add-on is not installed")
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
		return os.Chmod(dir, 0o700)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", filepath.Base(dir))
	}
	return nil
}

// syncDir makes a rename or a removal in dir last through a power cut, where the system can.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// uploadsList is uploads.list's answer.
func (s *Server) uploadsList(a *addon) (any, error) {
	u, err := ListUploads(a.grant.UploadsDir)
	if errors.Is(err, ErrNoUploads) {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "%v", err)
	}
	if err != nil {
		return nil, err
	}
	return u, nil
}

// UploadsChanged tells the add-on its uploaded sounds as they are now, after the owner uploaded or
// deleted one, when it is granted sound.upload.
func (s *Server) UploadsChanged(id string) {
	s.mu.Lock()
	a := s.addons[id]
	var dir string
	granted := a != nil && a.grant.Has(addonapi.CapSoundUpload)
	if granted {
		dir = a.grant.UploadsDir
	}
	s.mu.Unlock()
	if !granted {
		return
	}
	u, err := ListUploads(dir)
	if err != nil {
		return
	}
	s.Emit(id, addonapi.EventUploads, u)
}

// uploadedWAV is the sound named in sound.play's upload, read again before it plays.
func uploadedWAV(g Grant, name string) (addonapi.WAV, error) {
	if !g.Has(addonapi.CapSoundUpload) {
		return addonapi.WAV{}, addonapi.Errorf(addonapi.CodeDenied, "playing an uploaded sound needs the %s capability", addonapi.CapSoundUpload)
	}
	if g.UploadsDir == "" {
		return addonapi.WAV{}, addonapi.Errorf(addonapi.CodeUnavailable, "%v", ErrNoUploads)
	}
	if err := addonapi.ValidUploadName(name); err != nil {
		return addonapi.WAV{}, bad("%v", err)
	}
	w, err := readWAV(filepath.Join(g.UploadsDir, name))
	if err != nil {
		if _, serr := os.Lstat(filepath.Join(g.UploadsDir, name)); errors.Is(serr, os.ErrNotExist) {
			return addonapi.WAV{}, addonapi.Errorf(addonapi.CodeNotFound, "there is no uploaded sound %q", name)
		}
		return addonapi.WAV{}, bad("%v", err)
	}
	return w, nil
}
