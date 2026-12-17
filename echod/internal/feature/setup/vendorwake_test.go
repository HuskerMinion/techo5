package setup

import (
	"archive/tar"
	"bytes"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/upload"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func signInSession(t *testing.T, f *Feature) *http.Cookie {
	t.Helper()
	f.Open()
	c := ask(t, f)
	f.button(buttons.Event{Name: buttons.Action, Kind: buttons.Tap})
	if !f.letIn(c.Value) {
		t.Fatal("session was not signed in after button press")
	}
	return c
}

func vendorWakeWSURL(baseURL string) string {
	return "ws" + strings.TrimPrefix(baseURL, "http") + "/setup/vendor-wake/upload"
}

func dialVendorWake(srv *httptest.Server, cookie *http.Cookie, origin string) (*websocket.Conn, *http.Response, error) {
	hdr := http.Header{}
	if cookie != nil {
		hdr.Set("Cookie", cookie.Name+"="+cookie.Value)
	}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	return websocket.DefaultDialer.Dial(vendorWakeWSURL(srv.URL), hdr)
}

// vendorWakeServer serves f for a test and, when the test ends, waits for every handler it started
// to return before the test's other cleanups run (overrideVendorWakeHooks puts the package hooks back
// in one registered earlier, so it runs after this). httptest.Server.Close does not wait for a
// handler whose connection was taken over for a WebSocket, so an upload handler could otherwise still
// be reading the hooks, or running a job against the test's staging folder, as they are put back.
func vendorWakeServer(t *testing.T, f *Feature) *httptest.Server {
	t.Helper()
	var running sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		running.Add(1)
		defer running.Done()
		f.serve(w, r)
	}))
	t.Cleanup(func() {
		srv.Close() // no new request starts; one not taken over is waited for here
		done := make(chan struct{})
		go func() { running.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("a vendor-wake upload handler was still running 30 s after its test ended")
		}
	})
	return srv
}

func newTestVendorWakeStore(t *testing.T) string {
	t.Helper()
	if vendorwake.StoreDir == "" {
		t.Skip("vendor-wake upload is not supported on panel builds")
	}
	dir := t.TempDir()
	// Dot builds require .techo5-store; Show and Spot builds check that the store
	// directory's parent exists. Creating the marker satisfies both.
	if err := os.WriteFile(filepath.Join(dir, ".techo5-store"), []byte("1\n"), 0o644); err != nil {
		t.Fatalf("write store marker: %v", err)
	}
	return dir
}

func overrideVendorWakeHooks(t *testing.T, offerable bool, board, store, stagingRoot string) {
	t.Helper()
	oldOfferable := vendorWakeOfferable
	oldStore := vendorwake.StoreDir
	oldBoard := vendorWakeBoard
	oldStaging := upload.StagingRoot
	restoreExtract := upload.SetTestInProcessExtract(true)
	t.Cleanup(func() {
		restoreExtract()
		vendorWakeOfferable = oldOfferable
		vendorwake.StoreDir = oldStore
		vendorWakeBoard = oldBoard
		upload.StagingRoot = oldStaging
	})
	vendorWakeOfferable = func() bool { return offerable }
	if board != "" {
		vendorWakeBoard = func() string { return board }
	}
	if store != "" {
		vendorwake.StoreDir = store
	}
	if stagingRoot != "" {
		upload.StagingRoot = stagingRoot
	}
}

