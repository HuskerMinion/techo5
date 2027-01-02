//go:build linux

package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
	"golang.org/x/sys/unix"
)

const (
	testHelperExtractArg            = "--test-helper-extract"
	testHelperExtractInheritedFDArg = "--test-helper-extract-inherited-fds"
	testHelperMappingNamesArg       = "--test-helper-mapping-names"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 2 {
		switch os.Args[1] {
		case testHelperExtractArg:
			if err := runExtract(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "vendorwake-exec extract: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case testHelperMappingNamesArg:
			if err := runTestHelperMappingNames(); err != nil {
				fmt.Fprintf(os.Stderr, "vendorwake-exec mapping-names helper: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case testHelperExtractInheritedFDArg:
			if err := runTestHelperExtractInheritedFDs(); err != nil {
				fmt.Fprintf(os.Stderr, "vendorwake-exec extract inherited-fds helper: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// buildMinimalARM32ELF builds a minimal valid 32-bit little-endian ARM ELF
// shared object with real .dynstr and .dynamic DT_NEEDED entries.
func buildMinimalARM32ELF(needed []string) []byte {
	const (
		ehdrSize = 52
		shdrSize = 40
	)
	var dynstr bytes.Buffer
	dynstr.WriteByte(0)
	var neededOffs []uint32
	for _, name := range needed {
		neededOffs = append(neededOffs, uint32(dynstr.Len()))
		dynstr.WriteString(name)
		dynstr.WriteByte(0)
	}
	var shstr bytes.Buffer
	shstr.WriteByte(0)
	dynstrName := uint32(shstr.Len())
	shstr.WriteString(".dynstr\x00")
	dynamicName := uint32(shstr.Len())
	shstr.WriteString(".dynamic\x00")
	shstrName := uint32(shstr.Len())
	shstr.WriteString(".shstrtab\x00")

	var dynamic bytes.Buffer
	for _, off := range neededOffs {
		_ = binary.Write(&dynamic, binary.LittleEndian, uint32(1)) // DT_NEEDED
		_ = binary.Write(&dynamic, binary.LittleEndian, off)
	}
	_ = binary.Write(&dynamic, binary.LittleEndian, uint32(0)) // DT_NULL
	_ = binary.Write(&dynamic, binary.LittleEndian, uint32(0))

	dynstrOff := uint32(ehdrSize)
	dynamicOff := dynstrOff + uint32(dynstr.Len())
	for dynamicOff%4 != 0 {
		dynstr.WriteByte(0)
		dynamicOff++
	}
	shstrOff := dynamicOff + uint32(dynamic.Len())
	shoff := shstrOff + uint32(shstr.Len())
	for shoff%4 != 0 {
		shstr.WriteByte(0)
		shoff++
	}

	var out bytes.Buffer
	// ELF32 little-endian ARM ET_DYN header (52 bytes).
	out.Write([]byte{0x7f, 'E', 'L', 'F', 1, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	_ = binary.Write(&out, binary.LittleEndian, uint16(3))  // ET_DYN
	_ = binary.Write(&out, binary.LittleEndian, uint16(40)) // EM_ARM
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))  // EV_CURRENT
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))  // e_entry
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))  // e_phoff
	_ = binary.Write(&out, binary.LittleEndian, shoff)      // e_shoff
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))  // e_flags
	_ = binary.Write(&out, binary.LittleEndian, uint16(ehdrSize))
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // e_phentsize
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // e_phnum
	_ = binary.Write(&out, binary.LittleEndian, uint16(shdrSize))
	_ = binary.Write(&out, binary.LittleEndian, uint16(4)) // e_shnum
	_ = binary.Write(&out, binary.LittleEndian, uint16(3)) // e_shstrndx

	out.Write(dynstr.Bytes())
	out.Write(dynamic.Bytes())
	out.Write(shstr.Bytes())

	writeShdr := func(name, typ, off, size, link, entsize uint32) {
		_ = binary.Write(&out, binary.LittleEndian, name)
		_ = binary.Write(&out, binary.LittleEndian, typ)
		_ = binary.Write(&out, binary.LittleEndian, uint32(0))
		_ = binary.Write(&out, binary.LittleEndian, uint32(0))
		_ = binary.Write(&out, binary.LittleEndian, off)
		_ = binary.Write(&out, binary.LittleEndian, size)
		_ = binary.Write(&out, binary.LittleEndian, link)
		_ = binary.Write(&out, binary.LittleEndian, uint32(0))
		_ = binary.Write(&out, binary.LittleEndian, uint32(4))
		_ = binary.Write(&out, binary.LittleEndian, entsize)
	}
	writeShdr(0, 0, 0, 0, 0, 0)                                        // SHT_NULL
	writeShdr(dynstrName, 3, dynstrOff, uint32(dynstr.Len()), 0, 0)    // SHT_STRTAB
	writeShdr(dynamicName, 6, dynamicOff, uint32(dynamic.Len()), 1, 8) // SHT_DYNAMIC -> .dynstr
	writeShdr(shstrName, 3, shstrOff, uint32(shstr.Len()), 0, 0)       // SHT_STRTAB
	return out.Bytes()
}

func buildSyntheticFireOSTar(t *testing.T, board string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)

	addFile := func(name string, body []byte) {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatalf("tar write %s: %v", name, err)
		}
	}

	buildProp := fmt.Sprintf("ro.product.device=%s\nro.build.version.incremental=561179520\n", board)
	addFile("META-INF/com/android/metadata", []byte("ota-type=FILE\npre-device="+board+"\n"))
	addFile("system/build.prop", []byte(buildProp))
	addFile("system/bin/linker", []byte("FAKE-LINKER"))
	addFile("system/lib/libpryon.so", buildMinimalARM32ELF([]string{"libhelper.so"}))
	addFile("system/lib/libhelper.so", buildMinimalARM32ELF(nil))
	addFile("system/local/models/keyword/en-US/ALEXA/pryon.manifest", []byte("manifest-v1"))
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	return buf.Bytes()
}

