package vendorwake

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeInspector returns canned ELFInfo keyed by file basename so tests can
// exercise closure walking and architecture checks without crafting ARM binaries.
type fakeInspector struct {
	byName map[string]ELFInfo
}

func (f fakeInspector) Inspect(filePath string) (ELFInfo, error) {
	info, ok := f.byName[filepath.Base(filePath)]
	if !ok {
		return ELFInfo{}, os.ErrNotExist
	}
	return info, nil
}

func arm32(needed ...string) ELFInfo {
	return ELFInfo{
		Class:   elf.ELFCLASS32,
		Machine: elf.EM_ARM,
		Needed:  needed,
	}
}

// writeFile creates parent directories and writes data to path.
func writeFile(t *testing.T, filePath string, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// makeFakeSystem creates a minimal Fire OS /system tree with build.prop, linker,
// libpryon.so, and en-US/ALEXA models.
func makeFakeSystem(t *testing.T, buildID string) string {
	t.Helper()
	sys := t.TempDir()
	writeFile(t, filepath.Join(sys, "build.prop"), "# Fire OS\nro.product.model=test\nro.build.display.id="+buildID+"\n")
	writeFile(t, filepath.Join(sys, "bin", "linker"), "fake-arm32-linker")
	writeFile(t, filepath.Join(sys, "lib", "libpryon.so"), "fake-libpryon")
	writeFile(t, filepath.Join(sys, "lib", "libc.so"), "fake-libc")
	writeFile(t, filepath.Join(sys, "lib", "libm.so"), "fake-libm")
	writeFile(t, filepath.Join(sys, "lib", "libunused.so"), "not-needed")
	writeFile(t, filepath.Join(sys, "local", "models", "keyword", "en-US", "ALEXA", "pryon.manifest"), "en-US-manifest")
	writeFile(t, filepath.Join(sys, "local", "models", "keyword", "en-US", "ALEXA", "pryon.config"), "en-US-config")
	// Other words and other model trees must never be adopted.
	writeFile(t, filepath.Join(sys, "local", "models", "keyword", "en-US", "ECHO", "pryon.manifest"), "echo-word")
	writeFile(t, filepath.Join(sys, "local", "models", "aligner", "alexa-en-US.wa"), "aligner-data")
	return sys
}

func TestAdoptClosureAndArch(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(t *testing.T, sys string) ELFInspector
		wantLibs  []string
		wantErr   string
		checkMode bool
	}{
		{
			name: "diamond and transitive closure",
			setup: func(t *testing.T, sys string) ELFInspector {
				writeFile(t, filepath.Join(sys, "lib", "liba.so"), "a")
				writeFile(t, filepath.Join(sys, "lib", "libb.so"), "b")
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":      arm32(),
					"libpryon.so": arm32("liba.so", "libb.so"),
					"liba.so":     arm32("libc.so"),
					"libb.so":     arm32("libc.so", "libm.so"),
					"libc.so":     arm32(),
					"libm.so":     arm32("libc.so"),
				}}
			},
			wantLibs:  []string{"liba.so", "libb.so", "libc.so", "libm.so", "libpryon.so"},
			checkMode: true,
		},
		{
			name: "cyclic dependencies terminate cleanly",
			setup: func(t *testing.T, sys string) ELFInspector {
				writeFile(t, filepath.Join(sys, "lib", "liba.so"), "a")
				writeFile(t, filepath.Join(sys, "lib", "libb.so"), "b")
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":      arm32(),
					"libpryon.so": arm32("liba.so"),
					"liba.so":     arm32("libb.so"),
					"libb.so":     arm32("liba.so"),
				}}
			},
			wantLibs: []string{"liba.so", "libb.so", "libpryon.so"},
		},
		{
			name: "dependency kept in vendor/lib",
			setup: func(t *testing.T, sys string) ELFInspector {
				writeFile(t, filepath.Join(sys, "vendor", "lib", "liba.so"), "a")
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":      arm32(),
					"libpryon.so": arm32("liba.so"),
					"liba.so":     arm32("libc.so"),
					"libc.so":     arm32(),
				}}
			},
			wantLibs: []string{"liba.so", "libc.so", "libpryon.so"},
		},
		{
			name: "libraries a model set has the engine open",
			setup: func(t *testing.T, sys string) ELFInspector {
				writeFile(t, filepath.Join(sys, "lib", "libtvm_modelops.so"), "t")
				writeFile(t, filepath.Join(sys, "lib", "libtvm_modelops_ww_v5_cnet.so"), "v5")
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":                        arm32(),
					"libpryon.so":                   arm32("libc.so"),
					"libtvm_modelops.so":            arm32("libc.so"),
					"libtvm_modelops_ww_v5_cnet.so": arm32("libm.so"),
					"libc.so":                       arm32(),
					"libm.so":                       arm32(),
				}}
			},
			wantLibs: []string{"libc.so", "libm.so", "libpryon.so", "libtvm_modelops.so", "libtvm_modelops_ww_v5_cnet.so"},
		},
		{
			name: "a library a model set may open never stops the copy",
			setup: func(t *testing.T, sys string) ELFInspector {
				for _, n := range []string{"64bit", "gone", "good", "odd"} {
					writeFile(t, filepath.Join(sys, "lib", "libtvm_modelops_"+n+".so"), n)
				}
				writeFile(t, filepath.Join(sys, "lib", "libonly.so"), "needed by one left out")
				if err := os.Symlink("nowhere.so", filepath.Join(sys, "lib", "libtvm_modelops_link.so")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(sys, "lib", "libtvm_modelops_dir.so"), 0o755); err != nil {
					t.Fatal(err)
				}
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":                   arm32(),
					"libpryon.so":              arm32("libc.so"),
					"libc.so":                  arm32(),
					"libm.so":                  arm32(),
					"libonly.so":               arm32(),
					"libtvm_modelops_64bit.so": {Class: elf.ELFCLASS64, Machine: elf.EM_AARCH64},
					"libtvm_modelops_gone.so":  arm32("libonly.so", "libgone.so"),
					"libtvm_modelops_good.so":  arm32("libc.so", "libm.so"),
					"libtvm_modelops_odd.so":   arm32("../libc.so"),
				}}
			},
			wantLibs: []string{"libc.so", "libm.so", "libpryon.so", "libtvm_modelops_good.so"},
		},
		{
			name: "direct missing dependency",
			setup: func(t *testing.T, sys string) ELFInspector {
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":      arm32(),
					"libpryon.so": arm32("libmissing.so"),
				}}
			},
			wantErr: `missing dependency "libmissing.so"`,
		},
		{
			name: "transitive missing dependency",
			setup: func(t *testing.T, sys string) ELFInspector {
				writeFile(t, filepath.Join(sys, "lib", "liba.so"), "a")
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":      arm32(),
					"libpryon.so": arm32("liba.so"),
					"liba.so":     arm32("libgone.so"),
				}}
			},
			wantErr: `missing dependency "libgone.so" (needed by "liba.so")`,
		},
		{
			name: "rejects non-arm32 linker",
			setup: func(t *testing.T, sys string) ELFInspector {
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":      {Class: elf.ELFCLASS64, Machine: elf.EM_AARCH64},
					"libpryon.so": arm32("libc.so"),
					"libc.so":     arm32(),
				}}
			},
			wantErr: "bin/linker is ELFCLASS64/EM_AARCH64",
		},
		{
			name: "rejects non-arm32 library",
			setup: func(t *testing.T, sys string) ELFInspector {
				return fakeInspector{byName: map[string]ELFInfo{
					"linker":      arm32(),
					"libpryon.so": arm32("libc.so"),
					"libc.so":     {Class: elf.ELFCLASS64, Machine: elf.EM_X86_64},
				}}
			},
			wantErr: "lib/libc.so is ELFCLASS64/EM_X86_64",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sys := makeFakeSystem(t, "NS6575/8349")
			store := t.TempDir()
			insp := tc.setup(t, sys)

			res, err := Adopt(Options{
				SystemDir: sys,
				StoreDir:  store,
				Inspector: insp,
			})
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %q does not contain %q", err, tc.wantErr)
				}
				if _, statErr := os.Stat(filepath.Join(store, DirName)); !os.IsNotExist(statErr) {
					t.Fatalf("destination %s should not exist after error", DirName)
				}
				return
			}
			if err != nil {
				t.Fatalf("Adopt failed: %v", err)
			}
			if !res.Found || res.UpToDate {
				t.Fatalf("unexpected result: %+v", res)
			}

			dst := filepath.Join(store, DirName)
			entries, err := os.ReadDir(filepath.Join(dst, "system", "lib"))
			if err != nil {
				t.Fatalf("read adopted lib dir: %v", err)
			}
			var gotLibs []string
			for _, e := range entries {
				gotLibs = append(gotLibs, e.Name())
			}
			if !slices.Equal(gotLibs, tc.wantLibs) {
				t.Errorf("adopted libs = %v, want %v", gotLibs, tc.wantLibs)
			}

			if tc.checkMode {
				st, err := os.Stat(filepath.Join(dst, "system", "bin", "linker"))
				if err != nil {
					t.Fatal(err)
				}
				if st.Mode().Perm() != 0o755 {
					t.Errorf("linker mode = %#o, want 0755", st.Mode().Perm())
				}
				st, err = os.Stat(filepath.Join(dst, "system", "lib", "libpryon.so"))
				if err != nil {
					t.Fatal(err)
				}
				if st.Mode().Perm() != 0o644 {
					t.Errorf("libpryon.so mode = %#o, want 0644", st.Mode().Perm())
				}
				st, err = os.Stat(filepath.Join(dst, "system", "lib"))
				if err != nil {
					t.Fatal(err)
				}
				if st.Mode().Perm() != 0o755 {
					t.Errorf("system/lib dir mode = %#o, want 0755", st.Mode().Perm())
				}
			}

			// Verify other words and other model trees were never copied.
			for _, forbidden := range []string{
				filepath.Join(dst, "system", "lib", "libunused.so"),
				filepath.Join(dst, "system", "local", "models", "keyword", "en-US", "ECHO"),
				filepath.Join(dst, "system", "local", "models", "aligner"),
			} {
				if _, err := os.Stat(forbidden); !os.IsNotExist(err) {
					t.Errorf("forbidden path %s was copied", forbidden)
				}
			}
		})
	}
}

