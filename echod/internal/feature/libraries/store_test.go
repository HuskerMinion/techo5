package libraries

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type recordingConnector struct {
	inner Connector
	mu    sync.Mutex
	last  Library
}

func (r *recordingConnector) Connect(ctx context.Context, lib Library) (Share, error) {
	r.mu.Lock()
	r.last = lib
	r.mu.Unlock()
	return r.inner.Connect(ctx, lib)
}

func (r *recordingConnector) lastLib() Library {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

func newTestManager(t *testing.T, conn Connector, opts ...func(*Options)) *Manager {
	t.Helper()
	dir := t.TempDir()
	o := Options{
		ConfigPath: filepath.Join(dir, "libraries.json"),
		CacheDir:   filepath.Join(dir, "cache"),
		ViewsDir:   filepath.Join(dir, "views"),
		Connector:  conn,
		FreeSpace:  func(string) (int64, error) { return 10 << 30, nil },
	}
	if os.Geteuid() != 0 {
		o.Chown = func(string, int, int) error { return nil }
	}
	for _, fn := range opts {
		fn(&o)
	}
	m, err := New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func TestAddEditRemoveAndReload(t *testing.T) {
	shareDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(shareDir, "roms", "snes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "roms", "snes", "zelda.sfc"), []byte("hyrule"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := &recordingConnector{inner: NewDirConnector(shareDir)}
	cfgPath := filepath.Join(t.TempDir(), "misc", "libraries.json")
	cacheDir := filepath.Join(t.TempDir(), "cache")

	var events []addonapi.LibraryStatus
	m, err := New(Options{
		ConfigPath: cfgPath,
		CacheDir:   cacheDir,
		Connector:  rec,
		FreeSpace:  func(string) (int64, error) { return 10 << 30, nil },
		OnStateChange: func(_ string, st addonapi.LibraryStatus) {
			events = append(events, st)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer m.Close()

	ctx := context.Background()

	// Add refuses a library whose Test fails and leaves no config file behind.
	_, err = m.Add(ctx, Library{
		Name:   "Missing Folder",
		Host:   "198.51.100.10",
		Share:  "media",
		Folder: "does-not-exist",
	})
	if err == nil {
		t.Fatal("Add succeeded with missing folder")
	}
	if _, statErr := os.Stat(cfgPath); !os.IsNotExist(statErr) {
		t.Fatalf("libraries.json was written after failed Add: %v", statErr)
	}

	// Add succeeds after a passing Test.
	view, err := m.Add(ctx, Library{
		Name:     "NAS Games",
		Host:     "198.51.100.10",
		Share:    "media",
		Folder:   "roms",
		User:     "player",
		Password: "secret-password-1",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if view.ID == "" || !view.HasPassword || view.State != addonapi.LibraryOK {
		t.Fatalf("unexpected view: %+v", view)
	}

	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("libraries.json mode = %o, want 0600", fi.Mode().Perm())
	}
	if _, err := os.Stat(cfgPath + ".new"); !os.IsNotExist(err) {
		t.Errorf("leftover temp file %s.new", cfgPath)
	}

	// Edit with blank password keeps the old password.
	view, err = m.Edit(ctx, Library{
		ID:     view.ID,
		Name:   "Living Room NAS",
		Host:   "198.51.100.10",
		Share:  "media",
		Folder: "roms",
		User:   "player",
	})
	if err != nil {
		t.Fatalf("Edit with blank password: %v", err)
	}
	if rec.lastLib().Password != "secret-password-1" {
		t.Errorf("blank password did not preserve old password: got %q", rec.lastLib().Password)
	}
	if !view.HasPassword || view.Name != "Living Room NAS" {
		t.Fatalf("unexpected edited view: %+v", view)
	}

	// Edit with a new password replaces it.
	_, err = m.Edit(ctx, Library{
		ID:       view.ID,
		Name:     "Living Room NAS",
		Host:     "198.51.100.10",
		Share:    "media",
		Folder:   "roms",
		User:     "player",
		Password: "secret-password-2",
	})
	if err != nil {
		t.Fatalf("Edit with new password: %v", err)
	}
	if rec.lastLib().Password != "secret-password-2" {
		t.Errorf("new password not applied: got %q", rec.lastLib().Password)
	}

	// Assign a use and cache a file under this library.
	if err := m.Assign("games", "roms", view.ID, "snes"); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	f, err := m.Open(ctx, "games", "roms", "zelda.sfc", true)
	if err != nil {
		t.Fatalf("Open(keep): %v", err)
	}
	_ = f.Close()
	if m.BytesUsed() == 0 {
		t.Fatal("expected cached bytes after Open(keep)")
	}

	// Reloading from disk restores libraries and assignments.
	reloaded, err := New(Options{
		ConfigPath: cfgPath,
		CacheDir:   cacheDir,
		Connector:  rec,
		FreeSpace:  func(string) (int64, error) { return 10 << 30, nil },
	})
	if err != nil {
		t.Fatalf("reload New: %v", err)
	}
	defer reloaded.Close()

	views := reloaded.Views()
	if len(views) != 1 || views[0].ID != view.ID || !views[0].HasPassword {
		t.Fatalf("reloaded Views = %+v", views)
	}
	if len(views[0].Addons) != 1 || views[0].Addons[0] != "games" {
		t.Fatalf("reloaded Addons = %v, want [games]", views[0].Addons)
	}

	// Remove deletes the library, its assignments, and its cache folder.
	if err := m.Remove(view.ID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(m.Views()) != 0 {
		t.Fatalf("Views after Remove = %+v", m.Views())
	}
	if _, ok := m.Assignment("games", "roms"); ok {
		t.Fatal("assignment remained after Remove")
	}
	if m.BytesUsed() != 0 {
		t.Errorf("BytesUsed after Remove = %d, want 0", m.BytesUsed())
	}
	if _, err := os.Stat(filepath.Join(cacheDir, view.ID)); !os.IsNotExist(err) {
		t.Errorf("cache folder still exists after Remove: %v", err)
	}
	if len(events) == 0 || events[len(events)-1].State != addonapi.LibraryNone {
		t.Errorf("expected final state change to none, got %+v", events)
	}
}

func TestViewAndLogsNeverLeakSecrets(t *testing.T) {
	shareDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(shareDir, "file.bin"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	m := newTestManager(t, NewDirConnector(shareDir))
	ctx := context.Background()

	const (
		secretPass = "ultra-secret-pass-9876"
		secretUser = "private-smb-user"
		secretHost = "198.51.100.77"
		secretShr  = "vaultshare"
	)

	lib := Library{
		Name:     "Family Archive",
		Host:     secretHost,
		Share:    secretShr,
		User:     secretUser,
		Password: secretPass,
	}
	view, err := m.Add(ctx, lib)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := m.Edit(ctx, Library{
		ID:    view.ID,
		Name:  "Family Archive",
		Host:  secretHost,
		Share: secretShr,
		User:  secretUser,
	}); err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if err := m.Assign("photos", "pics", view.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	if _, _, err := m.List(ctx, "photos", "pics", "", "", 10); err != nil {
		t.Fatalf("List: %v", err)
	}
	if err := m.Unassign("photos", "pics"); err != nil {
		t.Fatalf("Unassign: %v", err)
	}
	if err := m.Remove(view.ID); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	// Logging a Library directly must also redact credentials through LogValue.
	slog.Info("libraries: direct check", "lib", lib)

	// View JSON and formatted text must never carry the password.
	jb, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(jb), secretPass) || strings.Contains(fmt.Sprintf("%+v", view), secretPass) {
		t.Fatalf("View leaked password: %s", string(jb))
	}
	if !view.HasPassword {
		t.Error("View.HasPassword = false, want true")
	}

	// Logs at Info name the library by its id, never by the owner's name for it (which may be a
	// person's), and never carry the password, user name, or share address.
	logs := logBuf.String()
	if !strings.Contains(logs, view.ID) {
		t.Errorf("expected library id in Info logs, got:\n%s", logs)
	}
	for _, forbidden := range []string{"Family Archive", secretPass, secretUser, secretHost, secretShr} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("Info log leaked %q:\n%s", forbidden, logs)
		}
	}
}

func TestParseShare(t *testing.T) {
	good := []struct {
		in     string
		host   string
		share  string
		folder string
	}{
		{`\\nas.local\games`, "nas.local", "games", ""},
		{`\\nas.local\games\roms\snes`, "nas.local", "games", "roms/snes"},
		{`smb://nas.local/games`, "nas.local", "games", ""},
		{`smb://nas.local/games/roms/snes/`, "nas.local", "games", "roms/snes"},
		{`SMB://198.51.100.10:445/media/photos`, "198.51.100.10", "media", "photos"},
	}
	for _, tc := range good {
		host, share, folder, err := ParseShare(tc.in)
		if err != nil {
			t.Errorf("ParseShare(%q) error = %v", tc.in, err)
			continue
		}
		if host != tc.host || share != tc.share || folder != tc.folder {
			t.Errorf("ParseShare(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.in, host, share, folder, tc.host, tc.share, tc.folder)
		}
	}

	bad := []string{
		"",
		"nas.local/games",
		`\\nas.local`,
		`\\nas.local\`,
		"smb://nas.local",
		"smb://user:pass@nas.local/games",
		"smb://nas.local:4445/games",
		`\\nas.local\games\..\secret`,
		"smb://nas.local/games/../secret",
	}
	for _, in := range bad {
		if _, _, _, err := ParseShare(in); err == nil {
			t.Errorf("ParseShare(%q) unexpectedly succeeded", in)
		}
	}
}

// A saved password goes only to the host and share it was given for: moving the library needs it
// typed again.
func TestEditKeepsPasswordOnlyForSameShare(t *testing.T) {
	rec := &recordingConnector{inner: NewDirConnector(t.TempDir())}
	m := newTestManager(t, rec)
	ctx := context.Background()
	v, err := m.Add(ctx, Library{Name: "NAS", Host: "198.51.100.10", Share: "media", User: "owner", Password: "secret"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}

	if _, err := m.Edit(ctx, Library{ID: v.ID, Name: "NAS", Host: "198.51.100.66", Share: "media", User: "owner"}); !errors.Is(err, ErrPasswordAgain) {
		t.Fatalf("edit to a new host without the password: err = %v, want ErrPasswordAgain", err)
	}
	if got := rec.lastLib(); got.Host == "198.51.100.66" {
		t.Fatalf("the saved password was tried on the new host")
	}
	if _, err := m.Edit(ctx, Library{ID: v.ID, Name: "NAS", Host: "198.51.100.10", Share: "other", User: "owner"}); !errors.Is(err, ErrPasswordAgain) {
		t.Fatalf("edit to a new share without the password: err = %v, want ErrPasswordAgain", err)
	}

	if _, err := m.Edit(ctx, Library{ID: v.ID, Name: "Renamed", Host: "198.51.100.10", Share: "media", User: "owner"}); err != nil {
		t.Fatalf("rename on the same share: %v", err)
	}
	if got := rec.lastLib(); got.Password != "secret" {
		t.Fatalf("same-share edit signed in without the saved password")
	}
	if _, err := m.Edit(ctx, Library{ID: v.ID, Name: "NAS", Host: "198.51.100.66", Share: "media", User: "owner", Password: "new"}); err != nil {
		t.Fatalf("edit to a new host with the password typed: %v", err)
	}
}
