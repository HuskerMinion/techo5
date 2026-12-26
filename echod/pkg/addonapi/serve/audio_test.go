package serve

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// audio.play gives the socket without a screen or a panel, and Close ends a stream still open.
func TestAudioPlaySocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := New(dir, nil, nil)
	var owner []int
	s.Chown = func(_ string, uid int) error { owner = append(owner, uid); return nil }
	s.PeerUID = func(net.Conn) (uint32, error) { return 30000, nil }
	got, ended := make(chan string, 1), make(chan struct{})
	s.Audio = func(_ context.Context, _ string, r io.Reader, _ func(bool)) {
		b := make([]byte, 4)
		io.ReadFull(r, b)
		got <- string(b)
		io.Copy(io.Discard, r)
		close(ended)
	}

	sock := filepath.Join(dir, "x", AudioSocketName)
	if _, err := s.Open(Grant{ID: "x", UID: 30000, Caps: []string{addonapi.CapMedia}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sock); err == nil {
		t.Fatal("an audio socket without audio.play")
	}

	if _, err := s.Open(Grant{ID: "x", UID: 30000, Caps: []string{addonapi.CapAudioPlay}}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the audio socket is %v, %v: want 0600", fi, err)
	}
	if len(owner) == 0 || owner[len(owner)-1] != 30000 {
		t.Fatalf("the audio socket was given to %v, not the add-on's user", owner)
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("abcd"))
	select {
	case v := <-got:
		if v != "abcd" {
			t.Fatalf("heard %q", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing heard")
	}
	s.Close("x")
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived Close")
	}
	if _, err := os.Stat(sock); err == nil {
		t.Fatal("the socket outlived Close")
	}
}

// Only the add-on's own user plays through audio.sock: another user, and root, are let go unheard.
func TestAudioPlaySocketRefusesOthers(t *testing.T) {
	dir, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := New(dir, nil, nil)
	s.Chown = func(string, int) error { return nil }
	var peer atomic.Uint32
	s.PeerUID = func(net.Conn) (uint32, error) { return peer.Load(), nil }
	heard := make(chan struct{}, 1)
	s.Audio = func(context.Context, string, io.Reader, func(bool)) { heard <- struct{}{} }
	if _, err := s.Open(Grant{ID: "x", UID: 30000, Caps: []string{addonapi.CapAudioPlay}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close("x") })

	for _, uid := range []uint32{0, 30001} {
		peer.Store(uid)
		c, err := net.Dial("unix", filepath.Join(dir, "x", AudioSocketName))
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("uid %d: read %v, want the connection closed", uid, err)
		}
		c.Close()
	}
	select {
	case <-heard:
		t.Fatal("audio from another user was played")
	default:
	}
}

// An audio socket that cannot be made fails Open and leaves nothing behind.
func TestAudioPlaySocketFailureLeavesNothing(t *testing.T) {
	dir, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := New(dir, nil, nil)
	s.Chown = func(path string, _ int) error {
		if filepath.Base(path) == AudioSocketName {
			return io.ErrClosedPipe
		}
		return nil
	}
	s.Audio = func(context.Context, string, io.Reader, func(bool)) {}
	if _, err := s.Open(Grant{ID: "x", UID: 30000, Caps: []string{addonapi.CapAudioPlay}}); err == nil {
		t.Fatal("opened without its audio socket")
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); !os.IsNotExist(err) {
		t.Fatalf("the add-on's folder was left: %v", err)
	}
}