func TestAdoptLocales(t *testing.T) {
	baseInspector := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	tests := []struct {
		name        string
		extraSetup  func(t *testing.T, sys string)
		reqLocales  []string
		wantLocales []string
		checkFiles  []string
	}{
		{
			name:        "en-US always adopted with no extra locales",
			reqLocales:  nil,
			wantLocales: []string{"en-US"},
			checkFiles: []string{
				"system/local/models/keyword/en-US/ALEXA/pryon.manifest",
				"system/local/models/keyword/en-US/ALEXA/pryon.config",
			},
		},
		{
			name: "extra locale present and absent",
			extraSetup: func(t *testing.T, sys string) {
				writeFile(t, filepath.Join(sys, "local", "models", "keyword", "de-DE", "ALEXA", "pryon.manifest"), "de-DE-manifest")
				writeFile(t, filepath.Join(sys, "local", "models", "keyword", "de-DE", "COMPUTER", "pryon.manifest"), "computer-word")
			},
			reqLocales:  []string{"de-DE", "ja-JP"},
			wantLocales: []string{"de-DE", "en-US"},
			checkFiles: []string{
				"system/local/models/keyword/de-DE/ALEXA/pryon.manifest",
				"system/local/models/keyword/en-US/ALEXA/pryon.manifest",
			},
		},
		{
			name: "symlinked locale dir copied as real files",
			extraSetup: func(t *testing.T, sys string) {
				kw := filepath.Join(sys, "local", "models", "keyword")
				if err := os.Symlink("en-US", filepath.Join(kw, "mul-021")); err != nil {
					t.Fatal(err)
				}
			},
			reqLocales:  []string{"mul-021"},
			wantLocales: []string{"en-US", "mul-021"},
			checkFiles: []string{
				"system/local/models/keyword/mul-021/ALEXA/pryon.manifest",
				"system/local/models/keyword/mul-021/ALEXA/pryon.config",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sys := makeFakeSystem(t, "NS6575/8349")
			if tc.extraSetup != nil {
				tc.extraSetup(t, sys)
			}
			store := t.TempDir()

			res, err := Adopt(Options{
				SystemDir: sys,
				StoreDir:  store,
				Locales:   tc.reqLocales,
				Inspector: baseInspector,
			})
			if err != nil {
				t.Fatalf("Adopt failed: %v", err)
			}
			if !slices.Equal(res.Locales, tc.wantLocales) {
				t.Errorf("locales = %v, want %v", res.Locales, tc.wantLocales)
			}

			dst := filepath.Join(store, DirName)
			for _, rel := range tc.checkFiles {
				p := filepath.Join(dst, filepath.FromSlash(rel))
				st, err := os.Lstat(p)
				if err != nil {
					t.Errorf("expected adopted file %s: %v", rel, err)
					continue
				}
				if !st.Mode().IsRegular() {
					t.Errorf("adopted file %s is not a regular file (mode %v)", rel, st.Mode())
				}
			}

			// Non-ALEXA word inside extra locale must not be copied.
			if _, err := os.Stat(filepath.Join(dst, "system", "local", "models", "keyword", "de-DE", "COMPUTER")); !os.IsNotExist(err) {
				t.Errorf("non-ALEXA model directory COMPUTER was copied")
			}
		})
	}
}