func buildSyntheticFireOSZip(t *testing.T, board string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	addFile := func(name string, body []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}

	buildProp := fmt.Sprintf("ro.product.device=%s\nro.build.version.incremental=7500999\n", board)
	addFile("META-INF/com/android/metadata", []byte("ota-type=FILE\npre-device="+board+"\n"))
	addFile("system/build.prop", []byte(buildProp))
	addFile("system/bin/linker", []byte("FAKE-LINKER"))
	addFile("system/lib/libpryon.so", buildMinimalARM32ELF([]string{"libhelper.so"}))
	addFile("system/lib/libhelper.so", buildMinimalARM32ELF(nil))
	addFile("system/local/models/keyword/en-US/ALEXA/pryon.manifest", []byte("manifest-zip"))
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestExtractRefusesToParseWhenConfinementFails(t *testing.T) {
	// Non-empty rootDir fails confinement in production mode even when run as root,
	// and omitting --test-unprivileged also fails confinement immediately when non-root.
	badRoot := filepath.Join(t.TempDir(), "nonempty-root")
	if err := os.MkdirAll(badRoot, 0o755); err != nil {
		t.Fatalf("mkdir badRoot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badRoot, "stale"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write stale: %v", err)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	proc, err := sandbox.StartExtractProcess(sandbox.ExtractStartConfig{
		ExecPath:       self,
		Args:           []string{testHelperExtractArg}, // production mode: NO --test-unprivileged
		TestSkipVerify: true,
	})
	if err != nil {
		t.Fatalf("StartExtractProcess: %v", err)
	}
	defer proc.Kill()

	if err := extractproto.WriteInit(proc.Range(), extractproto.Init{
		FileSize:         4096,
		Board:            "biscuit",
		RootDir:          badRoot,
		UID:              sandbox.ExtractUID,
		GID:              sandbox.ExtractGID,
		ParentPID:        os.Getpid(),
		MemoryLimitBytes: int64(sandbox.ExtractMemoryLimitBytes),
	}); err != nil {
		t.Fatalf("WriteInit: %v", err)
	}

	var rangeCalls atomic.Int64
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- extractproto.ServeRanges(context.Background(), proc.Range(), bytes.NewReader(make([]byte, 4096)), 4096, func(n int64) {
			rangeCalls.Add(1)
		})
	}()

	outBytes, _ := io.ReadAll(proc.Output())
	<-srvDone
	waitErr := proc.Wait()

	if waitErr == nil {
		t.Fatalf("expected child to exit non-zero when confinement fails in production mode")
	}
	if rangeCalls.Load() != 0 {
		t.Fatalf("child issued %d range requests despite failed confinement", rangeCalls.Load())
	}
	if len(outBytes) != 0 {
		t.Fatalf("child emitted %d output bytes despite failed confinement", len(outBytes))
	}
}

func TestExtractSubprocessEndToEnd(t *testing.T) {
	cases := []struct {
		name         string
		board        string
		wantBuild    string
		wantManifest string
		buildImage   func(*testing.T) []byte
	}{
		{
			name:         "tar",
			board:        "biscuit",
			wantBuild:    "561179520",
			wantManifest: "manifest-v1",
			buildImage:   func(t *testing.T) []byte { return buildSyntheticFireOSTar(t, "biscuit") },
		},
		{
			name:         "zip",
			board:        "cronos",
			wantBuild:    "7500999",
			wantManifest: "manifest-zip",
			buildImage:   func(t *testing.T) []byte { return buildSyntheticFireOSZip(t, "cronos") },
		},
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			img := tc.buildImage(t)
			rootDir := filepath.Join(t.TempDir(), "extract-root")
			args := []string{testHelperExtractArg}
			if os.Geteuid() != 0 {
				args = append(args, "--test-unprivileged")
			} else if err := sandbox.PrepareExtractRoot(rootDir); err != nil {
				t.Fatalf("PrepareExtractRoot: %v", err)
			}

			proc, err := sandbox.StartExtractProcess(sandbox.ExtractStartConfig{
				ExecPath:       self,
				Args:           args,
				TestSkipVerify: true,
			})
			if err != nil {
				t.Fatalf("StartExtractProcess: %v", err)
			}
			defer proc.Kill()

			if err := extractproto.WriteInit(proc.Range(), extractproto.Init{
				FileSize:  int64(len(img)),
				Board:     tc.board,
				Locales:   []string{"en-US"},
				RootDir:   rootDir,
				ParentPID: os.Getpid(),
			}); err != nil {
				t.Fatalf("WriteInit: %v", err)
			}

			srvErrCh := make(chan error, 1)
			go func() {
				srvErrCh <- extractproto.ServeRanges(context.Background(), proc.Range(), bytes.NewReader(img), int64(len(img)), nil)
			}()

			stageDir := filepath.Join(t.TempDir(), "stage")
			res, err := extractproto.ReceiveAndStage(proc.Output(), stageDir, nil)
			if err != nil {
				proc.Kill()
				<-srvErrCh
				_ = proc.Wait()
				t.Fatalf("ReceiveAndStage: %v (stderr head: %s | stderr tail: %s)", err, proc.StderrHead(), proc.StderrTail())
			}
			// Wait for ServeRanges EOF before proc.Wait() closes the parent fd.
			if srvErr := <-srvErrCh; srvErr != nil {
				_ = proc.Wait()
				t.Fatalf("ServeRanges: %v (stderr head: %s | stderr tail: %s)", srvErr, proc.StderrHead(), proc.StderrTail())
			}
			if err := proc.Wait(); err != nil {
				t.Fatalf("child exited with error: %v (stderr head: %s | stderr tail: %s)", err, proc.StderrHead(), proc.StderrTail())
			}

			if res.End.ErrKind != extractproto.ErrKindOK {
				t.Fatalf("unexpected End error: %+v", res.End)
			}
			if res.Header.Device != tc.board || res.Header.Build != tc.wantBuild {
				t.Fatalf("unexpected Header: %+v", res.Header)
			}
			if res.Files != 5 || res.Libs != 2 || res.ModelFiles != 1 {
				t.Fatalf("unexpected staged counts: %+v", res)
			}
			gotManifest, err := os.ReadFile(filepath.Join(stageDir, "local/models/keyword/en-US/ALEXA/pryon.manifest"))
			if err != nil || string(gotManifest) != tc.wantManifest {
				t.Fatalf("staged manifest = %q, err=%v", gotManifest, err)
			}
		})
	}
}

