package serve

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// ServePipe is the Panel's shape of the API: the wasm host bridges a module's standard input and
// output to the server, and the identity that SO_PEERCRED gives on Linux is the grant the host
// chose when it started the module. The frames, the limits and the checks are the socket's.

// streamEnd is one end of a pair of pipes as one closable stream.
type streamEnd struct {
	io.Reader
	io.Writer
}

func (s streamEnd) Close() error {
	for _, c := range []any{s.Reader, s.Writer} {
		if cl, ok := c.(io.Closer); ok {
			_ = cl.Close()
		}
	}
	return nil
}

// pipePair is the two ends of the stream a module and the server share: the add-on reads from the
// host's writes and writes into the host's reads, as it does over its standard input and output.
func pipePair() (addon, host streamEnd) {
	inR, inW := io.Pipe()   // host → add-on
	outR, outW := io.Pipe() // add-on → host
	return streamEnd{inR, outW}, streamEnd{outR, inW}
}

func pipeGrant() Grant {
	return Grant{ID: "meals", UID: 1001, Caps: []string{addonapi.CapSettings, addonapi.CapTimers, addonapi.CapEvents}}
}

func TestServePipe(t *testing.T) {
	d := newFakeDevice()
	s := New(filepath.Join(t.TempDir(), "run"), d, func(uint32) bool { return true })
	s.Now = time.Now

	aEnd, hEnd := pipePair()
	served := make(chan error, 1)
	go func() { served <- s.ServePipe(pipeGrant(), hEnd) }()

	c := dialPipe(t, aEnd)
	defer c.Close()
	if w := c.Welcome(); w.Addon != "meals" || w.API != addonapi.Version {
		t.Fatalf("welcome: %+v", w)
	}
	eventually(t, "the connection to be counted", func() bool { return s.Connected("meals") == 1 })
	if g, ok := s.Grant("meals"); !ok || g.UID != 1001 {
		t.Fatalf("grant: %+v %v", g, ok)
	}

	// A request rides the stream and is answered as over a socket.
	settings, err := c.Settings(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if settings["token"] != "s3cret" {
		t.Errorf("settings: %v", settings)
	}
	// A capability the grant does not include is refused the same way too.
	if _, err := c.Speak(ctx(t), "hi"); code(err) != addonapi.CodeDenied {
		t.Errorf("speak without the capability: %v", err)
	}
	// And the device can speak first: an event reaches the add-on over the stream.
	s.Emit("meals", addonapi.EventTimer, addonapi.TimerEvent{ID: "t1", State: "done"})
	select {
	case ev := <-c.Events():
		if ev.Event != addonapi.EventTimer {
			t.Errorf("event: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the event never arrived")
	}

	// The module exits: its host closes the pipes, and the serving ends with the grant taken away.
	c.Close()
	if err := <-served; err != nil {
		t.Fatalf("ServePipe: %v", err)
	}
	if s.Connected("meals") != 0 {
		t.Error("the connection outlived the stream")
	}
	if _, ok := s.Grant("meals"); ok {
		t.Error("the grant outlived the stream")
	}
}

// A second stream for the same add-on — its next start — closes the first one's serving, as Open
// does with a socket.
func TestServePipeRestarts(t *testing.T) {
	d := newFakeDevice()
	s := New(filepath.Join(t.TempDir(), "run"), d, func(uint32) bool { return true })
	s.Now = time.Now

	a1, h1 := pipePair()
	first := make(chan error, 1)
	go func() { first <- s.ServePipe(pipeGrant(), h1) }()
	c1 := dialPipe(t, a1)
	defer c1.Close()

	a2, h2 := pipePair()
	second := make(chan error, 1)
	go func() { second <- s.ServePipe(pipeGrant(), h2) }()
	c2 := dialPipe(t, a2)
	defer c2.Close()

	select {
	case <-c1.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the first stream outlived the second's hello")
	}
	if err := <-first; err != nil {
		t.Fatalf("the first ServePipe: %v", err)
	}
	if w := c2.Welcome(); w.Addon != "meals" {
		t.Fatalf("the second stream's welcome: %+v", w)
	}
}

// ServePipe and Open for one id at once — a socket add-on's start racing the same add-on's start as
// a stream — end with exactly one of them serving: the two queue on the id's lock rather than race,
// the last to finish is the one serving, and the other is closed, not left orphaned with its stream
// or its socket live under a grant that has been replaced.
func TestServePipeVsOpen(t *testing.T) {
	for range 20 {
		s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
		s.Chown = func(string, int) error { return nil }
		s.Now = time.Now
		g := pipeGrant()
		aEnd, hEnd := pipePair()

		type started struct {
			path string
			err  error
		}
		sock := make(chan started, 1)
		go func() { p, err := s.Open(g); sock <- started{p, err} }()
		served := make(chan error, 1)
		go func() { served <- s.ServePipe(g, hEnd) }()
		pipeDone := make(chan struct{})
		go func() {
			if err := <-served; err != nil {
				t.Errorf("ServePipe: %v", err)
			}
			close(pipeDone)
		}()
		st := <-sock
		if st.err != nil {
			t.Fatalf("Open: %v", st.err)
		}

		pipeLive := func() bool {
			select {
			case <-pipeDone:
				return false
			default:
				return true
			}
		}
		sockLive := func() bool { // the listener answers a dial only while it is the one serving
			nc, err := net.Dial("unix", st.path)
			if err != nil {
				return false
			}
			_ = nc.Close()
			return true
		}
		eventually(t, "the losing start to be closed", func() bool { return pipeLive() != sockLive() })
		if n := s.Connected("meals"); n > 1 {
			t.Fatalf("%d connections counted for one add-on", n)
		}

		// The winner ends cleanly.
		aEnd.Close()
		select {
		case <-pipeDone:
		case <-time.After(5 * time.Second):
			t.Fatal("the winning stream did not end when its host hung up")
		}
		s.Close("meals")
	}
}

// An add-on that runs as root is never served, over a stream either: the same ErrRoot as Open.
func TestServePipeRoot(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), nil)
	aEnd, hEnd := pipePair()
	defer aEnd.Close()
	defer hEnd.Close()
	if err := s.ServePipe(Grant{ID: "meals", UID: 0}, hEnd); err != ErrRoot {
		t.Fatalf("a stream for root: %v", err)
	}
}