func TestAdoptIdempotentAndDryRun(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	// Dry run before adoption writes nothing to store.
	dry, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
		DryRun:    true,
		Inspector: insp,
	})
	if err != nil {
		t.Fatalf("dry run failed: %v", err)
	}
	if !dry.Found || !dry.DryRun || dry.UpToDate {
		t.Fatalf("unexpected dry-run result: %+v", dry)
	}
	if _, err := os.Stat(filepath.Join(store, DirName)); !os.IsNotExist(err) {
		t.Fatalf("dry run should not create %s", DirName)
	}

	// First real run adopts everything.
	first, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
		Inspector: insp,
	})
	if err != nil {
		t.Fatalf("first Adopt failed: %v", err)
	}
	if !first.Found || first.UpToDate || first.BuildID != "NS6575/8349" {
		t.Fatalf("unexpected first result: %+v", first)
	}

	// Stamp an older mtime on manifest.json and libpryon.so so any rewrite is detectable.
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	manifestPath := filepath.Join(store, DirName, ManifestName)
	pryonDst := filepath.Join(store, DirName, "system", "lib", "libpryon.so")
	for _, p := range []string{manifestPath, pryonDst} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	// Second run with same build and locales must be a no-op.
	second, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
		Inspector: insp,
	})
	if err != nil {
		t.Fatalf("second Adopt failed: %v", err)
	}
	if !second.Found || !second.UpToDate {
		t.Fatalf("second run should be up to date, got %+v", second)
	}
	for _, p := range []string{manifestPath, pryonDst} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !st.ModTime().Equal(past) {
			t.Errorf("%s mtime changed from %v to %v on no-op run", p, past, st.ModTime())
		}
	}

	// Corrupting an adopted file triggers a re-adoption on the next run.
	if err := os.WriteFile(pryonDst, []byte("corrupted-xxx"), 0o644); err != nil {
		t.Fatal(err)
	}
	repaired, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
		Inspector: insp,
	})
	if err != nil {
		t.Fatalf("repair Adopt failed: %v", err)
	}
	if repaired.UpToDate {
		t.Fatalf("expected re-adoption after file corruption")
	}
	got, err := os.ReadFile(pryonDst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "fake-libpryon" {
		t.Errorf("repaired libpryon.so = %q, want %q", got, "fake-libpryon")
	}
}

func TestAdoptAtomicReplaceAndLeftovers(t *testing.T) {
	sys := makeFakeSystem(t, "NS6574/1000")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	// Seed a stale .new directory from an interrupted run.
	writeFile(t, filepath.Join(store, DirName+".new", "stale.txt"), "leftover")

	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp}); err != nil {
		t.Fatalf("initial Adopt failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(store, DirName+".new")); !os.IsNotExist(err) {
		t.Fatalf("stale .new directory was not cleaned up")
	}

	// Simulate a Fire OS OTA with a new build id and updated library bytes.
	writeFile(t, filepath.Join(sys, "build.prop"), "ro.build.display.id=NS6575/8349\n")
	writeFile(t, filepath.Join(sys, "lib", "libpryon.so"), "fake-libpryon-v2")

	res, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("OTA Adopt failed: %v", err)
	}
	if res.UpToDate || res.BuildID != "NS6575/8349" {
		t.Fatalf("unexpected OTA result: %+v", res)
	}

	rawManifest, err := os.ReadFile(filepath.Join(store, DirName, ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatal(err)
	}
	if m.BuildID != "NS6575/8349" {
		t.Errorf("manifest build_id = %q, want NS6575/8349", m.BuildID)
	}
	got, err := os.ReadFile(filepath.Join(store, DirName, "system", "lib", "libpryon.so"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "fake-libpryon-v2" {
		t.Errorf("libpryon.so = %q, want fake-libpryon-v2", got)
	}
	if _, err := os.Stat(filepath.Join(store, DirName+".old")); !os.IsNotExist(err) {
		t.Errorf("backup .old directory was left behind")
	}

	// A failed subsequent adoption must leave the existing vendor-wake intact.
	brokenInsp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libmissing.so"),
	}}
	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: brokenInsp}); err == nil {
		t.Fatal("expected error from broken dependency")
	}
	got, err = os.ReadFile(filepath.Join(store, DirName, "system", "lib", "libpryon.so"))
	if err != nil {
		t.Fatalf("previous adoption lost after failed run: %v", err)
	}
	if string(got) != "fake-libpryon-v2" {
		t.Errorf("previous adoption altered: got %q", got)
	}
}

