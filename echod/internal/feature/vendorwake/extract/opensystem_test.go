package extract

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func padToBlockSize(raw []byte, blkSz int) []byte {
	rem := len(raw) % blkSz
	if rem == 0 {
		return raw
	}
	out := make([]byte, len(raw)+(blkSz-rem))
	copy(out, raw)
	return out
}

func buildZipWithModes(t testing.TB, entries []struct {
	name   string
	mode   fs.FileMode
	method uint16
	data   []byte
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:   e.name,
			Method: e.method,
		}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("CreateHeader %q: %v", e.name, err)
		}
		if len(e.data) > 0 {
			if _, err := w.Write(e.data); err != nil {
				t.Fatalf("Write %q: %v", e.name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	return buf.Bytes()
}

func verifyOpenSystemTestdataFiles(t *testing.T, fsys FS, manifest map[string]string, checkAbsLinker bool) {
	t.Helper()
	for _, rel := range []string{
		"build.prop",
		"bin/linker",
		"lib/libpryon.so",
		"lib/libfoo.so",
		"local/models/keyword/en-US/ALEXA.bin",
	} {
		wantHash, ok := manifest["./system/"+rel]
		if !ok {
			t.Fatalf("manifest missing ./system/%s", rel)
		}
		gotHash, _ := readFileSHA256(t, fsys, rel)
		if gotHash != wantHash {
			t.Fatalf("sha256(%q) = %s, want %s", rel, gotHash, wantHash)
		}
	}

	// Relative symlink inside lib/ works identically across SAR and non-SAR trees.
	gotBar, _ := readFileSHA256(t, fsys, "lib/libbar.so")
	if want := manifest["./system/lib/libfoo.so"]; gotBar != want {
		t.Fatalf("sha256(lib/libbar.so) = %s, want %s", gotBar, want)
	}

	if checkAbsLinker {
		gotAbs, _ := readFileSHA256(t, fsys, "bin/linker_abs")
		if want := manifest["./system/bin/linker"]; gotAbs != want {
			t.Fatalf("sha256(bin/linker_abs) = %s, want %s", gotAbs, want)
		}
	}
}

func TestOpenSystemContainers(t *testing.T) {
	manifest := loadManifest(t)
	ext4Raw := loadGzipTestImage(t, "ext4-4k.img.gz")
	ext2Raw := loadGzipTestImage(t, "ext2-1k-indirect.img.gz")
	ext4SARRaw := loadGzipTestImage(t, "ext4-sar.img.gz")
	squashGzRaw := loadGzipTestImage(t, "squashfs-gzip.img.gz")
	squashXzRaw := loadGzipTestImage(t, "squashfs-xz.img.gz")
	twrpGzRaw := twrpTestReadFile(t, "twrp-system.tar.gz")
	twrpPlainRaw := twrpTestGunzip(t, twrpGzRaw)

	sparseExt4 := sparseTestFromRaw(t, ext4Raw, 4096)
	sparseExt4SAR := sparseTestFromRaw(t, ext4SARRaw, 4096)
	sparseSquash := sparseTestFromRaw(t, padToBlockSize(squashGzRaw, 4096), 4096)

	payloadExt4 := payloadTestFromExt4(t, ext4Raw)
	payloadSAR := payloadTestFromExt4(t, ext4SARRaw)
	payloadZip := zipTestBuild(t, "", []zipTestEntry{
		{name: "META-INF/com/android/metadata", method: zip.Deflate, data: []byte("ota-type=AB\npre-device=athena\npost-build-incremental=9001\n")},
		{name: "payload.bin", method: zip.Store, data: payloadSAR},
	})

	tlRaw, newDatRaw := blockOTATestBuild(t, ext4Raw, 4)
	blockZipRaw := zipTestBuild(t, "", []zipTestEntry{
		{name: "META-INF/com/android/metadata", method: zip.Deflate, data: []byte("ota-type=BLOCK\npre-device=cronos\n")},
		{name: "system.transfer.list", method: zip.Deflate, data: []byte(tlRaw)},
		{name: "system.new.dat", method: zip.Store, data: newDatRaw},
	})

	tlSAR, newDatSAR := blockOTATestBuild(t, ext4SARRaw, 4)
	blockZipBrotliSAR := zipTestBuild(t, "", []zipTestEntry{
		{name: "META-INF/com/android/metadata", method: zip.Deflate, data: []byte("ota-type=BLOCK\npre-device=athena\n")},
		{name: "system.transfer.list", method: zip.Deflate, data: []byte(tlSAR)},
		{name: "system.new.dat.br", method: zip.Store, data: blockOTATestCompressBrotli(t, newDatSAR)},
	})

	tlSquash, newDatSquash := blockOTATestBuild(t, padToBlockSize(squashGzRaw, 4096), 4)
	blockZipBrotliSquash := zipTestBuild(t, "", []zipTestEntry{
		{name: "system.transfer.list", method: zip.Deflate, data: []byte(tlSquash)},
		{name: "system.new.dat.br", method: zip.Store, data: blockOTATestCompressBrotli(t, newDatSquash)},
	})

	cases := []struct {
		name           string
		data           []byte
		wantKind       SourceKind
		wantSAR        bool
		checkAbsLinker bool
	}{
		{name: "raw-ext4", data: ext4Raw, wantKind: SourceRawExt4, wantSAR: false},
		{name: "raw-ext2-1k", data: ext2Raw, wantKind: SourceRawExt4, wantSAR: false},
		{name: "raw-ext4-sar", data: ext4SARRaw, wantKind: SourceRawExt4, wantSAR: true, checkAbsLinker: true},
		{name: "raw-squashfs-gzip", data: squashGzRaw, wantKind: SourceRawSquashFS, wantSAR: false},
		{name: "raw-squashfs-xz", data: squashXzRaw, wantKind: SourceRawSquashFS, wantSAR: false},
		{name: "sparse-ext4", data: sparseExt4, wantKind: SourceSparseExt4, wantSAR: false},
		{name: "sparse-ext4-sar", data: sparseExt4SAR, wantKind: SourceSparseExt4, wantSAR: true, checkAbsLinker: true},
		{name: "sparse-squashfs", data: sparseSquash, wantKind: SourceSparseSquash, wantSAR: false},
		{name: "payload-standalone-ext4", data: payloadExt4, wantKind: SourcePayload, wantSAR: false},
		{name: "payload-standalone-sar", data: payloadSAR, wantKind: SourcePayload, wantSAR: true, checkAbsLinker: true},
		{name: "ota-zip-payload-sar", data: payloadZip, wantKind: SourcePayloadZip, wantSAR: true, checkAbsLinker: true},
		{name: "ota-zip-block-raw", data: blockZipRaw, wantKind: SourceBlockOTA, wantSAR: false},
		{name: "ota-zip-block-brotli-sar", data: blockZipBrotliSAR, wantKind: SourceBlockOTA, wantSAR: true, checkAbsLinker: true},
		{name: "ota-zip-block-brotli-squashfs", data: blockZipBrotliSquash, wantKind: SourceBlockOTA, wantSAR: false},
		{name: "twrp-tar-gzip", data: twrpGzRaw, wantKind: SourceTWRPTar, wantSAR: true, checkAbsLinker: true},
		{name: "twrp-tar-plain", data: twrpPlainRaw, wantKind: SourceTWRPTar, wantSAR: true, checkAbsLinker: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fsys, info, err := OpenSystem(bytes.NewReader(tc.data), int64(len(tc.data)), DefaultLimits(), nil)
			if err != nil {
				t.Fatalf("OpenSystem(%s): %v", tc.name, err)
			}
			if info.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", info.Kind, tc.wantKind)
			}
			if info.SystemRoot != tc.wantSAR {
				t.Errorf("SystemRoot = %v, want %v", info.SystemRoot, tc.wantSAR)
			}
			if info.Incremental {
				t.Errorf("Incremental = true, want false")
			}
			verifyOpenSystemTestdataFiles(t, fsys, manifest, tc.checkAbsLinker)
		})
	}

	t.Run("twrp-stream-via-open-callback", func(t *testing.T) {
		fsys, info, err := OpenSystem(nil, 0, DefaultLimits(), func(string) (io.Reader, error) {
			return bytes.NewReader(twrpGzRaw), nil
		})
		if err != nil {
			t.Fatalf("OpenSystem(stream): %v", err)
		}
		if info.Kind != SourceTWRPTar || !info.SystemRoot {
			t.Fatalf("info = %+v, want kind=%q SystemRoot=true", info, SourceTWRPTar)
		}
		verifyOpenSystemTestdataFiles(t, fsys, manifest, true)
	})

	t.Run("file-based-ota-zip-sar", func(t *testing.T) {
		zdata := buildZipWithModes(t, []struct {
			name   string
			mode   fs.FileMode
			method uint16
			data   []byte
		}{
			{
				name:   "META-INF/com/android/metadata",
				method: zip.Deflate,
				data:   []byte("ota-type=FILE\npre-device=fallback_dev\npost-build=fp/from/meta\n"),
			},
			{
				name:   "system/build.prop",
				method: zip.Deflate,
				data:   []byte("ro.product.device=athena\nro.build.version.incremental=12345\nro.build.display.id=PS7654/12345\n"),
			},
			{
				name:   "system/bin/linker",
				method: zip.Deflate,
				data:   []byte("linker-bytes"),
			},
			{
				name:   "system/bin/linker_abs",
				mode:   fs.ModeSymlink | 0o777,
				method: zip.Store,
				data:   []byte("/system/bin/linker"),
			},
		})

		fsys, info, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
		if err != nil {
			t.Fatalf("OpenSystem(file-zip): %v", err)
		}
		if info.Kind != SourceFileZip || !info.SystemRoot {
			t.Fatalf("info = %+v, want kind=%q SystemRoot=true", info, SourceFileZip)
		}
		if info.Device != "athena" || info.Build != "12345" || info.DisplayID != "PS7654/12345" || info.Fingerprint != "fp/from/meta" {
			t.Fatalf("unexpected info: %+v", info)
		}
		if info.OTADevice != "fallback_dev" {
			t.Fatalf("OTADevice = %q, want the metadata's pre-device", info.OTADevice)
		}
		// build.prop says athena but the update itself targets another device: refused.
		if err := CheckBoard(info, "athena"); !errors.Is(err, ErrWrongBoard) {
			t.Fatalf("CheckBoard(athena) = %v, want ErrWrongBoard (pre-device names another device)", err)
		}
		rc, err := fsys.Open("bin/linker_abs")
		if err != nil {
			t.Fatalf("Open(bin/linker_abs): %v", err)
		}
		got, err := io.ReadAll(rc)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if string(got) != "linker-bytes" {
			t.Fatalf("bin/linker_abs = %q, want %q", got, "linker-bytes")
		}
	})
}

