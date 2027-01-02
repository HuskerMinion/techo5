package phone

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/emiago/diago/media/sdp"
	"github.com/pion/rtp"
)

// TestEncryptedCallAnsweredAfterEarlyMedia places an encrypted call to a far end that sends audio before
// it answers (a 183 with media, then the 200), as mobile networks do. The answer has to keep the call's
// keys: it used to fail with "remote requested secure RTP, but no context is created" (#1405). Then
// both ends send audio, which only comes through as sent when each still has the other's key.
func TestEncryptedCallAnsweredAfterEarlyMedia(t *testing.T) {
	const host = "127.0.0.1"
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	port := freeUDPPort(host)
	endpoint := func(user string, bind int) *line {
		t.Helper()
		acct := Account{Server: host + ":" + strconv.Itoa(port), Username: user, Password: "secret", Transport: "udp"}
		ep, err := acct.resolve()
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		ua, err := newLineUA(acct, ep, host)
		if err != nil {
			t.Fatalf("newLineUA: %v", err)
		}
		t.Cleanup(func() { ua.Close() })
		return &line{acct: acct, ep: ep, ua: ua, dg: diago.NewDiago(ua, diago.WithLogger(quiet), diago.WithTransport(diago.Transport{
			Transport: "udp", BindHost: host, BindPort: bind, MediaSRTP: 1,
		}))}
	}

	toFar, toNear := bytes.Repeat([]byte{0x2a}, 160), bytes.Repeat([]byte{0x55}, 160)
	farAnswer, farAudio := make(chan error, 1), make(chan error, 1)
	if err := endpoint("far", port).dg.ServeBackground(ctx, func(d *diago.DialogServerSession) {
		err := d.ProgressMedia()
		if err == nil {
			time.Sleep(50 * time.Millisecond)
			err = d.Answer()
		}
		farAnswer <- err
		if err == nil {
			farAudio <- exchange(&d.DialogMedia, toNear, toFar)
			// A session refresh: the far end offers the same media again while audio is going out.
			err := d.ReInvite(ctx)
			if err == nil {
				err = exchange(&d.DialogMedia, toNear, toFar)
			}
			farAudio <- err
			<-d.Context().Done()
		}
	}); err != nil {
		t.Fatalf("far end: %v", err)
	}

	nearPort := freeUDPPort(host)
	near := endpoint("near", nearPort)
	if err := near.dg.ServeBackground(ctx, func(*diago.DialogServerSession) {}); err != nil {
		t.Fatalf("near end: %v", err)
	}
	// sipgo says it listens a moment before its own side knows the listener, and a call placed in between
	// opens the same port again, which is refused.
	for {
		if c, err := near.ua.TransportLayer().GetConnection("udp", net.JoinHostPort(host, strconv.Itoa(nearPort))); err == nil && c != nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the near end's listener was never known to its own side")
		case <-time.After(time.Millisecond):
		}
	}
	early := 0
	d, err := near.dial(ctx, "far", func() {}, func(*diago.DialogMedia) { early++ })
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer d.Close()
	if err := <-farAnswer; err != nil {
		t.Fatalf("far end answering: %v", err)
	}
	if early != 1 {
		t.Errorf("early media offered %d times, want 1", early)
	}
	if !bytes.Contains(d.InviteResponse.Body(), []byte("a=crypto:")) {
		t.Error("the call was answered without encryption")
	}
	if err := exchange(&d.DialogMedia, toFar, toNear); err != nil {
		t.Errorf("near end: %v", err)
	}
	if err := <-farAudio; err != nil {
		t.Errorf("far end: %v", err)
	}
	w, err := d.AudioWriter()
	if err != nil {
		t.Fatal(err)
	}
	for refreshed := false; !refreshed; {
		select {
		case err := <-farAudio:
			if err != nil {
				t.Errorf("far end after a refresh: %v", err)
			}
			refreshed = true
		default:
			if _, err := w.Write(toFar); err != nil {
				t.Fatalf("near end during a refresh: %v", err)
			}
		}
	}
	if err := exchange(&d.DialogMedia, toFar, toNear); err != nil {
		t.Errorf("near end after a refresh: %v", err)
	}
	if err := d.Hangup(ctx); err != nil {
		t.Errorf("hangup: %v", err)
	}
}