func TestAdoptSizeGuard(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	_, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
		MaxBytes:  32,
		Inspector: insp,
	})
	if err == nil {
		t.Fatal("expected size guard error, got nil")
	}
	if !strings.Contains(err.Error(), "exceeding 32-byte limit") {
		t.Errorf("unexpected error: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(store, DirName)); !os.IsNotExist(statErr) {
		t.Errorf("destination should not exist when size guard trips")
	}
}

// Only an engine from a file stops a Dot from copying its own Fire OS's at boot; the boot copy itself, and a
// dry run, leave that as it is (#866).
func TestAdoptFromAFileStopsTheBootCopy(t *testing.T) {
	insp := fakeInspector{byName: map[string]ELFInfo{"linker": arm32(), "libpryon.so": arm32("libc.so"), "libc.so": arm32()}}
	for _, l := range []struct{ file, dry, kept bool }{{false, false, true}, {true, true, true}, {true, false, false}} {
		store := t.TempDir()
		follow := filepath.Join(store, followFireOSName)
		writeFile(t, follow, "")
		if _, err := Adopt(Options{SystemDir: makeFakeSystem(t, "NS6575/8349"), StoreDir: store, Inspector: insp, FromFile: l.file, DryRun: l.dry}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(follow); (err == nil) != l.kept {
			t.Errorf("%+v: %v", l, err)
		}
	}
}

func TestAdoptNoPryon(t *testing.T) {
	sys := t.TempDir()
	store := t.TempDir()

	res, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
	})
	if err != nil {
		t.Fatalf("missing libpryon.so should not error, got: %v", err)
	}
	if res.Found {
		t.Fatalf("expected Found=false, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(store, DirName)); !os.IsNotExist(err) {
		t.Errorf("destination should not be created when Pryon is absent")
	}
}

func TestAdoptReportsAnUnreadableVendorLib(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	outside := filepath.Join(t.TempDir(), "liba.so")
	writeFile(t, outside, "a")
	if err := os.MkdirAll(filepath.Join(sys, "vendor", "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(sys, "vendor", "lib", "liba.so")); err != nil {
		t.Fatal(err)
	}

	_, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  t.TempDir(),
		Inspector: fakeInspector{byName: map[string]ELFInfo{
			"linker":      arm32(),
			"libpryon.so": arm32("liba.so"),
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "resolves outside") {
		t.Fatalf("err = %v, want the reason vendor/lib/liba.so was refused", err)
	}
}

func TestAdoptPrefersLibOverVendorLib(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	writeFile(t, filepath.Join(sys, "vendor", "lib", "libc.so"), "vendor-libc")

	if _, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
		Inspector: fakeInspector{byName: map[string]ELFInfo{
			"linker":      arm32(),
			"libpryon.so": arm32("libc.so"),
			"libc.so":     arm32(),
		}},
	}); err != nil {
		t.Fatalf("Adopt failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(store, DirName, "system", "lib", "libc.so"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "fake-libc" {
		t.Errorf("libc.so = %q, want the one from lib/", got)
	}
}

func TestAdoptRejectsSymlinkEscape(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	writeFile(t, outside, "do-not-read")

	if err := os.Symlink(outside, filepath.Join(sys, "lib", "libescape.so")); err != nil {
		t.Fatal(err)
	}
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":       arm32(),
		"libpryon.so":  arm32("libescape.so"),
		"libescape.so": arm32(),
	}}

	_, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
		Inspector: insp,
	})
	if err == nil || !strings.Contains(err.Error(), "resolves outside") {
		t.Fatalf("expected symlink escape error, got: %v", err)
	}
}

func TestStdELFInspectorOnHostExecutable(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skipf("cannot locate host executable: %v", err)
	}
	f, err := os.Open(exe)
	if err != nil {
		t.Skipf("cannot open host executable: %v", err)
	}
	var magic [4]byte
	_, readErr := f.Read(magic[:])
	f.Close()
	if readErr != nil || string(magic[:]) != "\x7fELF" {
		t.Skip("host executable is not an ELF binary")
	}

	info, err := (stdELFInspector{}).Inspect(exe)
	if err != nil {
		t.Fatalf("stdELFInspector.Inspect(%s) failed: %v", exe, err)
	}
	if info.Class == elf.ELFCLASSNONE || info.Machine == elf.EM_NONE {
		t.Errorf("unexpected ELF header from %s: %+v", exe, info)
	}
}

type panickingInspector struct{}

func (panickingInspector) Inspect(string) (ELFInfo, error) {
	panic("simulated debug/elf panic")
}

func TestAdoptELFInspectorPanicRecovered(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()

	_, err := Adopt(Options{
		SystemDir: sys,
		StoreDir:  store,
		Inspector: panickingInspector{},
	})
	if err == nil || !strings.Contains(err.Error(), "parser panic") {
		t.Fatalf("Adopt with panicking inspector err = %v, want parser panic error", err)
	}
}