type slowFirstReadAt struct {
	r       io.ReaderAt
	delay   time.Duration
	delayed atomic.Bool
	asked   chan struct{} // closed at the first read, when not nil
}

func (s *slowFirstReadAt) ReadAt(p []byte, off int64) (int, error) {
	if s.delayed.CompareAndSwap(false, true) {
		if s.asked != nil {
			close(s.asked)
		}
		time.Sleep(s.delay)
	}
	return s.r.ReadAt(p, off)
}

func TestExtractKeepalivePreventsSlowOpenSystemTimeout(t *testing.T) {
	oldInterval := extractKeepaliveInterval
	extractKeepaliveInterval = 25 * time.Millisecond
	t.Cleanup(func() { extractKeepaliveInterval = oldInterval })

	img := buildSyntheticFireOSTar(t, "biscuit")
	slowSrc := &slowFirstReadAt{
		r:     bytes.NewReader(img),
		delay: 600 * time.Millisecond, // > 2x the 250ms ReceiveAndStage idle timeout
	}

	parentRange, childRange := net.Pipe()
	defer parentRange.Close()
	outR, outW := net.Pipe()
	defer outR.Close()

	srvErrCh := make(chan error, 1)
	go func() {
		srvErrCh <- extractproto.ServeRanges(context.Background(), parentRange, slowSrc, int64(len(img)), nil)
	}()

	childErrCh, childDone := make(chan error, 1), make(chan struct{})
	// It reads extractKeepaliveInterval, which is put back once the test is over, failed or not.
	t.Cleanup(func() { <-childDone })
	go func() {
		defer close(childDone)
		defer outW.Close()
		defer childRange.Close()
		childErrCh <- runExtractConfined(childRange, outW, extractproto.Init{
			FileSize: int64(len(img)),
			Board:    "biscuit",
			Locales:  []string{"en-US"},
		})
	}()

	stageDir := filepath.Join(t.TempDir(), "stage")
	res, err := extractproto.ReceiveAndStageWithTimeouts(outR, stageDir, nil, 250*time.Millisecond, 1500*time.Millisecond)
	if err != nil {
		t.Fatalf("ReceiveAndStageWithTimeouts failed despite child keepalives: %v", err)
	}
	if err := <-childErrCh; err != nil {
		t.Fatalf("runExtractConfined: %v", err)
	}
	if err := <-srvErrCh; err != nil {
		t.Fatalf("ServeRanges: %v", err)
	}
	if res.End.ErrKind != extractproto.ErrKindOK || res.Files != 5 {
		t.Fatalf("unexpected stage result: %+v", res)
	}
}