// The door checks a stream cannot inherit from the socket path: the id is what everything is filed
// under, and Allowed is what admit asks of every connection — a stream is the one connection that
// cannot be asked once it is here, so ServePipe asks both of the grant. Open refuses an empty id
// too: it would name the API's own folder as the add-on's.
func TestServePipeDoorChecks(t *testing.T) {
	t.Run("no id", func(t *testing.T) {
		s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
		aEnd, hEnd := pipePair()
		defer aEnd.Close()
		defer hEnd.Close()
		g := pipeGrant()
		g.ID = ""
		if err := s.ServePipe(g, hEnd); !errors.Is(err, ErrNoID) {
			t.Fatalf("a stream for a grant with no id: %v, want ErrNoID", err)
		}
	})
	t.Run("not allowed", func(t *testing.T) {
		s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return false })
		aEnd, hEnd := pipePair()
		defer aEnd.Close()
		defer hEnd.Close()
		if err := s.ServePipe(pipeGrant(), hEnd); !errors.Is(err, ErrNotAllowed) {
			t.Fatalf("a stream for an add-on that is switched off: %v, want ErrNotAllowed", err)
		}
		if s.Connected("meals") != 0 {
			t.Error("the refused stream was served anyway")
		}
	})
	t.Run("Open with no id", func(t *testing.T) {
		s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
		s.Chown = func(string, int) error { return nil }
		if _, err := s.Open(Grant{ID: "", UID: 1001}); !errors.Is(err, ErrNoID) {
			t.Fatalf("Open with no id: %v, want ErrNoID", err)
		}
		if _, err := os.Stat(filepath.Join(s.Dir, SocketName)); err == nil {
			t.Error("Open with no id made its socket in the API's own folder")
		}
	})
}

// A refused grant must not leave its stream waiting: ServePipe closes the stream and says the
// refusal in the log on its way out, so a module blocked on its first write wakes to a dead
// stream instead of hanging forever as "running" with an empty log.
func TestServePipeRefusalClosesTheStream(t *testing.T) {
	for _, tc := range []struct {
		name  string
		tweak func(*Grant)
		want  error
	}{
		{"root", func(g *Grant) { g.UID = 0 }, ErrRoot},
		{"no id", func(g *Grant) { g.ID = "" }, ErrNoID},
		{"socket cap", func(g *Grant) { g.Caps = append(g.Caps, addonapi.CapPanel) }, ErrStreamCaps},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
			aEnd, hEnd := pipePair()
			g := pipeGrant()
			tc.tweak(&g)
			if err := s.ServePipe(g, hEnd); !errors.Is(err, tc.want) {
				t.Fatalf("refusal: %v, want %v", err, tc.want)
			}
			// The add-on's end is dead: a write fails and a read ends, which is what wakes a
			// module waiting on its first frame.
			if _, err := aEnd.Write([]byte("hello")); err == nil {
				t.Error("the stream took a write after the grant was refused")
			}
			if _, err := aEnd.Read(make([]byte, 16)); err != nil && !errors.Is(err, io.EOF) {
				t.Errorf("the add-on's read: %v, want the end of the stream", err)
			}
		})
	}
}

