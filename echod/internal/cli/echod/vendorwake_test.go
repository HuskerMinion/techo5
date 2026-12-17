package echod

import (
	"archive/tar"
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/rangefeed"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/upload"
)

const testCLIToken = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

type sliceRangeTransport struct {
	data []byte
}

func (s *sliceRangeTransport) Request(ctx context.Context, off, n int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if off < 0 || n < 0 || off+n > int64(len(s.data)) {
		return nil, rangefeed.ErrFormat
	}
	out := make([]byte, n)
	copy(out, s.data[off:off+n])
	return out, nil
}

func cliTestARM32ELF(needed []string) []byte {
	const (
		ehdrSize = 52
		shdrSize = 40
	)
	shstrtab := []byte("\x00.dynstr\x00.dynamic\x00.shstrtab\x00")

	var dynstr bytes.Buffer
	dynstr.WriteByte(0)
	offsets := make([]uint32, len(needed))
	for i, name := range needed {
		offsets[i] = uint32(dynstr.Len())
		dynstr.WriteString(name)
		dynstr.WriteByte(0)
	}

	var dynamic bytes.Buffer
	var dynEntry [8]byte
	for _, off := range offsets {
		binary.LittleEndian.PutUint32(dynEntry[0:4], uint32(elf.DT_NEEDED))
		binary.LittleEndian.PutUint32(dynEntry[4:8], off)
		dynamic.Write(dynEntry[:])
	}
	clear(dynEntry[:])
	dynamic.Write(dynEntry[:])

	dynstrOff := ehdrSize
	dynamicOff := (dynstrOff + dynstr.Len() + 3) &^ 3
	shstrOff := dynamicOff + dynamic.Len()
	shoff := (shstrOff + len(shstrtab) + 3) &^ 3
	totalSize := shoff + 4*shdrSize

	buf := make([]byte, totalSize)
	copy(buf[0:4], "\x7fELF")
	buf[elf.EI_CLASS] = byte(elf.ELFCLASS32)
	buf[elf.EI_DATA] = byte(elf.ELFDATA2LSB)
	buf[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	binary.LittleEndian.PutUint16(buf[16:18], uint16(elf.ET_DYN))
	binary.LittleEndian.PutUint16(buf[18:20], uint16(elf.EM_ARM))
	binary.LittleEndian.PutUint32(buf[20:24], uint32(elf.EV_CURRENT))
	binary.LittleEndian.PutUint32(buf[32:36], uint32(shoff))
	binary.LittleEndian.PutUint16(buf[40:42], ehdrSize)
	binary.LittleEndian.PutUint16(buf[46:48], shdrSize)
	binary.LittleEndian.PutUint16(buf[48:50], 4)
	binary.LittleEndian.PutUint16(buf[50:52], 3)

	copy(buf[dynstrOff:], dynstr.Bytes())
	copy(buf[dynamicOff:], dynamic.Bytes())
	copy(buf[shstrOff:], shstrtab)

	writeShdr := func(idx int, nameOff, shType, shOff, shSize, shLink, shAlign, shEntSize uint32) {
		p := buf[shoff+idx*shdrSize:]
		binary.LittleEndian.PutUint32(p[0:4], nameOff)
		binary.LittleEndian.PutUint32(p[4:8], shType)
		binary.LittleEndian.PutUint32(p[16:20], shOff)
		binary.LittleEndian.PutUint32(p[20:24], shSize)
		binary.LittleEndian.PutUint32(p[24:28], shLink)
		binary.LittleEndian.PutUint32(p[32:36], shAlign)
		binary.LittleEndian.PutUint32(p[36:40], shEntSize)
	}

	writeShdr(1, 1, uint32(elf.SHT_STRTAB), uint32(dynstrOff), uint32(dynstr.Len()), 0, 1, 0)
	writeShdr(2, 9, uint32(elf.SHT_DYNAMIC), uint32(dynamicOff), uint32(dynamic.Len()), 1, 4, 8)
	writeShdr(3, 18, uint32(elf.SHT_STRTAB), uint32(shstrOff), uint32(len(shstrtab)), 0, 1, 0)
	return buf
}

func cliTestSystemTar(t *testing.T, board string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	entries := []struct {
		name string
		mode int64
		data []byte
	}{
		{
			name: "system/build.prop",
			mode: 0o644,
			data: []byte("ro.product.device=" + board + "\nro.build.version.incremental=757417080\nro.build.display.id=PS7574.1.7080N\n"),
		},
		{name: "system/bin/linker", mode: 0o755, data: cliTestARM32ELF(nil)},
		{name: "system/lib/libc.so", mode: 0o644, data: cliTestARM32ELF(nil)},
		{name: "system/lib/libpryon.so", mode: 0o644, data: cliTestARM32ELF([]string{"libc.so"})},
		{name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", mode: 0o644, data: []byte("model-en-US\n")},
	}
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     e.mode,
			Size:     int64(len(e.data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar WriteHeader %q: %v", e.name, err)
		}
		if _, err := tw.Write(e.data); err != nil {
			t.Fatalf("tar Write %q: %v", e.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	return buf.Bytes()
}

func TestVendorWakeAdoptCmdNoPryon(t *testing.T) {
	sys := t.TempDir()
	store := t.TempDir()

	var out bytes.Buffer
	cmd := newVendorWakeAdoptCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--system", sys, "--store", store})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("vendor-wake-adopt failed when Pryon is absent: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "no Pryon in this firmware" {
		t.Errorf("stdout = %q, want %q", got, "no Pryon in this firmware")
	}
}

func TestVendorWakeExecCmdRemoved(t *testing.T) {
	tools := newToolsCmd()
	for _, sub := range tools.Commands() {
		if sub.Name() == "vendor-wake-exec" {
			t.Fatalf("tools still registers hidden vendor-wake-exec subcommand; it must live only in cmd/vendorwake-exec")
		}
	}
}

func TestVendorWakeTestCmdRequiresRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}

	cmd := newVendorWakeTestCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--store", t.TempDir(), "--wav", "/nonexistent.wav"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("vendor-wake-test as non-root err = %v, want root required error", err)
	}
}

func TestToolsVendorWakeAdoptFlags(t *testing.T) {
	tools := newToolsCmd()
	sub, _, err := tools.Find([]string{"vendor-wake", "adopt"})
	if err != nil || sub == nil || sub.Name() != "adopt" {
		t.Fatalf("tools vendor-wake adopt not registered: sub=%v err=%v", sub, err)
	}
	for _, name := range []string{"from-url", "from-url-file", "via-ssh-tunnel", "store", "board", "locales"} {
		if sub.Flags().Lookup(name) == nil {
			t.Errorf("tools vendor-wake adopt missing flag --%s", name)
		}
	}
	if got := sub.Flags().Lookup("store").DefValue; got != vendorwake.StoreDir {
		t.Errorf("--store default = %q, want %q", got, vendorwake.StoreDir)
	}

	// Missing required --from-url fails flag validation.
	t.Run("missing from-url", func(t *testing.T) {
		cmd := newToolsCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{"vendor-wake", "adopt", "--board", "athena", "--store", t.TempDir()})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "from-url") {
			t.Fatalf("missing --from-url err = %v, want required flag error", err)
		}
	})

	// Public IP, loopback, and missing token path are refused by real OpenHTTP validation.
	t.Run("public IP refused", func(t *testing.T) {
		cmd := newToolsCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{
			"vendor-wake", "adopt",
			"--board", "athena",
			"--store", t.TempDir(),
			"--from-url", "http://198.51.100.10:8080/" + testCLIToken + "/p21-system.img",
		})
		if err := cmd.Execute(); !errors.Is(err, rangefeed.ErrUnsupported) {
			t.Fatalf("public IP err = %v, want rangefeed.ErrUnsupported", err)
		}
	})

	t.Run("missing token path refused", func(t *testing.T) {
		cmd := newToolsCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{
			"vendor-wake", "adopt",
			"--board", "athena",
			"--store", t.TempDir(),
			"--via-ssh-tunnel",
			"--from-url", "http://127.0.0.1:8080/p21-system.img",
		})
		if err := cmd.Execute(); !errors.Is(err, rangefeed.ErrFormat) {
			t.Fatalf("missing token err = %v, want rangefeed.ErrFormat", err)
		}
	})

	t.Run("loopback refused without via-ssh-tunnel", func(t *testing.T) {
		cmd := newToolsCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{
			"vendor-wake", "adopt",
			"--board", "athena",
			"--store", t.TempDir(),
			"--from-url", "http://127.0.0.1:45678/" + testCLIToken + "/p21-system.img",
		})
		if err := cmd.Execute(); !errors.Is(err, rangefeed.ErrUnsupported) {
			t.Fatalf("loopback without flag err = %v, want rangefeed.ErrUnsupported", err)
		}
	})

	t.Run("from-url-file rejects loose permissions", func(t *testing.T) {
		urlFile := filepath.Join(t.TempDir(), "url.txt")
		if err := os.WriteFile(urlFile, []byte("http://127.0.0.1:45678/"+testCLIToken+"/p21-system.img\n"), 0o644); err != nil {
			t.Fatalf("write url file: %v", err)
		}
		if err := os.Chmod(urlFile, 0o644); err != nil {
			t.Fatalf("chmod url file: %v", err)
		}
		cmd := newToolsCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{
			"vendor-wake", "adopt",
			"--board", "athena",
			"--store", t.TempDir(),
			"--via-ssh-tunnel",
			"--from-url-file", urlFile,
		})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "0600") {
			t.Fatalf("loose url file err = %v, want 0600 permission error", err)
		}
	})

	t.Run("both from-url and from-url-file refused", func(t *testing.T) {
		cmd := newToolsCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{
			"vendor-wake", "adopt",
			"--board", "athena",
			"--store", t.TempDir(),
			"--from-url", "-",
			"--from-url-file", "/nonexistent",
		})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "both") {
			t.Fatalf("both flags err = %v, want mutually exclusive error", err)
		}
	})

	t.Run("unsupported board refused", func(t *testing.T) {
		cmd := newToolsCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{
			"vendor-wake", "adopt",
			"--board", "skylight",
			"--store", t.TempDir(),
			"--via-ssh-tunnel",
			"--from-url", "http://127.0.0.1:8080/" + testCLIToken + "/p21-system.img",
		})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "unsupported board") {
			t.Fatalf("unsupported board err = %v, want unsupported board error", err)
		}
	})
}