func TestAdoptModelCaps(t *testing.T) {
	baseInspector := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	t.Run("file count cap", func(t *testing.T) {
		sys := makeFakeSystem(t, "NS6575/8349")
		store := t.TempDir()
		alexaDir := filepath.Join(sys, "local", "models", "keyword", "en-US", "ALEXA")
		for i := 0; i < maxModelFiles; i++ {
			writeFile(t, filepath.Join(alexaDir, fmt.Sprintf("f%03d.bin", i)), "x")
		}

		_, err := Adopt(Options{
			SystemDir: sys,
			StoreDir:  store,
			Inspector: baseInspector,
		})
		if err == nil || !strings.Contains(err.Error(), "model file count exceeds limit") {
			t.Fatalf("Adopt with >%d model files err = %v, want file count limit error", maxModelFiles, err)
		}
	})

	t.Run("directory depth cap", func(t *testing.T) {
		sys := makeFakeSystem(t, "NS6575/8349")
		store := t.TempDir()
		deep := filepath.Join(sys, "local", "models", "keyword", "en-US", "ALEXA")
		for i := 0; i <= maxModelDepth+1; i++ {
			deep = filepath.Join(deep, fmt.Sprintf("d%d", i))
		}
		writeFile(t, filepath.Join(deep, "leaf.bin"), "x")

		_, err := Adopt(Options{
			SystemDir: sys,
			StoreDir:  store,
			Inspector: baseInspector,
		})
		if err == nil || !strings.Contains(err.Error(), "model directory depth exceeds limit") {
			t.Fatalf("Adopt with depth >%d err = %v, want depth limit error", maxModelDepth, err)
		}
	})
}

func TestAdoptManifestHashTamperTriggersReadopt(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp}); err != nil {
		t.Fatalf("initial Adopt failed: %v", err)
	}

	manifestPath := filepath.Join(store, DirName, ManifestName)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.ManifestHash == "" {
		t.Fatal("expected manifest_hash to be populated at adoption")
	}
	for _, f := range m.Files {
		if f.ModTimeUnix == 0 {
			t.Errorf("expected mtime_unix to be populated for %s", f.Path)
		}
	}

	// Tampering with manifest_hash must invalidate the fast path and trigger re-adoption.
	m.ManifestHash = strings.Repeat("0", 64)
	tampered, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, tampered, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("Adopt after manifest_hash tamper failed: %v", err)
	}
	if res.UpToDate {
		t.Fatal("expected re-adoption after manifest_hash tamper, got UpToDate=true")
	}
}