func testBuildARM32ELF(needed []string) []byte {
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

func testBuildSystemTar(t *testing.T, device, buildInc, displayID string) []byte {
	t.Helper()
	prop := "ro.product.device=" + device + "\n" +
		"ro.build.version.incremental=" + buildInc + "\n" +
		"ro.build.display.id=" + displayID + "\n"

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, item := range []struct {
		name string
		mode int64
		data []byte
	}{
		{name: "system/build.prop", mode: 0o644, data: []byte(prop)},
		{name: "system/bin/linker", mode: 0o755, data: testBuildARM32ELF(nil)},
		{name: "system/lib/libpryon.so", mode: 0o644, data: testBuildARM32ELF([]string{"libc.so"})},
		{name: "system/lib/libc.so", mode: 0o644, data: testBuildARM32ELF(nil)},
		{name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", mode: 0o644, data: []byte("model=alexa\n")},
	} {
		hdr := &tar.Header{
			Name:     item.name,
			Mode:     item.mode,
			Size:     int64(len(item.data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar WriteHeader %q: %v", item.name, err)
		}
		if _, err := tw.Write(item.data); err != nil {
			t.Fatalf("tar Write %q: %v", item.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	return buf.Bytes()
}

func TestVendorWakeUploadNotOfferable(t *testing.T) {
	overrideVendorWakeHooks(t, false, "cronos", "", "")
	f := build()
	c := signInSession(t, f)

	srv := vendorWakeServer(t, f)

	conn, resp, err := dialVendorWake(srv, c, srv.URL)
	if err == nil {
		conn.Close()
		t.Fatal("expected dial to fail when not offerable")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %v, want 404", resp)
	}
}

func TestVendorWakeUploadNotSignedInRefused(t *testing.T) {
	overrideVendorWakeHooks(t, true, "cronos", "", "")
	f := build()
	f.Open()

	srv := vendorWakeServer(t, f)

	conn, resp, err := dialVendorWake(srv, nil, srv.URL)
	if err == nil {
		conn.Close()
		t.Fatal("expected unsigned-in dial to be refused")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %v, want 403", resp)
	}
}

func TestVendorWakeUploadWrongOriginRefused(t *testing.T) {
	overrideVendorWakeHooks(t, true, "cronos", "", "")
	f := build()
	c := signInSession(t, f)

	srv := vendorWakeServer(t, f)

	for _, tc := range []struct {
		name   string
		origin string
	}{
		{name: "different host", origin: "http://198.51.100.99"},
		{name: "missing origin", origin: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, resp, err := dialVendorWake(srv, c, tc.origin)
			if err == nil {
				conn.Close()
				t.Fatalf("expected origin %q to be refused", tc.origin)
			}
			if resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %v, want 403", resp)
			}
		})
	}
}

func TestVendorWakeUploadWrongTokenRefused(t *testing.T) {
	overrideVendorWakeHooks(t, true, "cronos", t.TempDir(), filepath.Join(t.TempDir(), "stage"))
	f := build()
	c := signInSession(t, f)

	srv := vendorWakeServer(t, f)

	conn, _, err := dialVendorWake(srv, c, srv.URL)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	hello, _ := json.Marshal(map[string]any{
		"op":    "hello",
		"token": "not-the-session-token",
		"size":  1024,
		"name":  "system.tar",
	})
	if err := conn.WriteMessage(websocket.TextMessage, hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}

	msgType, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read error frame: %v", err)
	}
	if msgType != websocket.TextMessage {
		t.Fatalf("msgType = %d, want text", msgType)
	}
	var msg struct {
		Op      string `json:"op"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal %q: %v", raw, err)
	}
	if msg.Op != "error" || msg.Code != "auth" || msg.Message == "" {
		t.Fatalf("got %+v, want op=error code=auth non-empty message", msg)
	}
}

func TestVendorWakeUploadEndToEnd(t *testing.T) {
	storeDir := newTestVendorWakeStore(t)
	stagingRoot := filepath.Join(t.TempDir(), "vw-stage")
	overrideVendorWakeHooks(t, true, "cronos", storeDir, stagingRoot)

	lib := wake.NewLibrary(t.TempDir())
	oldModels := models
	models = func() *wake.Library { return lib }
	t.Cleanup(func() { models = oldModels })
	if got := lib.VendorModels(); len(got) != 0 {
		t.Fatalf("VendorModels before upload = %+v, want empty", got)
	}

	f := build()
	c := signInSession(t, f)

	srv := vendorWakeServer(t, f)

	img := testBuildSystemTar(t, "cronos", "7500123", "PS7500/123")

	conn, _, err := dialVendorWake(srv, c, srv.URL)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(15 * time.Second)
	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}

	hello, _ := json.Marshal(map[string]any{
		"op":    "hello",
		"token": vendorWakeToken(c.Value),
		"size":  len(img),
		"name":  "system.tar",
	})
	if err := conn.WriteMessage(websocket.TextMessage, hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}

	var stages []string
	var gotDone bool
	for !gotDone {
		msgType, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read message: %v", err)
		}
		if msgType != websocket.TextMessage {
			t.Fatalf("unexpected binary frame from server")
		}
		var env struct {
			Op           string   `json:"op"`
			ID           uint64   `json:"id"`
			Off          int64    `json:"off"`
			Len          int64    `json:"len"`
			Stage        string   `json:"stage"`
			Device       string   `json:"device"`
			Build        string   `json:"build"`
			Locales      []string `json:"locales"`
			PryonSHA256  string   `json:"pryon_sha256"`
			LinkerSHA256 string   `json:"linker_sha256"`
			UnseenBuild  bool     `json:"unseen_build"`
			Code         string   `json:"code"`
			Message      string   `json:"message"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal server frame %q: %v", raw, err)
		}

		switch env.Op {
		case "read":
			if env.Off < 0 || env.Len < 0 || env.Off+env.Len > int64(len(img)) {
				t.Fatalf("read out of bounds: off=%d len=%d size=%d", env.Off, env.Len, len(img))
			}
			frame := make([]byte, 8+env.Len)
			binary.BigEndian.PutUint64(frame[:8], env.ID)
			copy(frame[8:], img[env.Off:env.Off+env.Len])
			if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				t.Fatalf("write binary reply: %v", err)
			}
		case "progress":
			stages = append(stages, env.Stage)
		case "done":
			if env.Device != "cronos" {
				t.Errorf("done.Device = %q, want cronos", env.Device)
			}
			if env.Build != "PS7500/123" {
				t.Errorf("done.Build = %q, want PS7500/123", env.Build)
			}
			if !slices.Contains(env.Locales, "en-US") {
				t.Errorf("done.Locales = %v, want en-US", env.Locales)
			}
			if len(env.PryonSHA256) != 64 || len(env.LinkerSHA256) != 64 {
				t.Errorf("done binary hashes missing: pryon=%q linker=%q", env.PryonSHA256, env.LinkerSHA256)
			}
			if !env.UnseenBuild {
				t.Errorf("done.UnseenBuild = false, want true on first adoption of synthetic test build")
			}
			if env.Message == "" {
				t.Error("done.Message is empty")
			}
			gotDone = true
		case "error":
			t.Fatalf("unexpected error frame: code=%q message=%q", env.Code, env.Message)
		default:
			t.Fatalf("unexpected op %q", env.Op)
		}
	}

	if !vendorwake.Adopted(storeDir, "en-US") {
		t.Fatal("vendorwake.Adopted(storeDir, en-US) = false after done")
	}
	vendorWords := lib.VendorModels()
	if len(vendorWords) != 1 || vendorWords[0].ID != vendorwake.WordID || vendorWords[0].Phrase != vendorwake.WordPhrase || vendorWords[0].Kind != wake.KindVendor {
		t.Fatalf("VendorModels after upload = %+v, want [%s / %s]", vendorWords, vendorwake.WordID, vendorwake.WordPhrase)
	}
	for _, wantStage := range []string{upload.StageChecking, upload.StageIdentified, upload.StageCopying, upload.StageVerifying} {
		if !slices.Contains(stages, wantStage) {
			t.Errorf("progress stages %v missing %q", stages, wantStage)
		}
	}

	entries, err := os.ReadDir(stagingRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadDir stagingRoot: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("stagingRoot not empty after job: %d entries remain", len(entries))
	}
}

func TestWakeWordsSectionVendorWakeBlock(t *testing.T) {
	t.Run("hidden when not offerable", func(t *testing.T) {
		overrideVendorWakeHooks(t, false, "cronos", "", "")
		w := httptest.NewRecorder()
		wakeWordsSection(w, "tok")
		body := w.Body.String()
		if strings.Contains(body, `id="vwfile"`) || strings.Contains(body, "/setup/vendor-wake/upload") {
			t.Error("vendor-wake upload block rendered when not offerable")
		}
	})

	t.Run("shown when offerable", func(t *testing.T) {
		overrideVendorWakeHooks(t, true, "cronos", "", "")
		w := httptest.NewRecorder()
		wakeWordsSection(w, "tok")
		body := w.Body.String()
		for _, want := range []string{
			"Amazon's engine for Alexa: use your own Fire OS files",
			`id="vwfile"`,
			`id="vwstart"`,
			`id="vwcancel"`,
			`id="vwsays"`,
			"/setup/vendor-wake/upload",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("wakeWordsSection missing %q when offerable", want)
			}
		}
	})
}

func TestVendorWakeUploadRefusesEarlyReturnsWithConnectionClose(t *testing.T) {
	t.Run("not offerable 404", func(t *testing.T) {
		overrideVendorWakeHooks(t, false, "cronos", "", "")
		f := build()
		c := signInSession(t, f)

		req := httptest.NewRequest(http.MethodPost, "/setup/vendor-wake/upload", strings.NewReader("unread-body"))
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		f.serve(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if got := rec.Header().Get("Connection"); got != "close" {
			t.Fatalf("Connection header = %q, want close", got)
		}
	})

	t.Run("not signed in 403", func(t *testing.T) {
		overrideVendorWakeHooks(t, true, "cronos", "", "")
		f := build()
		f.Open()

		req := httptest.NewRequest(http.MethodPost, "/setup/vendor-wake/upload", strings.NewReader("unread-body"))
		rec := httptest.NewRecorder()
		f.serve(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if got := rec.Header().Get("Connection"); got != "close" {
			t.Fatalf("Connection header = %q, want close", got)
		}
	})

	t.Run("wrong method 405", func(t *testing.T) {
		overrideVendorWakeHooks(t, true, "cronos", "", "")
		f := build()
		c := signInSession(t, f)

		req := httptest.NewRequest(http.MethodPost, "/setup/vendor-wake/upload", strings.NewReader("unread-body"))
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		f.serve(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
		if got := rec.Header().Get("Connection"); got != "close" {
			t.Fatalf("Connection header = %q, want close", got)
		}
	})

	t.Run("bad origin 403", func(t *testing.T) {
		overrideVendorWakeHooks(t, true, "cronos", "", "")
		f := build()
		c := signInSession(t, f)

		srv := vendorWakeServer(t, f)

		conn, resp, err := dialVendorWake(srv, c, "http://198.51.100.77")
		if err == nil {
			conn.Close()
			t.Fatal("expected bad origin to be refused")
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %v, want 403", resp)
		}
		// net/http.ReadResponse consumes Connection: close into resp.Close.
		if !resp.Close {
			t.Fatal("resp.Close = false, want true (Connection: close)")
		}
	})
}

func TestVendorWakeUploadPreUpgradeBusyGate(t *testing.T) {
	overrideVendorWakeHooks(t, true, "cronos", t.TempDir(), filepath.Join(t.TempDir(), "stage"))
	f := build()
	c := signInSession(t, f)

	srv := vendorWakeServer(t, f)

	// Hold the first WebSocket open before sending hello (so upload.Run has not
	// acquired activeJob yet).
	conn1, _, err := dialVendorWake(srv, c, srv.URL)
	if err != nil {
		t.Fatalf("first dial failed: %v", err)
	}
	defer conn1.Close()

	conn2, resp, err := dialVendorWake(srv, c, srv.URL)
	if err == nil {
		conn2.Close()
		t.Fatal("expected second concurrent dial to be refused before upgrade")
	}
	if resp == nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("second dial status = %v, want 409", resp)
	}
	// net/http.ReadResponse consumes Connection: close into resp.Close.
	if !resp.Close {
		t.Fatal("resp.Close = false, want true (Connection: close)")
	}
}

func TestVendorWakeUploadCanceledOnCloseAndSignOut(t *testing.T) {
	cases := []struct {
		name    string
		trigger func(f *Feature, token string)
	}{
		{
			name: "setup page closed",
			trigger: func(f *Feature, _ string) {
				f.Close()
			},
		},
		{
			name: "session signed out",
			trigger: func(f *Feature, token string) {
				f.leave(token)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			overrideVendorWakeHooks(t, true, "cronos", newTestVendorWakeStore(t), filepath.Join(t.TempDir(), "stage"))
			f := build()
			c := signInSession(t, f)

			srv := vendorWakeServer(t, f)

			conn, _, err := dialVendorWake(srv, c, srv.URL)
			if err != nil {
				t.Fatalf("dial failed: %v", err)
			}
			defer conn.Close()

			if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}

			// Send hello with a valid token and then stall without replying to reads.
			hello, _ := json.Marshal(map[string]any{
				"op":    "hello",
				"token": vendorWakeToken(c.Value),
				"size":  65536,
				"name":  "system.tar",
			})
			if err := conn.WriteMessage(websocket.TextMessage, hello); err != nil {
				t.Fatalf("write hello: %v", err)
			}

			// Wait until the server asks for the first range so the job is active.
			for {
				_, raw, err := conn.ReadMessage()
				if err != nil {
					t.Fatalf("read before trigger: %v", err)
				}
				var env struct {
					Op      string `json:"op"`
					Code    string `json:"code"`
					Message string `json:"message"`
				}
				if json.Unmarshal(raw, &env) == nil {
					if env.Op == "read" {
						break
					}
					if env.Op == "error" {
						t.Fatalf("unexpected error frame before trigger: code=%q message=%q", env.Code, env.Message)
					}
				}
			}

			tc.trigger(f, c.Value)

			// Server must terminate the WebSocket promptly rather than hanging.
			closed := false
			for i := 0; i < 8; i++ {
				_, _, err := conn.ReadMessage()
				if err != nil {
					closed = true
					break
				}
			}
			if !closed {
				t.Fatal("WebSocket remained open after session/page ended")
			}
		})
	}
}

func TestVendorWakeUploadEnforcesPageLifetime(t *testing.T) {
	overrideVendorWakeHooks(t, true, "cronos", t.TempDir(), filepath.Join(t.TempDir(), "stage"))
	f := build()
	c := signInSession(t, f)

	// Set openedAt so the 1-hour setup page lifetime expires in ~150 ms.
	f.mu.Lock()
	f.openedAt = time.Now().Add(-life + 150*time.Millisecond)
	f.mu.Unlock()

	srv := vendorWakeServer(t, f)

	conn, _, err := dialVendorWake(srv, c, srv.URL)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}

	// Do not send hello; the page lifetime deadline must cancel ServeConn promptly.
	start := time.Now()
	for {
		_, _, err := conn.ReadMessage()
		if err != nil {
			break
		}
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("WebSocket took %v to close past page lifetime", time.Since(start))
	}
}

func TestVendorWakeBlockOmitsSessionCookieAndRejectsRawCookie(t *testing.T) {
	overrideVendorWakeHooks(t, true, "cronos", t.TempDir(), filepath.Join(t.TempDir(), "stage"))
	const rawSessionCookie = "secret-httponly-session-cookie-value"

	w := httptest.NewRecorder()
	vendorWakeBlock(w, rawSessionCookie)
	htmlOut := w.Body.String()
	if strings.Contains(htmlOut, rawSessionCookie) {
		t.Fatal("vendorWakeBlock embedded raw HttpOnly session cookie in inline script")
	}
	wantDerived := vendorWakeToken(rawSessionCookie)
	if !strings.Contains(htmlOut, wantDerived) {
		t.Fatal("vendorWakeBlock missing derived WebSocket token")
	}

	// Sending the raw session cookie in WebSocket hello must fail auth.
	f := build()
	c := signInSession(t, f)
	srv := vendorWakeServer(t, f)

	conn, _, err := dialVendorWake(srv, c, srv.URL)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	hello, _ := json.Marshal(map[string]any{
		"op":    "hello",
		"token": c.Value,
		"size":  1024,
		"name":  "system.tar",
	})
	if err := conn.WriteMessage(websocket.TextMessage, hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read error frame: %v", err)
	}
	var msg struct {
		Op   string `json:"op"`
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal %q: %v", raw, err)
	}
	if msg.Op != "error" || msg.Code != "auth" {
		t.Fatalf("raw cookie hello got %+v, want op=error code=auth", msg)
	}
}