func runTestHelperExtractInheritedFDs() error {
	// Verify inherited leaked fds 5 (eventfd) and 6 (eventpoll) arrived open
	// without FD_CLOEXEC, and register fd 5 on fd 6.
	for _, tc := range []struct {
		fd     int
		target string
	}{
		{5, "anon_inode:[eventfd]"},
		{6, "anon_inode:[eventpoll]"},
	} {
		flags, err := unix.FcntlInt(uintptr(tc.fd), unix.F_GETFD, 0)
		if err != nil {
			return fmt.Errorf("pre-confine F_GETFD fd %d: %w", tc.fd, err)
		}
		if flags&unix.FD_CLOEXEC != 0 {
			return fmt.Errorf("pre-confine fd %d unexpectedly has FD_CLOEXEC", tc.fd)
		}
		got, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", tc.fd))
		if err != nil || got != tc.target {
			return fmt.Errorf("pre-confine fd %d target = %q (err=%v), want %q", tc.fd, got, err, tc.target)
		}
	}
	if err := unix.EpollCtl(6, unix.EPOLL_CTL_ADD, 5, &unix.EpollEvent{
		Events: unix.EPOLLIN,
		Fd:     5,
	}); err != nil {
		return fmt.Errorf("pre-confine epoll_ctl add inherited fd 5: %w", err)
	}

	// Also open an extra CLOEXEC eventfd and CLOEXEC eventpoll watching it,
	// proving closeOtherFDs closes extra CLOEXEC netpoll-typed fds too.
	extraEventFD, err := unix.Eventfd(0, unix.EFD_CLOEXEC)
	if err != nil {
		return fmt.Errorf("open extra CLOEXEC eventfd: %w", err)
	}
	extraEpollFD, err := unix.EpollCreate1(unix.EPOLL_CLOEXEC)
	if err != nil {
		return fmt.Errorf("open extra CLOEXEC eventpoll: %w", err)
	}
	if err := unix.EpollCtl(extraEpollFD, unix.EPOLL_CTL_ADD, extraEventFD, &unix.EpollEvent{
		Events: unix.EPOLLIN,
		Fd:     int32(extraEventFD),
	}); err != nil {
		return fmt.Errorf("epoll_ctl add extra CLOEXEC eventfd: %w", err)
	}

	initMsg, err := extractproto.ReadInit(rawFDReader{fd: sandbox.ExtractRangeFD})
	if err != nil {
		return fmt.Errorf("read init frame: %w", err)
	}

	rootDir := initMsg.RootDir
	if rootDir == "" {
		rootDir = sandbox.DefaultExtractRootDir
	}
	uid := initMsg.UID
	if uid == 0 {
		uid = sandbox.ExtractUID
	}
	gid := initMsg.GID
	if gid == 0 {
		gid = sandbox.ExtractGID
	}
	memLimit := uint64(initMsg.MemoryLimitBytes)
	if memLimit == 0 {
		memLimit = sandbox.ExtractMemoryLimitBytes
	}

	unpriv := os.Geteuid() != 0
	if err := sandbox.ConfineExtract(sandbox.ExtractSandboxConfig{
		RootDir:          rootDir,
		UID:              uid,
		GID:              gid,
		ParentPID:        initMsg.ParentPID,
		MemoryLimitBytes: memLimit,
		TestUnprivileged: unpriv,
	}); err != nil {
		return fmt.Errorf("confinement failed: %w", err)
	}

	if unpriv {
		// Every leaked inherited and extra CLOEXEC eventfd/eventpoll must be
		// closed (EBADF), and at most 2 CLOEXEC runtime netpoll fds may survive
		// above fd 4 (proving dirFD and the probe pipe are closed as well).
		mustBeClosed := []int{5, 6, extraEventFD, extraEpollFD}
		for _, fd := range mustBeClosed {
			if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
				return fmt.Errorf("leaked fd %d survived ConfineExtract (F_GETFD err=%v, want EBADF)", fd, err)
			}
		}
		var surviving []int
		maxScan := 128
		if extraEpollFD+32 > maxScan {
			maxScan = extraEpollFD + 32
		}
		for fd := 5; fd <= maxScan; fd++ {
			flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			if errors.Is(err, unix.EBADF) {
				continue
			}
			if err != nil {
				return fmt.Errorf("post-confine F_GETFD fd %d: %w", fd, err)
			}
			if flags&unix.FD_CLOEXEC == 0 {
				return fmt.Errorf("post-confine surviving fd %d lacks FD_CLOEXEC", fd)
			}
			surviving = append(surviving, fd)
		}
		if len(surviving) == 0 || len(surviving) > 2 {
			return fmt.Errorf("post-confine surviving fds above 4 = %v (want 1 or 2 runtime netpoll fds only)", surviving)
		}
	}

	// Many times shorter than the parent's 3 s idle timeout, and long enough that the slow read stays well
	// under the 96 keepalives a stream may have.
	extractKeepaliveInterval = 150 * time.Millisecond

	rangeFile := os.NewFile(uintptr(sandbox.ExtractRangeFD), "extract-range")
	if rangeFile == nil {
		return errors.New("missing range channel on fd 3")
	}
	defer rangeFile.Close()

	outFile := os.NewFile(uintptr(sandbox.ExtractOutFD), "extract-out")
	if outFile == nil {
		return errors.New("missing output stream on fd 4")
	}
	defer outFile.Close()

	return runExtractConfined(rangeFile, outFile, initMsg)
}