// audio.sock is made in Open and stays until Close: an add-on's last API connection closing (a restart
// of its client, say) leaves it, and a stream on it, in place.
func TestAudioPlaySocketOutlivesTheAPIConnection(t *testing.T) {
	dir, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := New(dir, newFakeDevice(), nil)
	s.Chown = func(string, int) error { return nil }
	s.PeerUID = func(net.Conn) (uint32, error) { return 30000, nil }
	got := make(chan string, 2)
	s.Audio = func(_ context.Context, _ string, r io.Reader, _ func(bool)) {
		b := make([]byte, 4)
		io.ReadFull(r, b)
		got <- string(b)
		io.Copy(io.Discard, r)
	}
	path, err := s.Open(Grant{ID: "x", UID: 30000, Caps: []string{addonapi.CapAudioPlay}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close("x") })
	sock := filepath.Join(dir, "x", AudioSocketName)

	c, err := addonapi.Dial(ctx(t), path)
	if err != nil {
		t.Fatal(err)
	}
	conns := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.addons["x"].conns)
	}
	for deadline := time.Now().Add(5 * time.Second); conns() == 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if conns() == 0 {
		t.Fatal("the API connection never arrived")
	}
	_ = c.Close()
	for deadline := time.Now().Add(5 * time.Second); conns() != 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if conns() != 0 {
		t.Fatal("the API connection never closed")
	}

	a, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("audio.sock went with the last API connection: %v", err)
	}
	defer a.Close()
	a.Write([]byte("efgh"))
	select {
	case v := <-got:
		if v != "efgh" {
			t.Fatalf("heard %q", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing heard after the API connection closed")
	}
}

// audio.state is sent after hello with the current value and on each change, and not at all without
// audio.play.
// TestAudioStateWithoutDelay: a server with no figure leaves delay_ms out.
func TestAudioStateWithoutDelay(t *testing.T) {
	b, err := json.Marshal(New(t.TempDir(), &fakeDevice{}, nil).audioState(true))
	if err != nil || string(b) != `{"held":true}` {
		t.Fatalf("%s %v", b, err)
	}
}

func TestAudioState(t *testing.T) {
	dir, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := New(dir, &fakeDevice{}, nil)
	var delay atomic.Int64
	delay.Store(191_999_999) // the Dot's two buffers, each cut to a nanosecond: 192 ms
	s.AudioDelay = func() time.Duration { return time.Duration(delay.Load()) }
	s.Chown = func(string, int) error { return nil }
	s.PeerUID = func(net.Conn) (uint32, error) { return 30000, nil }
	tells := make(chan func(bool), 1)
	s.Audio = func(_ context.Context, _ string, r io.Reader, held func(bool)) {
		tells <- held
		io.Copy(io.Discard, r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hello := func(path string) *addonapi.Client {
		c, err := addonapi.Dial(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	open := func(id, capability string) string {
		path, err := s.Open(Grant{ID: id, UID: 30000, Caps: []string{capability}})
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	want := func(c *addonapi.Client, data, what string) {
		t.Helper()
		select {
		case ev := <-c.Events():
			if ev.Event != addonapi.EventAudioState || string(ev.Data) != data {
				t.Fatalf("%s: %s %s", what, ev.Event, ev.Data)
			}
		case <-ctx.Done():
			t.Fatal(what + ": no event")
		}
	}

	path := open("x", addonapi.CapAudioPlay)
	c := hello(path)
	want(c, `{"held":false,"delay_ms":192}`, "after hello")
	a, err := net.Dial("unix", filepath.Join(dir, "x", AudioSocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	held := <-tells
	held(true)
	want(c, `{"held":true,"delay_ms":192}`, "held")
	want(hello(path), `{"held":true,"delay_ms":192}`, "a second connection")
	held(true) // no change, no event
	held(false)
	want(c, `{"held":false,"delay_ms":192}`, "given back")

	// A new connection to audio.sock starts as not held, and the stream it replaced says nothing more.
	held(true)
	want(c, `{"held":true,"delay_ms":192}`, "held again")
	b, err := net.Dial("unix", filepath.Join(dir, "x", AudioSocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	newer := <-tells
	want(c, `{"held":false,"delay_ms":192}`, "a new stream")
	newer(true)
	want(c, `{"held":true,"delay_ms":192}`, "the new stream held")
	held(false)
	select {
	case ev := <-c.Events():
		t.Fatalf("the replaced stream told: %s %s", ev.Event, ev.Data)
	case <-time.After(200 * time.Millisecond):
	}

	// A new figure is told, to every connection; the same figure again is not.
	second := hello(path)
	want(second, `{"held":true,"delay_ms":192}`, "another connection")
	delay.Store(int64(213 * time.Millisecond))
	s.AudioDelayChanged()
	want(c, `{"held":true,"delay_ms":213}`, "a new delay")
	want(second, `{"held":true,"delay_ms":213}`, "a new delay, the other connection")
	delay.Add(int64(400 * time.Microsecond))
	s.AudioDelayChanged()
	select {
	case ev := <-c.Events():
		t.Fatalf("the same delay told again: %s %s", ev.Event, ev.Data)
	case <-time.After(200 * time.Millisecond):
	}

	// A hello that finds a new figure before AudioDelayChanged runs tells the other connections too.
	delay.Store(int64(214 * time.Millisecond))
	want(hello(path), `{"held":true,"delay_ms":214}`, "a hello ahead of the change")
	want(c, `{"held":true,"delay_ms":214}`, "told by that hello")

	other := hello(open("y", addonapi.CapMedia))
	select {
	case ev := <-other.Events():
		t.Fatalf("without audio.play: %s", ev.Event)
	case <-time.After(200 * time.Millisecond):
	}
}