func TestOpenSystemTWRPNarrowClosureFallback(t *testing.T) {
	// Build a TWRP tar whose lib/ contains a large unrelated library (32 KiB) alongside small
	// Pryon libs, then set MaxMetadata below the full lib/ size so OpenSystem falls back to the
	// narrow DT_NEEDED closure pass.
	libDep := stageTestBuildARM32ELF(nil, 0)
	libPryon := stageTestBuildARM32ELF([]string{"libdep.so"}, 0)
	bigUnused := bytes.Repeat([]byte("A"), 32<<10)

	tarBytes := twrpTestBuildTar(t, []struct {
		hdr  tar.Header
		body []byte
	}{
		{hdr: tar.Header{Name: "system/build.prop", Mode: 0o644}, body: []byte("ro.product.device=cronos\nro.build.display.id=PS7000/1\n")},
		{hdr: tar.Header{Name: "system/bin/linker", Mode: 0o755}, body: stageTestBuildARM32ELF(nil, 0)},
		{hdr: tar.Header{Name: "system/lib/libpryon.so", Mode: 0o644}, body: libPryon},
		{hdr: tar.Header{Name: "system/lib/libdep.so", Mode: 0o644}, body: libDep},
		{hdr: tar.Header{Name: "system/lib/libunused_huge.so", Mode: 0o644}, body: bigUnused},
		{hdr: tar.Header{Name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", Mode: 0o644}, body: []byte("manifest")},
	}, true)

	lim := DefaultLimits()
	lim.MaxMetadata = 20 << 10 // too small for 32 KiB unused lib, plenty for Pryon closure

	fsys, info, err := OpenSystem(bytes.NewReader(tarBytes), int64(len(tarBytes)), lim, nil)
	if err != nil {
		t.Fatalf("OpenSystem narrow fallback failed: %v", err)
	}
	if info.Kind != SourceTWRPTar || info.Device != "cronos" || !info.SystemRoot {
		t.Fatalf("unexpected info: %+v", info)
	}
	if _, err := fsys.Open("lib/libdep.so"); err != nil {
		t.Fatalf("expected lib/libdep.so retained via closure: %v", err)
	}
	if _, err := fsys.Lstat("lib/libunused_huge.so"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected huge unused lib skipped, got err = %v", err)
	}
}

// The narrow pass keeps the libraries a model set may open, and does without them when they don't fit.
func TestOpenSystemTWRPNarrowModelLibraries(t *testing.T) {
	const lib = "lib/libtvm_modelops_ww_v5_cnet.so"
	for name, tc := range map[string]struct {
		size int
		kept bool
	}{"fits": {0, true}, "too large": {18 << 10, false}} {
		t.Run(name, func(t *testing.T) {
			tarBytes := twrpTestBuildTar(t, []struct {
				hdr  tar.Header
				body []byte
			}{
				{hdr: tar.Header{Name: "system/build.prop", Mode: 0o644}, body: []byte("ro.product.device=cronos\nro.build.display.id=PS7000/1\n")},
				{hdr: tar.Header{Name: "system/bin/linker", Mode: 0o755}, body: stageTestBuildARM32ELF(nil, 0)},
				{hdr: tar.Header{Name: "system/lib/libpryon.so", Mode: 0o644}, body: stageTestBuildARM32ELF([]string{"libdep.so"}, 0)},
				{hdr: tar.Header{Name: "system/lib/libdep.so", Mode: 0o644}, body: stageTestBuildARM32ELF(nil, 0)},
				{hdr: tar.Header{Name: "system/lib/libm.so", Mode: 0o644}, body: stageTestBuildARM32ELF(nil, 0)},
				{hdr: tar.Header{Name: "system/" + lib, Mode: 0o644}, body: stageTestBuildARM32ELF([]string{"libm.so"}, tc.size)},
				{hdr: tar.Header{Name: "system/lib/libunused_huge.so", Mode: 0o644}, body: bytes.Repeat([]byte("A"), 32<<10)},
				{hdr: tar.Header{Name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", Mode: 0o644}, body: []byte("manifest")},
			}, true)
			lim := DefaultLimits()
			lim.MaxMetadata = 20 << 10
			fsys, _, err := OpenSystem(bytes.NewReader(tarBytes), int64(len(tarBytes)), lim, nil)
			if err != nil {
				t.Fatal(err)
			}
			dst := t.TempDir()
			if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{lib, "lib/libm.so"} {
				if _, err := os.Stat(filepath.Join(dst, f)); (err == nil) != tc.kept {
					t.Errorf("%s: %v, want it kept: %v", f, err, tc.kept)
				}
			}
			if _, err := os.Stat(filepath.Join(dst, "lib/libdep.so")); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestOpenSystemBuildPropPrecedence(t *testing.T) {
	t.Run("fallback to ro.build.product and display id", func(t *testing.T) {
		tarBytes := twrpTestBuildTar(t, []struct {
			hdr  tar.Header
			body []byte
		}{
			{
				hdr:  tar.Header{Name: "build.prop", Mode: 0o644},
				body: []byte("# comment\nro.build.product=biscuit_puffin\nro.build.display.id=NS6575/8349\nro.build.fingerprint=amzn/biscuit_puffin:7.1\n"),
			},
		}, false)

		_, info, err := OpenSystem(bytes.NewReader(tarBytes), int64(len(tarBytes)), DefaultLimits(), nil)
		if err != nil {
			t.Fatalf("OpenSystem: %v", err)
		}
		if info.Device != "biscuit_puffin" {
			t.Errorf("Device = %q, want biscuit_puffin", info.Device)
		}
		if info.Build != "NS6575/8349" || info.DisplayID != "NS6575/8349" {
			t.Errorf("Build=%q DisplayID=%q, want NS6575/8349", info.Build, info.DisplayID)
		}
		if info.Fingerprint != "amzn/biscuit_puffin:7.1" {
			t.Errorf("Fingerprint = %q", info.Fingerprint)
		}
		if err := CheckBoard(info, "biscuit"); err != nil {
			t.Errorf("CheckBoard(biscuit): %v", err)
		}
	})
}

func TestOpenSystemIncrementalOTARefused(t *testing.T) {
	ext4Raw := loadGzipTestImage(t, "ext4-4k.img.gz")
	tlValid, datValid := blockOTATestBuild(t, ext4Raw, 4)

	cases := []struct {
		name string
		data []byte
	}{
		{
			name: "metadata ota-type=INCREMENTAL",
			data: zipTestBuild(t, "", []zipTestEntry{
				{name: "META-INF/com/android/metadata", method: zip.Deflate, data: []byte("ota-type=INCREMENTAL\npre-device=athena\n")},
				{name: "system.transfer.list", method: zip.Deflate, data: []byte(tlValid)},
				{name: "system.new.dat", method: zip.Store, data: datValid},
			}),
		},
		{
			name: "metadata ota-type=DELTA",
			data: zipTestBuild(t, "", []zipTestEntry{
				{name: "META-INF/com/android/metadata", method: zip.Deflate, data: []byte("ota-type=DELTA\npre-device=cronos\n")},
				{name: "system/build.prop", method: zip.Deflate, data: []byte("ro.product.device=cronos\n")},
			}),
		},
		{
			name: "standalone payload with SOURCE_COPY delta op",
			data: payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name:       "system",
					hasNewSize: true,
					newSize:    4096,
					ops: []payloadTestOp{
						{
							opType:  4, // SOURCE_COPY
							hasType: true,
							extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
						},
					},
				},
			}),
		},
		{
			name: "ota zip payload with SOURCE_BSDIFF delta op",
			data: zipTestBuild(t, "", []zipTestEntry{
				{
					name:   "payload.bin",
					method: zip.Store,
					data: payloadTestBuild(4096, nil, []payloadTestPart{
						{
							name:       "system",
							hasNewSize: true,
							newSize:    4096,
							ops: []payloadTestOp{
								{
									opType:  5, // SOURCE_BSDIFF
									hasType: true,
									extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
								},
							},
						},
					}),
				},
			}),
		},
		{
			name: "block OTA transfer list with bsdiff command",
			data: zipTestBuild(t, "", []zipTestEntry{
				{name: "system.transfer.list", method: zip.Deflate, data: []byte("4\n1\n0\n0\nbsdiff 0 100 hash1 hash2 2,0,1 1 2,0,1\n")},
				{name: "system.new.dat", method: zip.Store, data: make([]byte, 4096)},
			}),
		},
		{
			name: "block OTA missing system.new.dat (patch only)",
			data: zipTestBuild(t, "", []zipTestEntry{
				{name: "system.transfer.list", method: zip.Deflate, data: []byte(tlValid)},
				{name: "system.patch.dat", method: zip.Store, data: []byte("patch-bytes")},
			}),
		},
		{
			name: "block OTA zero new ranges",
			data: zipTestBuild(t, "", []zipTestEntry{
				{name: "system.transfer.list", method: zip.Deflate, data: []byte("4\n0\n0\n0\nerase 2,0,4\n")},
				{name: "system.new.dat", method: zip.Store, data: []byte("nonempty")},
			}),
		},
		{
			name: "file zip with patch dir and no build.prop",
			data: zipTestBuild(t, "", []zipTestEntry{
				{name: "patch/system/lib/libpryon.so.p", method: zip.Deflate, data: []byte("patch")},
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, info, err := OpenSystem(bytes.NewReader(tc.data), int64(len(tc.data)), DefaultLimits(), nil)
			if !errors.Is(err, ErrIncremental) {
				t.Fatalf("err = %v, want ErrIncremental", err)
			}
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("err = %v, want ErrUnsupported", err)
			}
			if !info.Incremental {
				t.Fatalf("expected info.Incremental = true, got false")
			}
		})
	}
}

func TestOpenSystemUnsupportedAndCorrupt(t *testing.T) {
	t.Run("EROFS refused", func(t *testing.T) {
		buf := make([]byte, 4096)
		binary.LittleEndian.PutUint32(buf[1024:1028], openSystemEROFSMagic)
		_, _, err := OpenSystem(bytes.NewReader(buf), int64(len(buf)), DefaultLimits(), nil)
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("EROFS err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("big-endian squashfs refused", func(t *testing.T) {
		buf := make([]byte, 4096)
		copy(buf[0:4], "sqsh")
		_, _, err := OpenSystem(bytes.NewReader(buf), int64(len(buf)), DefaultLimits(), nil)
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("sqsh err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("encrypted backup refused", func(t *testing.T) {
		buf := append([]byte("Salted__"), make([]byte, 64)...)
		_, _, err := OpenSystem(bytes.NewReader(buf), int64(len(buf)), DefaultLimits(), nil)
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("encrypted err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("nil source", func(t *testing.T) {
		_, _, err := OpenSystem(nil, 0, DefaultLimits(), nil)
		if !errors.Is(err, ErrFormat) {
			t.Fatalf("nil source err = %v, want ErrFormat", err)
		}
	})

	t.Run("zero size", func(t *testing.T) {
		_, _, err := OpenSystem(bytes.NewReader(nil), 0, DefaultLimits(), nil)
		if !errors.Is(err, ErrFormat) {
			t.Fatalf("zero size err = %v, want ErrFormat", err)
		}
	})

	t.Run("unrecognized bytes", func(t *testing.T) {
		buf := bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, 1024)
		_, _, err := OpenSystem(bytes.NewReader(buf), int64(len(buf)), DefaultLimits(), nil)
		if !errors.Is(err, ErrFormat) {
			t.Fatalf("garbage err = %v, want ErrFormat", err)
		}
	})

	t.Run("unrelated zip refused", func(t *testing.T) {
		zdata := zipTestBuild(t, "", []zipTestEntry{
			{name: "README.txt", method: zip.Deflate, data: []byte("hello")},
		})
		_, _, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
		if !errors.Is(err, ErrFormat) {
			t.Fatalf("unrelated zip err = %v, want ErrFormat", err)
		}
	})

	t.Run("file zip path traversal refused", func(t *testing.T) {
		zdata := zipTestBuild(t, "", []zipTestEntry{
			{name: "system/build.prop", method: zip.Deflate, data: []byte("ro.product.device=athena\n")},
			{name: "system/../../evil.txt", method: zip.Deflate, data: []byte("nope")},
		})
		_, _, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
		if !errors.Is(err, ErrFormat) {
			t.Fatalf("zip traversal err = %v, want ErrFormat", err)
		}
	})

	t.Run("negative limit refused", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxReadBytes = -1
		buf := make([]byte, 4096)
		_, _, err := OpenSystem(bytes.NewReader(buf), int64(len(buf)), lim, nil)
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("negative limit err = %v, want ErrLimit", err)
		}
	})

	t.Run("MaxReadBytes enforced", func(t *testing.T) {
		ext4Raw := loadGzipTestImage(t, "ext4-4k.img.gz")
		lim := DefaultLimits()
		lim.MaxReadBytes = 512
		_, _, err := OpenSystem(bytes.NewReader(ext4Raw), int64(len(ext4Raw)), lim, nil)
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("MaxReadBytes err = %v, want ErrLimit", err)
		}
	})
}

func TestOpenSystemSARSymlinkContainment(t *testing.T) {
	zdata := buildZipWithModes(t, []struct {
		name   string
		mode   fs.FileMode
		method uint16
		data   []byte
	}{
		{name: "secret.txt", method: zip.Deflate, data: []byte("outside-system")},
		{name: "system/build.prop", method: zip.Deflate, data: []byte("ro.product.device=athena\n")},
		{name: "system/bin/linker", method: zip.Deflate, data: []byte("real-linker")},
		{name: "system/bin/linker_abs", mode: fs.ModeSymlink | 0o777, method: zip.Store, data: []byte("/system/bin/linker")},
		{name: "system/lib/escape_rel.so", mode: fs.ModeSymlink | 0o777, method: zip.Store, data: []byte("../../secret.txt")},
		{name: "system/lib/escape_abs.so", mode: fs.ModeSymlink | 0o777, method: zip.Store, data: []byte("/secret.txt")},
		{name: "system/lib/escape_sys_dotdot.so", mode: fs.ModeSymlink | 0o777, method: zip.Store, data: []byte("/system/../../secret.txt")},
	})

	fsys, info, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
	if err != nil {
		t.Fatalf("OpenSystem: %v", err)
	}
	if !info.SystemRoot {
		t.Fatalf("expected SystemRoot = true")
	}

	// Valid absolute symlink pointing inside /system succeeds.
	rc, err := fsys.Open("bin/linker_abs")
	if err != nil {
		t.Fatalf("Open(bin/linker_abs): %v", err)
	}
	got, err := io.ReadAll(rc)
	if err != nil || string(got) != "real-linker" {
		t.Fatalf("bin/linker_abs = %q, err=%v", got, err)
	}

	// Direct traversal and symlink escapes out of system/ must all fail with ErrFormat.
	for _, p := range []string{
		"../secret.txt",
		"lib/../../secret.txt",
		"lib/escape_rel.so",
		"lib/escape_abs.so",
		"lib/escape_sys_dotdot.so",
	} {
		if _, err := fsys.Open(p); !errors.Is(err, ErrFormat) {
			t.Errorf("Open(%q) err = %v, want ErrFormat", p, err)
		}
	}
}
