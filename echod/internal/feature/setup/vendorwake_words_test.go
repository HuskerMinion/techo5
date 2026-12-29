package setup

import (
	"archive/tar"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func testBuildWordsTar(t *testing.T) []byte {
	t.Helper()
	prop := "ro.product.device=cronos\nro.build.version.incremental=7500123\nro.build.display.id=PS7500/123\n"
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, item := range []struct {
		name string
		mode int64
		data []byte
	}{
		{"system/build.prop", 0o644, []byte(prop)},
		{"system/bin/linker", 0o755, testBuildARM32ELF(nil)},
		{"system/lib/libpryon.so", 0o644, testBuildARM32ELF([]string{"libc.so"})},
		{"system/lib/libc.so", 0o644, testBuildARM32ELF(nil)},
		{"system/local/models/keyword/en-US/ALEXA/pryon.manifest", 0o644, []byte("alexa\n")},
		{"system/local/models/keyword/en-US/COMPUTER/pryon.manifest", 0o644, []byte("computer\n")},
		{"system/local/models/keyword/en-US/ECHO/pryon.manifest", 0o644, []byte("echo\n")},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: item.name, Mode: item.mode, Size: int64(len(item.data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(item.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type vwDoneWord struct {
	Word    string   `json:"word"`
	Label   string   `json:"label"`
	Held    bool     `json:"held"`
	Locales []string `json:"locales"`
}

// runVendorWakeJob runs one upload over the page's WebSocket and returns its done frame's message and
// words.
func runVendorWakeJob(t *testing.T, srv *httptest.Server, c *http.Cookie, img []byte, words []string) (string, []vwDoneWord) {
	t.Helper()
	token := vendorWakeToken(c.Value)
	// The handler frees its one upload slot after it has sent the done frame, so a dial right after a
	// finished job can meet 409 "busy" for a moment; wait for the slot, as the page's retry would.
	var conn *websocket.Conn
	var err error
	for try := 0; ; try++ {
		var resp *http.Response
		conn, resp, err = dialVendorWake(srv, c, srv.URL)
		if err == nil {
			break
		}
		if resp == nil || resp.StatusCode != http.StatusConflict || try >= 200 {
			t.Fatalf("dial: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer conn.Close()
	deadline := time.Now().Add(15 * time.Second)
	_ = conn.SetReadDeadline(deadline)
	_ = conn.SetWriteDeadline(deadline)
	hello, _ := json.Marshal(map[string]any{"op": "hello", "token": token, "size": len(img), "name": "system.tar", "words": words})
	if err := conn.WriteMessage(websocket.TextMessage, hello); err != nil {
		t.Fatal(err)
	}
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var env struct {
			Op      string       `json:"op"`
			ID      uint64       `json:"id"`
			Off     int64        `json:"off"`
			Len     int64        `json:"len"`
			Message string       `json:"message"`
			Words   []vwDoneWord `json:"words"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		switch env.Op {
		case "read":
			frame := make([]byte, 8+env.Len)
			binary.BigEndian.PutUint64(frame[:8], env.ID)
			copy(frame[8:], img[env.Off:env.Off+env.Len])
			if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				t.Fatal(err)
			}
		case "progress":
		case "done":
			return env.Message, env.Words
		default:
			t.Fatalf("unexpected frame %s", raw)
		}
	}
}

// The first upload copies the engine and lists the other words the file holds; the owner ticks one and a
// second upload copies only that word, which the device then offers.
func TestVendorWakeUploadTicksWords(t *testing.T) {
	storeDir := newTestVendorWakeStore(t)
	overrideVendorWakeHooks(t, true, "cronos", storeDir, filepath.Join(t.TempDir(), "vw-stage"))
	lib := wake.NewLibrary(t.TempDir())
	oldModels := models
	models = func() *wake.Library { return lib }
	t.Cleanup(func() { models = oldModels })

	f := build()
	c := signInSession(t, f)
	srv := vendorWakeServer(t, f)
	img := testBuildWordsTar(t)

	_, words := runVendorWakeJob(t, srv, c, img, nil)
	want := []vwDoneWord{{"COMPUTER", "Computer (Amazon's engine)", false, []string{"en-US"}}, {"ECHO", "Echo (Amazon's engine)", false, []string{"en-US"}}}
	if !reflect.DeepEqual(words, want) {
		t.Fatalf("first upload offers %+v, want %+v", words, want)
	}
	if held := vendorwake.HeldWords(storeDir); len(held) != 0 {
		t.Fatalf("words copied before any was ticked: %v", held)
	}

	msg, words := runVendorWakeJob(t, srv, c, img, []string{"ECHO"})
	if msg != tr("web_vw_words_done") {
		t.Errorf("done message %q, want the words one", msg)
	}
	want[1].Held = true
	if !reflect.DeepEqual(words, want) {
		t.Fatalf("second upload offers %+v, want %+v", words, want)
	}
	if held := vendorwake.HeldWords(storeDir); !slices.Equal(held, []string{"ECHO"}) {
		t.Fatalf("store holds %v, want [ECHO]", held)
	}
	var ids []string
	for _, m := range lib.VendorModels() {
		ids = append(ids, m.ID)
	}
	if !slices.Contains(ids, "vendor_echo") || slices.Contains(ids, "vendor_computer") {
		t.Fatalf("device offers %v, want vendor_echo and not vendor_computer", ids)
	}

	// The page carries the language rule and the tick list.
	w := httptest.NewRecorder()
	vendorWakeBlock(w, c.Value)
	for _, s := range []string{tr("web_vw_words_language"), `id="vwcopy"`, "words: words"} {
		if !strings.Contains(w.Body.String(), s) {
			t.Errorf("block lacks %q", s)
		}
	}
}