func TestAdoptFullRehashOnBuildChangeAndAfterSevenDays(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	// Initial adoption records TECHO5Build and LastFullHashAt.
	first, err := Adopt(Options{
		SystemDir:   sys,
		StoreDir:    store,
		Inspector:   insp,
		TECHO5Build: "v1.6.70",
		Now:         clock,
	})
	if err != nil {
		t.Fatalf("initial Adopt failed: %v", err)
	}
	if first.UpToDate {
		t.Fatal("initial Adopt should not report UpToDate")
	}

	manifestPath := filepath.Join(store, DirName, ManifestName)
	pryonDst := filepath.Join(store, DirName, "system", "lib", "libpryon.so")

	readManifest := func(t *testing.T) Manifest {
		t.Helper()
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		var m Manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	m := readManifest(t)
	if m.TECHO5Build != "v1.6.70" {
		t.Fatalf("manifest techo5_build = %q, want v1.6.70", m.TECHO5Build)
	}
	if m.LastFullHashAt != now.Unix() {
		t.Fatalf("manifest last_full_hash_at = %d, want %d", m.LastFullHashAt, now.Unix())
	}

	// Corrupt libpryon.so with same-length bytes while preserving its exact mtime.
	// Within 7 days and on the same TECHO5 build, the size+mtime fast path runs
	// without hashing or writing.
	origStat, err := os.Stat(pryonDst)
	if err != nil {
		t.Fatal(err)
	}
	corruptSameSizePreserveMtime := func(t *testing.T) {
		t.Helper()
		corrupt := strings.Repeat("X", len("fake-libpryon"))
		if err := os.WriteFile(pryonDst, []byte(corrupt), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(pryonDst, origStat.ModTime(), origStat.ModTime()); err != nil {
			t.Fatal(err)
		}
	}

	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(manifestPath, past, past); err != nil {
		t.Fatal(err)
	}
	corruptSameSizePreserveMtime(t)

	now = now.Add(6*24*time.Hour + 23*time.Hour)
	fast, err := Adopt(Options{
		SystemDir:   sys,
		StoreDir:    store,
		Inspector:   insp,
		TECHO5Build: "v1.6.70",
		Now:         clock,
	})
	if err != nil {
		t.Fatalf("fast-path Adopt failed: %v", err)
	}
	if !fast.UpToDate {
		t.Fatal("expected fast-path Adopt within 7 days to report UpToDate")
	}
	if st, err := os.Stat(manifestPath); err != nil || !st.ModTime().Equal(past) {
		t.Fatalf("manifest.json was rewritten on fast-path boot (mtime=%v, err=%v)", st.ModTime(), err)
	}

	// Changing TECHO5Build forces a full re-hash, catches the same-size/same-mtime
	// corruption, and re-adopts clean files.
	rebuilt, err := Adopt(Options{
		SystemDir:   sys,
		StoreDir:    store,
		Inspector:   insp,
		TECHO5Build: "v1.6.71",
		Now:         clock,
	})
	if err != nil {
		t.Fatalf("Adopt on TECHO5 build change failed: %v", err)
	}
	if rebuilt.UpToDate {
		t.Fatal("expected re-adoption when full re-hash on TECHO5 build change detects corruption")
	}
	if got, err := os.ReadFile(pryonDst); err != nil || string(got) != "fake-libpryon" {
		t.Fatalf("libpryon.so after build-change repair = %q (err=%v), want fake-libpryon", got, err)
	}
	m = readManifest(t)
	if m.TECHO5Build != "v1.6.71" || m.LastFullHashAt != now.Unix() {
		t.Fatalf("manifest after build-change repair = {build:%q last:%d}, want {v1.6.71 %d}",
			m.TECHO5Build, m.LastFullHashAt, now.Unix())
	}

	// Changing TECHO5Build when all files are intact refreshes manifest.json
	// without rewriting the adopted files.
	if err := os.Chtimes(pryonDst, past, past); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	cleanUpgrade, err := Adopt(Options{
		SystemDir:   sys,
		StoreDir:    store,
		Inspector:   insp,
		TECHO5Build: "v1.6.72",
		Now:         clock,
	})
	if err != nil {
		t.Fatalf("Adopt on clean TECHO5 build change failed: %v", err)
	}
	if !cleanUpgrade.UpToDate {
		t.Fatal("expected UpToDate=true when full re-hash on build change finds intact files")
	}
	if st, err := os.Stat(pryonDst); err != nil || !st.ModTime().Equal(past) {
		t.Fatalf("libpryon.so was rewritten on clean build-change re-hash (mtime=%v, err=%v)", st.ModTime(), err)
	}
	m = readManifest(t)
	if m.TECHO5Build != "v1.6.72" || m.LastFullHashAt != now.Unix() {
		t.Fatalf("manifest after clean build change = {build:%q last:%d}, want {v1.6.72 %d}",
			m.TECHO5Build, m.LastFullHashAt, now.Unix())
	}

	// After 7 days with intact files, full re-hash refreshes LastFullHashAt
	// without rewriting adopted files; a follow-up boot writes nothing.
	now = now.Add(7*24*time.Hour + time.Minute)
	weeklyClean, err := Adopt(Options{
		SystemDir:   sys,
		StoreDir:    store,
		Inspector:   insp,
		TECHO5Build: "v1.6.72",
		Now:         clock,
	})
	if err != nil {
		t.Fatalf("Adopt after 7 days failed: %v", err)
	}
	if !weeklyClean.UpToDate {
		t.Fatal("expected UpToDate=true on 7-day full re-hash with intact files")
	}
	if st, err := os.Stat(pryonDst); err != nil || !st.ModTime().Equal(past) {
		t.Fatalf("libpryon.so was rewritten on clean 7-day re-hash (mtime=%v, err=%v)", st.ModTime(), err)
	}
	m = readManifest(t)
	if m.LastFullHashAt != now.Unix() {
		t.Fatalf("last_full_hash_at after 7-day refresh = %d, want %d", m.LastFullHashAt, now.Unix())
	}

	if err := os.Chtimes(manifestPath, past, past); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	afterWeekly, err := Adopt(Options{
		SystemDir:   sys,
		StoreDir:    store,
		Inspector:   insp,
		TECHO5Build: "v1.6.72",
		Now:         clock,
	})
	if err != nil {
		t.Fatalf("follow-up Adopt after 7-day refresh failed: %v", err)
	}
	if !afterWeekly.UpToDate {
		t.Fatal("expected UpToDate=true on follow-up boot")
	}
	if st, err := os.Stat(manifestPath); err != nil || !st.ModTime().Equal(past) {
		t.Fatalf("manifest.json was rewritten on follow-up boot (mtime=%v, err=%v)", st.ModTime(), err)
	}

	// After 7 days with same-size/same-mtime corruption (matching the manifest's
	// recorded mtime so the fast path would otherwise skip hashing), full re-hash
	// catches the mismatch and re-adopts.
	var recordedMtime time.Time
	for _, f := range m.Files {
		if f.Path == "system/lib/libpryon.so" {
			recordedMtime = time.Unix(0, f.ModTimeUnix)
			break
		}
	}
	if recordedMtime.IsZero() {
		t.Fatal("manifest missing system/lib/libpryon.so mtime_unix")
	}
	corrupt := strings.Repeat("Y", len("fake-libpryon"))
	if err := os.WriteFile(pryonDst, []byte(corrupt), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(pryonDst, recordedMtime, recordedMtime); err != nil {
		t.Fatal(err)
	}

	now = now.Add(7*24*time.Hour + time.Minute)
	weeklyRepair, err := Adopt(Options{
		SystemDir:   sys,
		StoreDir:    store,
		Inspector:   insp,
		TECHO5Build: "v1.6.72",
		Now:         clock,
	})
	if err != nil {
		t.Fatalf("Adopt on 7-day corruption failed: %v", err)
	}
	if weeklyRepair.UpToDate {
		t.Fatal("expected re-adoption when 7-day full re-hash detects corruption")
	}
	if got, err := os.ReadFile(pryonDst); err != nil || string(got) != "fake-libpryon" {
		t.Fatalf("libpryon.so after 7-day repair = %q (err=%v), want fake-libpryon", got, err)
	}
}

func TestAdoptPreservesWantAcrossReplace(t *testing.T) {
	sys := makeFakeSystem(t, "NS6574/1000")
	writeFile(t, filepath.Join(sys, "local", "models", "keyword", "es-MX", "ALEXA", "pryon.manifest"), "es-MX-manifest")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Locales: []string{"es-MX"}, Inspector: insp}); err != nil {
		t.Fatalf("initial Adopt failed: %v", err)
	}
	if err := WriteWantLocales(store, "es-MX"); err != nil {
		t.Fatalf("WriteWantLocales failed: %v", err)
	}

	// Simulate a Fire OS OTA that forces stageAndReplace at boot: want must survive the swap.
	writeFile(t, filepath.Join(sys, "build.prop"), "ro.build.display.id=NS6575/8349\n")
	res, err := Adopt(Options{SystemDir: sys, StoreDir: store, Locales: []string{"es-MX"}, Inspector: insp})
	if err != nil {
		t.Fatalf("OTA Adopt failed: %v", err)
	}
	if res.UpToDate {
		t.Fatal("expected OTA re-adoption, got UpToDate=true")
	}

	wantPath := filepath.Join(store, DirName, WantName)
	got, err := os.ReadFile(wantPath)
	if err != nil || string(got) != "es-MX\n" {
		t.Fatalf("want after OTA swap = %q (err=%v), want %q", got, err, "es-MX\n")
	}
	st, err := os.Lstat(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0o644 {
		t.Fatalf("want mode after OTA swap = %v, want regular 0644", st.Mode())
	}

	// A symlink at want must not be followed or copied across a replace.
	outside := filepath.Join(t.TempDir(), "secret")
	writeFile(t, outside, "do-not-copy\n")
	if err := os.Remove(wantPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, wantPath); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sys, "build.prop"), "ro.build.display.id=NS6576/9000\n")
	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Locales: []string{"es-MX"}, Inspector: insp}); err != nil {
		t.Fatalf("second OTA Adopt failed: %v", err)
	}
	if _, err := os.Lstat(wantPath); !os.IsNotExist(err) {
		t.Fatalf("symlinked want should not be copied across replace (err=%v)", err)
	}
}

