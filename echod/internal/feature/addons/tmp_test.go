package addons

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func TestAddonTmpfsLifecycleBudgetAndStaleCleanup(t *testing.T) {
	if wasmHost {
		t.Skip("a Panel mounts no scratch tmpfs: a wasm module has no filesystem to scratch on")
	}
	r := newRig(t)
	oldRunDir, oldMount, oldUnmount, oldTotal, oldMounts := RunDir, mountTmp, unmountTmp, memTotalMB, mountsFile
	t.Cleanup(func() {
		RunDir, mountTmp, unmountTmp, memTotalMB, mountsFile = oldRunDir, oldMount, oldUnmount, oldTotal, oldMounts
	})
	RunDir = filepath.Join(t.TempDir(), "run-addons")
	memTotalMB = func() (int, error) { return 300, nil } // tmpCapMB() = max(300/3, 64) = 100 MB

	var mu sync.Mutex
	var ops []string
	mountTmp = func(runDir, id string, mb int, c *cred) (string, error) {
		if mb <= 0 || c == nil {
			return "", nil
		}
		p := filepath.Join(runDir, id, "tmp")
		_ = os.MkdirAll(p, 0o700)
		mu.Lock()
		ops = append(ops, "mount:"+id)
		mu.Unlock()
		return p, nil
	}
	unmountTmp = func(runDir, id string) {
		_ = os.RemoveAll(filepath.Join(runDir, id, "tmp"))
		_ = os.Remove(filepath.Join(runDir, id))
		mu.Lock()
		ops = append(ops, "unmount:"+id)
		mu.Unlock()
	}

	makeVer := func(id string, tmpMB int) catalog.Version {
		v := r.version(id, "0.1.0", []byte("{}"))
		v.Ports = []catalog.Port{}
		v.Requires = []string{"api1", "tmp1"}
		v.API = 1
		v.Capabilities = []string{"commands"}
		v.Commands = []string{"go"}
		v.MemoryMB = 40
		v.TmpMB = tmpMB
		b, _ := json.Marshal(catalog.Manifest{
			ID: id, Version: "0.1.0", Command: []string{id}, Ports: v.Ports,
			MemoryMB: 40, TmpMB: tmpMB, API: 1, Capabilities: v.Capabilities,
			Commands: []addonapi.Command{{Name: "go"}},
		})
		m := r.assets.put("/"+id+"/0.1.0/addon.json", b)
		v.Manifest = &m
		return v
	}

	// Verify catalog validation requires "tmp1" when tmp_mb > 0.
	noReq := makeVer("bad", 32)
	noReq.Requires = []string{"api1"}
	if _, err := catalog.Parse(mustJSON(t, catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{entry("bad", noReq)}})); err == nil {
		t.Fatal("catalog accepted tmp_mb > 0 without tmp1 in requires")
	}

	vBrowser := makeVer("browser", 60)
	vGames := makeVer("games", 60) // 60 + 60 = 120 > 100 MB simultaneous tmpCapMB
	r.m.SetAPI(&fakeAPI{})
	r.serve(catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{
		entry("browser", vBrowser),
		entry("games", vGames),
	}})
	r.run()

	if err := r.m.Install(context.Background(), "browser", "0.1.0", r.shown("browser", "0.1.0"), true); err != nil {
		t.Fatalf("install browser: %v", err)
	}
	r.waitState("browser", StateRunning)
	sp := r.procs.last().spec
	wantEnv := addonapi.EnvTmp + "=" + filepath.Join(RunDir, "browser", "tmp")
	if !slices.Contains(sp.Env, wantEnv) {
		t.Fatalf("env = %v, missing %s", sp.Env, wantEnv)
	}

	// Second add-on exceeding simultaneous tmpCapMB (60 + 60 > 100 MB) waits in StateNoMemory.
	if err := r.m.Install(context.Background(), "games", "0.1.0", r.shown("games", "0.1.0"), true); err != nil {
		t.Fatalf("install games: %v", err)
	}
	r.waitState("games", StateNoMemory)

	// Stopping browser unmounts its tmpfs and frees the scratch budget.
	if err := r.m.Stop("browser"); err != nil {
		t.Fatalf("stop browser: %v", err)
	}
	r.waitState("browser", StateStopped)
	mu.Lock()
	gotOps := slices.Clone(ops)
	mu.Unlock()
	if !slices.Contains(gotOps, "mount:browser") || !slices.Contains(gotOps, "unmount:browser") {
		t.Fatalf("mount/unmount ops = %v", gotOps)
	}

	// Stale mount cleanup parses /proc/mounts (including octal escapes) and skips invalid add-on ids.
	spaceRunDir := filepath.Join(t.TempDir(), "run dir")
	staleTmp := filepath.Join(spaceRunDir, "leftover", "tmp")
	keepNested := filepath.Join(spaceRunDir, "bad..id", "tmp")
	for _, d := range []string{staleTmp, keepNested} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	escapedStale := strings.ReplaceAll(staleTmp, " ", `\040`)
	escapedBad := strings.ReplaceAll(keepNested, " ", `\040`)
	mf := filepath.Join(t.TempDir(), "mounts")
	mountContent := "tmpfs " + escapedStale + " tmpfs rw,nosuid,nodev,noexec 0 0\n" +
		"tmpfs " + escapedBad + " tmpfs rw,nosuid,nodev,noexec 0 0\n"
	if err := os.WriteFile(mf, []byte(mountContent), 0o644); err != nil {
		t.Fatal(err)
	}
	mountsFile = mf
	unmountStaleTmps(spaceRunDir)
	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Fatalf("stale tmp still exists after unmountStaleTmps: %v", err)
	}
	if _, err := os.Stat(keepNested); err != nil {
		t.Fatalf("invalid add-on id path was touched by unmountStaleTmps: %v", err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestManifestTmpMBValidationAndMatching(t *testing.T) {
	base := catalog.Manifest{
		ID:       "games",
		Version:  "0.1.0",
		Command:  []string{"games"},
		MemoryMB: 120,
		TmpMB:    64,
	}
	if err := base.Valid(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	tooBig := base
	tooBig.TmpMB = catalog.MaxTmpMB + 1
	if err := tooBig.Valid(); err == nil || !strings.Contains(err.Error(), "tmp_mb") {
		t.Fatalf("expected MaxTmpMB rejection, got %v", err)
	}
	asRoot := base
	asRoot.Root = true
	if err := asRoot.Valid(); err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("expected root + tmp_mb rejection, got %v", err)
	}
	ver := catalog.Version{Version: "0.1.0", MemoryMB: 120, TmpMB: 32, DiskMB: 50}
	if err := base.Matches("games", ver, "arm"); err == nil || !strings.Contains(err.Error(), "scratch memory") {
		t.Fatalf("expected Matches mismatch on TmpMB, got %v", err)
	}
}