// exchange sends a few frames of send and waits for one that is want.
func exchange(m *diago.DialogMedia, send, want []byte) error {
	r, err := m.AudioReader()
	if err != nil {
		return err
	}
	w, err := m.AudioWriter()
	if err != nil {
		return err
	}
	got := make(chan error, 1)
	go func() {
		buf := make([]byte, 1500)
		n, err := r.Read(buf)
		if err == nil && !bytes.Equal(buf[:n], want) {
			err = fmt.Errorf("the audio that came in is not what was sent (%d bytes)", n)
		}
		got <- err
	}()
	for range 10 {
		if _, err := w.Write(send); err != nil {
			return err
		}
	}
	select {
	case err := <-got:
		return err
	case <-time.After(3 * time.Second):
		return errors.New("no audio came in")
	}
}

// encryptedPair is two ends that have agreed on an encrypted call, and the answer that did it.
func encryptedPair(t *testing.T) (near, far *media.MediaSession, answer []byte) {
	t.Helper()
	end := func() *media.MediaSession {
		s := &media.MediaSession{
			Codecs: []media.Codec{media.CodecAudioUlaw}, Mode: sdp.ModeSendrecv,
			Laddr: net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, SecureRTP: 1,
		}
		if err := s.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	near, far = end(), end()
	if err := far.RemoteSDP(near.LocalSDP()); err != nil {
		t.Fatal(err)
	}
	answer = far.LocalSDP()
	if err := near.RemoteSDP(answer); err != nil {
		t.Fatal(err)
	}
	return near, far, answer
}

// sendRTP sends one packet and returns what the other end makes of it.
func sendRTP(t *testing.T, from, to *media.MediaSession, seq uint16) ([]byte, error) {
	t.Helper()
	p := &rtp.Packet{Header: rtp.Header{Version: 2, SSRC: 7, SequenceNumber: seq}, Payload: []byte("hello")}
	if err := from.WriteRTP(p); err != nil {
		t.Fatal(err)
	}
	if err := to.StopRTP(1, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	var got rtp.Packet
	_, err := to.ReadRTP(make([]byte, media.RTPBufSize), &got)
	return got.Payload, err
}

var cryptoLine = regexp.MustCompile(`a=crypto:[^\r\n]*\r?\n`)

// TestPlainAnswerAfterEncryptedEarlyMedia: the far end may still answer without encryption. Then the
// early media's keys are dropped, both ways. An answer that says encrypted and has no key is refused.
func TestPlainAnswerAfterEncryptedEarlyMedia(t *testing.T) {
	near, _, answer := encryptedPair(t)
	noKey := cryptoLine.ReplaceAll(answer, nil)
	if bytes.Equal(noKey, answer) {
		t.Fatal("the answer had no key to take out")
	}
	savp := bytes.ReplaceAll(bytes.ReplaceAll(noKey, []byte("RTP/SAVP"), []byte("RTP/AVP")), []byte("RTP/AVP"), []byte("RTP/SAVP"))
	if err := near.Fork().RemoteSDP(savp); err == nil {
		t.Error("an encrypted answer without a key was taken")
	}

	plain := &media.MediaSession{
		Codecs: []media.Codec{media.CodecAudioUlaw}, Mode: sdp.ModeSendrecv, Laddr: net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)},
	}
	if err := plain.Init(); err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	answered := near.Fork()
	if err := answered.RemoteSDP(plain.LocalSDP()); err != nil {
		t.Fatal(err)
	}
	plain.SetRemoteAddr(&answered.Laddr)
	for i, dir := range [][2]*media.MediaSession{{answered, plain}, {plain, answered}} {
		if got, err := sendRTP(t, dir[0], dir[1], 1); err != nil || string(got) != "hello" {
			t.Errorf("direction %d: got %q, %v", i, got, err)
		}
	}
}

// TestRefreshKeepsKeys: the same offer again keeps our key and the far end's, also once the sequence
// numbers have wrapped, which they do after about 22 minutes.
func TestRefreshKeepsKeys(t *testing.T) {
	near, far, answer := encryptedPair(t)
	for _, seq := range []uint16{65534, 65535, 0, 1} {
		if got, err := sendRTP(t, far, near, seq); err != nil || string(got) != "hello" {
			t.Fatalf("packet %d: got %q, %v", seq, got, err)
		}
	}
	refreshed := near.Fork()
	if err := refreshed.RemoteSDP(answer); err != nil {
		t.Fatal(err)
	}
	if got, err := sendRTP(t, far, refreshed, 2); err != nil || string(got) != "hello" {
		t.Errorf("after the refresh: got %q, %v", got, err)
	}
	if was, is := cryptoLine.Find(near.LocalSDP()), cryptoLine.Find(refreshed.LocalSDP()); len(was) == 0 || !bytes.Equal(was, is) {
		t.Errorf("our key changed: %q, then %q", was, is)
	}
}