func TestAdoptRecordsAvailableLocales(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	writeFile(t, filepath.Join(sys, "local", "models", "keyword", "es-MX", "ALEXA", "pryon.manifest"), "es-MX-manifest")
	writeFile(t, filepath.Join(sys, "local", "models", "keyword", "es-US", "ALEXA", "pryon.manifest"), "es-US-manifest")
	// Non-ALEXA locale and escaping symlink must not appear in available_locales.
	writeFile(t, filepath.Join(sys, "local", "models", "keyword", "fr-FR", "ECHO", "pryon.manifest"), "echo-only")
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "ALEXA", "pryon.manifest"), "outside")
	if err := os.Symlink(outside, filepath.Join(sys, "local", "models", "keyword", "es-AR")); err != nil {
		t.Fatal(err)
	}

	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	res, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("Adopt failed: %v", err)
	}
	wantAvail := []string{"en-US", "es-MX", "es-US"}
	if !slices.Equal(res.AvailableLocales, wantAvail) {
		t.Fatalf("res.AvailableLocales = %v, want %v", res.AvailableLocales, wantAvail)
	}
	if !slices.Equal(res.Locales, []string{"en-US"}) {
		t.Fatalf("res.Locales = %v, want [en-US]", res.Locales)
	}

	manifestPath := filepath.Join(store, DirName, ManifestName)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.AvailableLocales, wantAvail) {
		t.Fatalf("manifest.AvailableLocales = %v, want %v", m.AvailableLocales, wantAvail)
	}

	// Tampering with available_locales must trigger re-adoption.
	m.AvailableLocales = []string{"en-US"}
	tampered, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	repaired, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("Adopt after available_locales tamper failed: %v", err)
	}
	if repaired.UpToDate {
		t.Fatal("expected re-adoption after available_locales tamper, got UpToDate=true")
	}
}

func TestAdoptLegacyManifestRefreshesAvailableLocalesInPlace(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	writeFile(t, filepath.Join(sys, "local", "models", "keyword", "es-MX", "ALEXA", "pryon.manifest"), "es-MX-manifest")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp}); err != nil {
		t.Fatalf("initial Adopt failed: %v", err)
	}

	manifestPath := filepath.Join(store, DirName, ManifestName)
	pryonDst := filepath.Join(store, DirName, "system", "lib", "libpryon.so")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	// Rewrite manifest to the pre-available_locales schema with a valid legacy hash.
	m.AvailableLocales = nil
	m.ManifestHash = computeManifestHash(m)
	legacy, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, legacy, 0o644); err != nil {
		t.Fatal(err)
	}

	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(pryonDst, past, past); err != nil {
		t.Fatal(err)
	}

	refreshed, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("legacy refresh Adopt failed: %v", err)
	}
	if !refreshed.UpToDate {
		t.Fatal("expected in-place manifest refresh (UpToDate=true), got full re-adoption")
	}
	if st, err := os.Stat(pryonDst); err != nil {
		t.Fatalf("stat libpryon.so after legacy refresh: %v", err)
	} else if !st.ModTime().Equal(past) {
		t.Fatalf("libpryon.so was rewritten on legacy manifest refresh (mtime=%v, want %v)", st.ModTime(), past)
	}

	raw, err = os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var after Manifest
	if err := json.Unmarshal(raw, &after); err != nil {
		t.Fatal(err)
	}
	wantAvail := []string{"en-US", "es-MX"}
	if !slices.Equal(after.AvailableLocales, wantAvail) {
		t.Fatalf("refreshed manifest.AvailableLocales = %v, want %v", after.AvailableLocales, wantAvail)
	}

	// Follow-up boot must perform zero writes.
	if err := os.Chtimes(manifestPath, past, past); err != nil {
		t.Fatal(err)
	}
	noop, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("follow-up Adopt failed: %v", err)
	}
	if !noop.UpToDate {
		t.Fatal("expected follow-up Adopt UpToDate=true")
	}
	if st, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("stat manifest.json after steady-state boot: %v", err)
	} else if !st.ModTime().Equal(past) {
		t.Fatalf("manifest.json rewritten on steady-state boot (mtime=%v, want %v)", st.ModTime(), past)
	}
}