// A stream-served add-on with screen.face gets face.status the way Open gives it: the state of the
// face as it is now, at the door — and face.state reaches it as the face is chosen and shown.
func TestServePipeFaceStatus(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
	s.Now = time.Now
	s.SetScreen(&sink{})
	g := pipeGrant()
	g.Caps = append(g.Caps, addonapi.CapScreenFace)
	aEnd, hEnd := pipePair()
	served := make(chan error, 1)
	go func() { served <- s.ServePipe(g, hEnd) }()
	c := dialPipe(t, aEnd)
	defer func() {
		c.Close()
		if err := <-served; err != nil {
			t.Errorf("ServePipe: %v", err)
		}
	}()

	st, err := c.FaceStatus(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if st.Chosen || st.Shown || st.Reason != addonapi.FaceReasonUnchosen {
		t.Fatalf("face.status before any face was chosen: %+v, want unchosen", st)
	}

	// Chosen and shown: the event and the status both reach the stream.
	s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	select {
	case ev := <-c.Events():
		if ev.Event != addonapi.EventFaceState {
			t.Fatalf("the first event was %q, not face.state", ev.Event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("face.state never reached the stream")
	}
	cur, err := c.FaceStatus(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !cur.Chosen || !cur.Shown || cur.Reason != addonapi.FaceReasonShown {
		t.Fatalf("face.status after being chosen: %+v", cur)
	}
}

// A stream carries the API frames and nothing else. The panel, audio.play, video.stream, mic.listen
// and library paths each ride a second socket made in the add-on's folder — and a stream-served
// add-on has no folder, so one of those would be a relative audio.sock in the daemon's working
// directory. A grant asking for one is refused at the door, per family.
func TestServePipeRefusesSocketCaps(t *testing.T) {
	for _, one := range []string{addonapi.CapPanel, addonapi.CapAudioPlay, addonapi.CapVideoStream, addonapi.CapMicListen, addonapi.CapLibraryRead, addonapi.CapSoundUpload} {
		t.Run(one, func(t *testing.T) {
			s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
			s.Now = time.Now
			aEnd, hEnd := pipePair()
			defer aEnd.Close()
			defer hEnd.Close()
			g := pipeGrant()
			g.Caps = append(g.Caps, one)
			served := make(chan error, 1)
			go func() { served <- s.ServePipe(g, hEnd) }()
			select {
			case err := <-served:
				if !errors.Is(err, ErrStreamCaps) {
					t.Fatalf("a grant with %s over a stream: %v, want ErrStreamCaps", one, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("a grant with %s was served over the stream instead of refused", one)
			}
			if _, ok := s.Grant("meals"); ok {
				t.Errorf("%s: the refused grant was registered anyway", one)
			}
		})
	}
}

// A stream-served add-on has no folder, so its teardown must not delete library.sock or mic.sock
// joined onto the empty one: those are names in the daemon's working directory, and whatever sits
// there is not the add-on's to delete.
func TestServePipeLeavesTheWorkingDirectoryAlone(t *testing.T) {
	dir := t.TempDir()
	names := []string{addonapi.LibrarySocketName, addonapi.MicSocketName}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not the daemon's to delete"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)

	s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
	s.Now = time.Now
	aEnd, hEnd := pipePair()
	served := make(chan error, 1)
	go func() { served <- s.ServePipe(pipeGrant(), hEnd) }()
	c := dialPipe(t, aEnd)
	c.Close()
	if err := <-served; err != nil {
		t.Fatalf("ServePipe: %v", err)
	}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s in the daemon's working directory was deleted by an add-on with no folder: %v", name, err)
		}
	}
}

// A WAV among the grant's files is a sound it may play, and sound.play reads it from BinDir: with no
// BinDir the name is relative and the daemon would read its own working directory. Such a grant is
// refused at the door like a socket that would be made in no folder; the same grant with the folder
// its files are in is served, WAV and all — the sound rides the stream, not a socket.
func TestServePipeRefusesSoundFilesWithoutABinDir(t *testing.T) {
	soundGrant := func(binDir string) Grant {
		g := pipeGrant()
		g.Caps = append(g.Caps, addonapi.CapSound)
		g.Files = []string{"ding.wav"}
		g.BinDir = binDir
		return g
	}
	t.Run("no BinDir", func(t *testing.T) {
		s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
		s.Now = time.Now
		aEnd, hEnd := pipePair()
		defer aEnd.Close()
		defer hEnd.Close()
		served := make(chan error, 1)
		go func() { served <- s.ServePipe(soundGrant(""), hEnd) }()
		select {
		case err := <-served:
			if !errors.Is(err, ErrStreamCaps) {
				t.Fatalf("a grant whose sounds have no folder: %v, want ErrStreamCaps", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a grant whose sounds have no folder was served over the stream instead of refused")
		}
		if _, ok := s.Grant("meals"); ok {
			t.Error("the refused grant was registered anyway")
		}
	})
	t.Run("BinDir set", func(t *testing.T) {
		s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
		s.Now = time.Now
		aEnd, hEnd := pipePair()
		served := make(chan error, 1)
		go func() { served <- s.ServePipe(soundGrant(t.TempDir()), hEnd) }()
		c := dialPipe(t, aEnd)
		c.Close()
		if err := <-served; err != nil {
			t.Fatalf("ServePipe: %v", err)
		}
	})
}

// When the stream ends, everything the connection held goes with it, as Close closes it: the
// add-on's context is cancelled, the keep-awake hold ends, the words not yet said are dropped, and
// a command waiting on an answer is let go rather than waiting for an add-on that has exited.
func TestServePipeCloses(t *testing.T) {
	d := newFakeDevice()
	s := New(filepath.Join(t.TempDir(), "run"), d, func(uint32) bool { return true })
	s.Now = time.Now
	g := Grant{ID: "meals", UID: 1001, Caps: []string{addonapi.CapSpeak, addonapi.CapKeepAwake, addonapi.CapCommands},
		Commands: []addonapi.Command{{Name: "next"}}}

	aEnd, hEnd := pipePair()
	served := make(chan error, 1)
	go func() { served <- s.ServePipe(g, hEnd) }()
	c := dialPipe(t, aEnd)

	// A keep-awake hold the stream must end.
	if _, err := c.HoldAwake(ctx(t), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the screen held awake", func() bool { return s.Awake() })

	// Two words: the first is being said, the second waits behind it.
	wait := make(chan struct{})
	d.mu.Lock()
	d.sayWait = wait
	d.mu.Unlock()
	if _, err := c.Speak(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Speak(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}

	// A command waiting for an answer that will never come: Home Assistant asked and the add-on heard.
	cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	answered := make(chan error, 1)
	go func() { _, err := s.Command(cctx, "meals", "next", nil, "action", true); answered <- err }()
	select {
	case ev := <-c.Events():
		if ev.Event != addonapi.EventCommand {
			t.Fatalf("the first event was %q, not the command", ev.Event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the command never reached the add-on")
	}

	s.mu.Lock()
	a := s.addons["meals"]
	s.mu.Unlock()

	// The module exits.
	c.Close()
	if err := <-served; err != nil {
		t.Fatalf("ServePipe: %v", err)
	}
	close(wait) // whatever the device was waiting on is gone now

	if a.ctx.Err() == nil {
		t.Error("the add-on's context outlived the stream: Close was not run")
	}
	eventually(t, "the keep-awake hold to end", func() bool { return !s.Awake() })
	// The command waiting on the add-on is let go, not left waiting for a reply that cannot come.
	select {
	case err := <-answered:
		if err == nil {
			t.Error("the command answered after the add-on had exited")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the command waited for an add-on that had exited")
	}
	// The words not yet said are dropped: with the blocked Say let go, nothing more is said.
	time.Sleep(300 * time.Millisecond)
	d.mu.Lock()
	said := append([]string(nil), d.said...)
	d.mu.Unlock()
	for _, w := range said {
		t.Errorf("words of the exited add-on were said after the stream: %q", w)
	}
}

// A module that stops reading must not leave the connection's writer waiting for good: on a socket
// the write deadline drops it, and the stream's must do the same.
func TestServePipeStopsReading(t *testing.T) {
	was := writeWithin
	writeWithin = 200 * time.Millisecond
	t.Cleanup(func() { writeWithin = was })
	s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
	s.Now = time.Now

	aEnd, hEnd := pipePair()
	defer aEnd.Close() // open, and never read again: the module has stopped
	served := make(chan error, 1)
	go func() { served <- s.ServePipe(pipeGrant(), hEnd) }()

	// The module says hello — reading the welcome is the last thing it reads.
	args, err := addonapi.Marshal(addonapi.Hello{API: addonapi.Version})
	if err != nil {
		t.Fatal(err)
	}
	req, err := addonapi.Marshal(addonapi.Request{ID: 1, Op: addonapi.OpHello, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	if err := addonapi.WriteFrame(aEnd, req); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addonapi.ReadFrame(aEnd, addonapi.MaxMessage); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the connection to be counted", func() bool { return s.Connected("meals") == 1 })

	// The device has something to say and the module will not read it: the writer hangs on the
	// stream until its deadline drops the connection, and the serving ends rather than hanging.
	s.Emit("meals", addonapi.EventTimer, addonapi.TimerEvent{ID: "t1", State: "done"})
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("ServePipe: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stream nobody reads kept the connection open for ever")
	}
	if s.Connected("meals") != 0 {
		t.Error("the connection outlived the module that stopped reading")
	}
}

// A module that stops mid-frame must not hold its session open for good: on a socket the body
// deadline drops it mid-read, and the stream's must do the same.
func TestServePipeStopsMidFrame(t *testing.T) {
	was := bodyWithin
	bodyWithin = 200 * time.Millisecond
	t.Cleanup(func() { bodyWithin = was })
	s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
	s.Now = time.Now

	aEnd, hEnd := pipePair()
	defer aEnd.Close() // open, and never written to again: the module has stopped
	served := make(chan error, 1)
	go func() { served <- s.ServePipe(pipeGrant(), hEnd) }()

	// The module says hello — reading the welcome is the last whole frame it sends.
	args, err := addonapi.Marshal(addonapi.Hello{API: addonapi.Version})
	if err != nil {
		t.Fatal(err)
	}
	req, err := addonapi.Marshal(addonapi.Request{ID: 1, Op: addonapi.OpHello, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	if err := addonapi.WriteFrame(aEnd, req); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addonapi.ReadFrame(aEnd, addonapi.MaxMessage); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the connection to be counted", func() bool { return s.Connected("meals") == 1 })

	// A header claiming a body, the beginning of that body, and silence: the module has stopped
	// mid-frame. The body deadline drops the read, the connection, and the serving.
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], 1024)
	if _, err := aEnd.Write(header[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := aEnd.Write([]byte(`{"id":2,"op"`)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("ServePipe: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a module that stopped mid-frame held its session open for ever")
	}
	if s.Connected("meals") != 0 {
		t.Error("the connection outlived the module that stopped mid-frame")
	}
}

// An add-on that goes past its limits is disconnected over a stream as it is over a socket: the ban
// closes its connections, and the stream is its one connection — the serving ends with it. The ban
// lived in the add-on's record, which goes with the stream: a module the host starts again starts
// fresh, as a socket add-on's restart does. The ban is a brake within one lifetime, not a mark the
// daemon holds against a name.
func TestServePipeBanEndsStream(t *testing.T) {
	l := captureLog(t)
	was := strikeLimit.Load()
	strikeLimit.Store(3)
	t.Cleanup(func() { strikeLimit.Store(was) })
	s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), func(uint32) bool { return true })
	s.Now = time.Now

	aEnd, hEnd := pipePair()
	defer aEnd.Close()
	served := make(chan error, 1)
	go func() { served <- s.ServePipe(pipeGrant(), hEnd) }()

	// The module says hello and reads the welcome — then drains what comes next: the refusals
	// below are strikes for its rate, not a queue it left unread.
	args, err := addonapi.Marshal(addonapi.Hello{API: addonapi.Version})
	if err != nil {
		t.Fatal(err)
	}
	req, err := addonapi.Marshal(addonapi.Request{ID: 1, Op: addonapi.OpHello, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	if err := addonapi.WriteFrame(aEnd, req); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addonapi.ReadFrame(aEnd, addonapi.MaxMessage); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, aEnd) }()

	// A flood past the rate: the refusals are strikes, and the third bans — which closes the
	// connection, which is the whole of the stream.
	for i := uint64(2); i < 500; i++ {
		body, err := addonapi.Marshal(addonapi.Request{ID: i, Op: addonapi.OpHello, Args: args})
		if err != nil {
			t.Fatal(err)
		}
		if err := addonapi.WriteFrame(aEnd, body); err != nil {
			break // the ban closed the stream mid-flood: that is the point
		}
	}
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("ServePipe: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the flood past the limits did not end the stream")
	}
	eventually(t, "the ban to be said", func() bool { return l.count("kept going past its limits") == 1 })
	if s.Connected("meals") != 0 {
		t.Error("the connection outlived the ban")
	}
	if _, banned := s.Banned("meals"); banned {
		t.Error("the ban outlived the add-on's record: it goes with the stream, as it goes with a socket add-on's exit")
	}
}

func dialPipe(t *testing.T, rw io.ReadWriteCloser) *addonapi.Client {
	t.Helper()
	c, err := addonapi.NewRW(context.Background(), rw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