func TestExtractSubprocessClosesInheritedAndExtraNetpollFDs(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	img := buildSyntheticFireOSTar(t, "biscuit")
	slowSrc := &slowFirstReadAt{
		r:     bytes.NewReader(img),
		delay: 6500 * time.Millisecond, // > 2x the 3 s idle timeout below
		asked: make(chan struct{}),
	}

	rootDir := filepath.Join(t.TempDir(), "extract-root")
	if os.Geteuid() == 0 {
		if err := sandbox.PrepareExtractRoot(rootDir); err != nil {
			t.Fatalf("PrepareExtractRoot: %v", err)
		}
	}

	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	if err := unix.SetNonblock(fds[0], true); err != nil {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
		t.Fatalf("SetNonblock: %v", err)
	}
	parentRange := os.NewFile(uintptr(fds[0]), "extract-range-parent")
	defer parentRange.Close()
	childRange := os.NewFile(uintptr(fds[1]), "extract-range-child")

	outR, outW, err := os.Pipe()
	if err != nil {
		_ = childRange.Close()
		t.Fatalf("os.Pipe: %v", err)
	}
	defer outR.Close()
	if err := outR.SetReadDeadline(time.Time{}); err != nil {
		_ = childRange.Close()
		_ = outW.Close()
		t.Fatalf("outR must support SetReadDeadline for idle timeout enforcement: %v", err)
	}

	leakedEventFD, err := unix.Eventfd(0, unix.EFD_CLOEXEC)
	if err != nil {
		_ = childRange.Close()
		_ = outW.Close()
		t.Fatalf("Eventfd: %v", err)
	}
	leakedEventFile := os.NewFile(uintptr(leakedEventFD), "leaked-eventfd")

	leakedEpollFD, err := unix.EpollCreate1(unix.EPOLL_CLOEXEC)
	if err != nil {
		_ = childRange.Close()
		_ = outW.Close()
		_ = leakedEventFile.Close()
		t.Fatalf("EpollCreate1: %v", err)
	}
	leakedEpollFile := os.NewFile(uintptr(leakedEpollFD), "leaked-epoll")

	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		_ = childRange.Close()
		_ = outW.Close()
		_ = leakedEventFile.Close()
		_ = leakedEpollFile.Close()
		t.Fatalf("open %s: %v", os.DevNull, err)
	}

	var stderr bytes.Buffer
	cmd := exec.Command(self, testHelperExtractInheritedFDArg)
	cmd.Env = []string{}
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = &stderr
	// fd 3 = childRange, fd 4 = outW, fd 5 = leakedEventFile, fd 6 = leakedEpollFile.
	cmd.ExtraFiles = []*os.File{childRange, outW, leakedEventFile, leakedEpollFile}

	if err := cmd.Start(); err != nil {
		_ = childRange.Close()
		_ = outW.Close()
		_ = leakedEventFile.Close()
		_ = leakedEpollFile.Close()
		_ = devNull.Close()
		t.Fatalf("cmd.Start: %v", err)
	}
	_ = childRange.Close()
	_ = outW.Close()
	_ = leakedEventFile.Close()
	_ = leakedEpollFile.Close()
	_ = devNull.Close()

	waitDone := false
	t.Cleanup(func() {
		if !waitDone && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	if err := extractproto.WriteInit(parentRange, extractproto.Init{
		FileSize:  int64(len(img)),
		Board:     "biscuit",
		Locales:   []string{"en-US"},
		RootDir:   rootDir,
		ParentPID: os.Getpid(),
	}); err != nil {
		t.Fatalf("WriteInit: %v", err)
	}

	srvErrCh := make(chan error, 1)
	go func() {
		srvErrCh <- extractproto.ServeRanges(context.Background(), parentRange, slowSrc, int64(len(img)), nil)
	}()

	// The idle timeout is for a child at work: starting one and confining it takes a busy machine seconds,
	// so the clock starts at its first read, which is the slow one.
	select {
	case <-slowSrc.asked:
	case srvErr := <-srvErrCh:
		_ = cmd.Wait()
		waitDone = true
		t.Fatalf("the child ended before it read: %v (stderr: %s)", srvErr, stderr.String())
	case <-time.After(time.Minute):
		t.Fatal("the child did not start reading")
	}
	stageDir := filepath.Join(t.TempDir(), "stage")
	res, err := extractproto.ReceiveAndStageWithTimeouts(outR, stageDir, nil, 3*time.Second, 10*time.Second)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = parentRange.Close()
		<-srvErrCh
		_ = cmd.Wait()
		waitDone = true
		t.Fatalf("ReceiveAndStageWithTimeouts: %v (stderr: %s)", err, stderr.String())
	}
	if srvErr := <-srvErrCh; srvErr != nil {
		_ = cmd.Wait()
		waitDone = true
		t.Fatalf("ServeRanges: %v (stderr: %s)", srvErr, stderr.String())
	}
	waitErr := cmd.Wait()
	waitDone = true
	if waitErr != nil {
		t.Fatalf("child exited with error: %v (stderr: %s)", waitErr, stderr.String())
	}
	if res.End.ErrKind != extractproto.ErrKindOK || res.Files != 5 {
		t.Fatalf("unexpected stage result: %+v (stderr: %s)", res, stderr.String())
	}
}

func TestRunAdoptPrintsHashesAndUnseenWarning(t *testing.T) {
	sys := t.TempDir()
	writeFile := func(rel string, data []byte) {
		t.Helper()
		full := filepath.Join(sys, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	writeFile("build.prop", []byte("ro.product.device=biscuit\nro.build.display.id=TEST-BUILD\n"))
	writeFile("bin/linker", buildMinimalARM32ELF(nil))
	writeFile("lib/libpryon.so", buildMinimalARM32ELF(nil))
	writeFile("local/models/keyword/en-US/ALEXA/pryon.manifest", []byte("manifest"))

	store := t.TempDir()
	var out bytes.Buffer
	if err := runAdopt([]string{"--system", sys, "--store", store, "--dry-run"}, &out); err != nil {
		t.Fatalf("runAdopt: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"vendor-wake: dry-run (would adopt):",
		"pryon_sha256 ",
		"linker_sha256 ",
		"vendor-wake: warning: libpryon.so/linker build not seen before",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("runAdopt stdout missing %q:\n%s", want, got)
		}
	}
}