func newTestVendorWakeStore(t *testing.T) string {
	t.Helper()
	if vendorwake.StoreDir == "" {
		t.Skip("vendor-wake adopt is not supported on panel builds")
	}
	dir := t.TempDir()
	// Dot builds require .techo5-store; Show and Spot builds check that the store
	// directory's parent exists. Creating the marker satisfies both.
	if err := os.WriteFile(filepath.Join(dir, ".techo5-store"), []byte("1\n"), 0o644); err != nil {
		t.Fatalf("write store marker: %v", err)
	}
	return dir
}

func TestToolsVendorWakeAdoptEndToEndAndBusy(t *testing.T) {
	setupCLITestExtractor(t)
	stagingRoot := filepath.Join(t.TempDir(), "vw-stage")
	oldStaging := upload.StagingRoot
	oldOpen := openVendorWakeURL
	oldBoard := vendorWakeBoard
	t.Cleanup(func() {
		upload.StagingRoot = oldStaging
		openVendorWakeURL = oldOpen
		vendorWakeBoard = oldBoard
	})
	upload.StagingRoot = stagingRoot
	vendorWakeBoard = func() string { return "athena" }

	img := cliTestSystemTar(t, "athena")
	wantURL := "http://127.0.0.1:45678/" + testCLIToken + "/p21-system.img"
	var gotURL string
	var gotAllowLoopback bool
	openVendorWakeURL = func(ctx context.Context, rawURL string, allowLoopback bool) (*rangefeed.Job, func(), error) {
		if err := rangefeed.ValidateHTTPURLWithLoopback(rawURL, allowLoopback); err != nil {
			return nil, nil, err
		}
		gotURL = rawURL
		gotAllowLoopback = allowLoopback
		src, err := rangefeed.NewSource(ctx, &sliceRangeTransport{data: img}, int64(len(img)), rangefeed.Options{
			BlockSize: 4096,
		})
		if err != nil {
			return nil, nil, err
		}
		return &rangefeed.Job{
			Name:   "p21-system.img",
			Size:   int64(len(img)),
			Source: src,
		}, func() {}, nil
	}

	// Refuse when another job holds the cross-process lock (e.g. setup page active).
	t.Run("refuses while setup page job is active", func(t *testing.T) {
		store := t.TempDir()
		lockFile, err := os.OpenFile(stagingRoot+".lock", os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatalf("open lock file: %v", err)
		}
		if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = lockFile.Close()
			t.Fatalf("flock: %v", err)
		}
		defer func() {
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			_ = lockFile.Close()
		}()

		var out bytes.Buffer
		cmd := newToolsCmd()
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{"vendor-wake", "adopt", "--via-ssh-tunnel", "--from-url", wantURL, "--store", store})

		err = cmd.Execute()
		if !errors.Is(err, upload.ErrBusy) {
			t.Fatalf("busy err = %v, want upload.ErrBusy", err)
		}
		if vendorwake.Adopted(store, "en-US") {
			t.Error("store should remain empty when busy")
		}
	})

	// Successful adoption prints progress lines and installs files into --store.
	t.Run("adopts from URL with progress output", func(t *testing.T) {
		store := newTestVendorWakeStore(t)
		var out bytes.Buffer
		cmd := newToolsCmd()
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{"vendor-wake", "adopt", "--via-ssh-tunnel", "--from-url", wantURL, "--store", store})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("vendor-wake adopt failed: %v\noutput:\n%s", err, out.String())
		}
		if gotURL != wantURL {
			t.Errorf("opened URL = %q, want %q", gotURL, wantURL)
		}
		if !vendorwake.Adopted(store, "en-US") {
			t.Error("vendorwake.Adopted(store, en-US) = false after adopt")
		}
		stdout := out.String()
		for _, want := range []string{"Checking the file", "athena", "Copying the engine files", "Done.", "vendor-wake: adopted", "pryon_sha256=", "linker_sha256=", "not seen before"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout missing %q:\n%s", want, stdout)
			}
		}

		// Re-adopting the same binaries into the same store no longer emits the unseen-build warning.
		out.Reset()
		cmd2 := newToolsCmd()
		cmd2.SetOut(&out)
		cmd2.SetErr(&out)
		cmd2.SilenceUsage = true
		cmd2.SilenceErrors = true
		cmd2.SetArgs([]string{"vendor-wake", "adopt", "--via-ssh-tunnel", "--from-url", wantURL, "--store", store})
		if err := cmd2.Execute(); err != nil {
			t.Fatalf("repeat vendor-wake adopt failed: %v\noutput:\n%s", err, out.String())
		}
		if strings.Contains(out.String(), "not seen before") {
			t.Errorf("repeat adopt unexpectedly flagged unseen build:\n%s", out.String())
		}
	})

	t.Run("adopts loopback URL from stdin with via-ssh-tunnel", func(t *testing.T) {
		store := newTestVendorWakeStore(t)
		tunnelURL := "http://127.0.0.1:45678/" + testCLIToken + "/p21-system.img"
		var out bytes.Buffer
		cmd := newToolsCmd()
		cmd.SetIn(strings.NewReader(tunnelURL + "\n"))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{"vendor-wake", "adopt", "--via-ssh-tunnel", "--from-url", "-", "--store", store})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("vendor-wake adopt --via-ssh-tunnel --from-url - failed: %v\noutput:\n%s", err, out.String())
		}
		if gotURL != tunnelURL || !gotAllowLoopback {
			t.Errorf("opened (%q, allowLoopback=%v), want (%q, true)", gotURL, gotAllowLoopback, tunnelURL)
		}
		if !vendorwake.Adopted(store, "en-US") {
			t.Error("vendorwake.Adopted(store, en-US) = false after tunnel adopt")
		}
	})

	t.Run("adopts loopback URL from 0600 file with via-ssh-tunnel", func(t *testing.T) {
		store := newTestVendorWakeStore(t)
		tunnelURL := "http://127.0.0.1:45679/" + testCLIToken + "/p21-system.img"
		urlFile := filepath.Join(t.TempDir(), "url.txt")
		if err := os.WriteFile(urlFile, []byte(tunnelURL+"\n"), 0o600); err != nil {
			t.Fatalf("write url file: %v", err)
		}
		var out bytes.Buffer
		cmd := newToolsCmd()
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{"vendor-wake", "adopt", "--via-ssh-tunnel", "--from-url-file", urlFile, "--store", store})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("vendor-wake adopt --via-ssh-tunnel --from-url-file failed: %v\noutput:\n%s", err, out.String())
		}
		if gotURL != tunnelURL || !gotAllowLoopback {
			t.Errorf("opened (%q, allowLoopback=%v), want (%q, true)", gotURL, gotAllowLoopback, tunnelURL)
		}
		if !vendorwake.Adopted(store, "en-US") {
			t.Error("vendorwake.Adopted(store, en-US) = false after file adopt")
		}
	})
}