func TestAdoptDropsMissingCacheAcrossReplace(t *testing.T) {
	sys := makeFakeSystem(t, "NS6574/1000")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp}); err != nil {
		t.Fatalf("initial Adopt failed: %v", err)
	}
	missingPath := filepath.Join(store, DirName, MissingName)
	writeFile(t, missingPath, `{"stamp":"NS6574/1000|en-US","locales":["fr-FR"]}`+"\n")

	writeFile(t, filepath.Join(sys, "build.prop"), "ro.build.display.id=NS6575/8349\n")
	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp}); err != nil {
		t.Fatalf("OTA Adopt failed: %v", err)
	}
	if _, err := os.Lstat(missingPath); !os.IsNotExist(err) {
		t.Fatalf("missing cache should be dropped across replace (err=%v)", err)
	}
}

func TestAdoptSanitizesAndBoundsBuildID(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	// Embed ANSI escape sequences, control chars, and > maxBuildIDBytes text.
	dirty := "\x1b[31mPS7500\x1b]0;pwn\x07/123\r\x00-" + strings.Repeat("A", 300)
	writeFile(t, filepath.Join(sys, "build.prop"), "ro.build.display.id="+dirty+"\n")

	res, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("Adopt failed: %v", err)
	}
	if len(res.BuildID) > maxBuildIDBytes {
		t.Fatalf("BuildID length = %d, want <= %d", len(res.BuildID), maxBuildIDBytes)
	}
	if strings.ContainsAny(res.BuildID, "\x1b\r\n\x00\x07") {
		t.Fatalf("BuildID retained control characters: %q", res.BuildID)
	}
	if !strings.HasPrefix(res.BuildID, "PS7500/123-") {
		t.Fatalf("BuildID = %q, want sanitized prefix PS7500/123-", res.BuildID)
	}
}

func TestAdoptRejectsOversizeBuildProp(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	big := "ro.build.display.id=NS6575/8349\n" + strings.Repeat("#", maxBuildPropBytes+1024)
	writeFile(t, filepath.Join(sys, "build.prop"), big)

	_, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("Adopt with oversize build.prop err = %v, want size limit error", err)
	}
}

func TestAdoptSerializesOnSharedStoreLock(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	// Hold the shared store lock externally before invoking Adopt.
	lockPath := filepath.Join(store, adoptLockName)
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		_ = lf.Close()
		t.Fatalf("flock: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
		done <- err
	}()

	select {
	case err := <-done:
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		_ = lf.Close()
		t.Fatalf("Adopt returned while store lock was held (err=%v)", err)
	case <-time.After(120 * time.Millisecond):
	}

	_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
	_ = lf.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Adopt failed after store lock release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Adopt did not finish after store lock was released")
	}
}

func TestAdoptContextCanceledBeforeWrite(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Adopt(Options{
		Ctx:       ctx,
		SystemDir: sys,
		StoreDir:  store,
		Inspector: insp,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Adopt with canceled ctx: got %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(filepath.Join(store, DirName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no vendor-wake dir written when canceled, statErr=%v", statErr)
	}
}

func TestAdoptBinaryHashesAndUnseenBuildFlag(t *testing.T) {
	sys := makeFakeSystem(t, "NS6575/8349")
	store := t.TempDir()
	insp := fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}

	sumHex := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	wantPryon := sumHex("fake-libpryon")
	wantLinker := sumHex("fake-arm32-linker")

	// First adoption of an unseen build succeeds (non-blocking) and flags UnseenBuild=true.
	first, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("first Adopt: %v", err)
	}
	if first.PryonSHA256 != wantPryon || first.LinkerSHA256 != wantLinker {
		t.Fatalf("first hashes = (%q, %q), want (%q, %q)", first.PryonSHA256, first.LinkerSHA256, wantPryon, wantLinker)
	}
	if !first.UnseenBuild {
		t.Fatal("expected first adoption of unseen binaries to set UnseenBuild=true")
	}

	// Re-adopting the same binaries sees them in the existing manifest -> UnseenBuild=false.
	second, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("second Adopt: %v", err)
	}
	if !second.UpToDate || second.UnseenBuild {
		t.Fatalf("second Adopt = %+v, want UpToDate=true UnseenBuild=false", second)
	}
	if second.PryonSHA256 != wantPryon || second.LinkerSHA256 != wantLinker {
		t.Fatalf("second hashes = (%q, %q), want (%q, %q)", second.PryonSHA256, second.LinkerSHA256, wantPryon, wantLinker)
	}

	// Changing libpryon.so triggers adoption with the new hash and UnseenBuild=true.
	writeFile(t, filepath.Join(sys, "lib", "libpryon.so"), "fake-libpryon-v2")
	writeFile(t, filepath.Join(sys, "build.prop"), "ro.build.display.id=NS6575/9000\n")
	wantPryonV2 := sumHex("fake-libpryon-v2")

	third, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: insp})
	if err != nil {
		t.Fatalf("third Adopt: %v", err)
	}
	if third.PryonSHA256 != wantPryonV2 || !third.UnseenBuild {
		t.Fatalf("third Adopt = %+v, want PryonSHA256=%q UnseenBuild=true", third, wantPryonV2)
	}

	// When the binary pair is listed in knownPryonBuilds, even a fresh store reports UnseenBuild=false.
	pair := BinaryPair{PryonSHA256: wantPryonV2, LinkerSHA256: wantLinker}
	knownPryonBuilds[pair] = true
	t.Cleanup(func() { delete(knownPryonBuilds, pair) })

	knownRes, err := Adopt(Options{SystemDir: sys, StoreDir: t.TempDir(), Inspector: insp})
	if err != nil {
		t.Fatalf("known build Adopt: %v", err)
	}
	if knownRes.UnseenBuild {
		t.Fatalf("expected known build to set UnseenBuild=false, got %+v", knownRes)
	}
}
