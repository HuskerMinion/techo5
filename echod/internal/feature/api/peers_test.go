package api

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flynn/noise"
	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
)

// sealed is a client's end of an ESPHome link: Noise with a key, as Home Assistant speaks it.
type sealed struct {
	net.Conn
	enc, dec *noise.CipherState
}

func (s sealed) frame(b []byte) error {
	_, err := s.Write(append([]byte{noiseIndicator, byte(len(b) >> 8), byte(len(b))}, b...))
	return err
}

func (s sealed) next() ([]byte, error) {
	var h [3]byte
	if _, err := io.ReadFull(s, h[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(h[1:]))
	_, err := io.ReadFull(s, b)
	return b, err
}

func (s sealed) send(id uint16, m proto.Message) error {
	data, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	plain := binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, id), uint16(len(data)))
	b, err := s.enc.Encrypt(nil, nil, append(plain, data...))
	if err != nil {
		return err
	}
	return s.frame(b)
}

// knock connects with a key and shakes hands.
func knock(addr string, key esphome.PSK) (sealed, error) {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return sealed{}, err
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	s := sealed{Conn: c}
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite: noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
		Pattern:     noise.HandshakeNN, Initiator: true, Prologue: []byte("NoiseAPIInit\x00\x00"), PresharedKey: key[:],
	})
	if err != nil {
		return s, err
	}
	first, _, _, err := hs.WriteMessage([]byte{0}, nil)
	if err = errors.Join(err, s.frame(nil), s.frame(first)); err != nil {
		return s, err
	}
	if _, err := s.next(); err != nil { // the device's name
		return s, err
	}
	b, err := s.next()
	if err != nil {
		return s, err
	}
	if len(b) == 0 || b[0] != 0 {
		return s, fmt.Errorf("refused: %q", b)
	}
	_, s.enc, s.dec, err = hs.ReadMessage(nil, b[1:])
	return s, err
}

// A client's address is Home Assistant's only while it holds a connection it has read the device's
// entities over with the device's own key: not for knocking, not with another key, and not on the all-zeros
// key of a device that waits to be added.
func TestOnlyAClientWithTheKeyIsHomeAssistant(t *testing.T) {
	was := peers
	defer func() { peers = was }()
	here := netip.MustParseAddr("127.0.0.1")
	real, other := esphome.PSK{1, 2, 3}, esphome.PSK{4, 5, 6}

	serve := func(t *testing.T, key esphome.PSK) string {
		peers = &hapeers.Set{}
		ents := esphome.NewEntities()
		for i := range 200 {
			if err := ents.Add(&esphome.Switch{Base: esphome.Base{ObjectID: fmt.Sprintf("switch_%d", i), Name: fmt.Sprintf("Switch %d", i)}}); err != nil {
				t.Fatal(err)
			}
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		var n atomic.Int32
		srv := &esphome.Server{Info: esphome.Info{Name: "x", MACAddress: "02:00:00:00:00:01"}, PSK: &key, Handler: ents}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = srv.Serve(ctx, servedListener(ln, &n, keyKind(&key) == keyReal)) }()
		t.Cleanup(func() { cancel(); <-done })
		return ln.Addr().String()
	}
	list := func(t *testing.T, s sealed) {
		t.Helper()
		if err := errors.Join(s.send(1, &api.HelloRequest{ClientInfo: "test"}), s.send(11, &api.ListEntitiesRequest{})); err != nil {
			t.Fatal(err)
		}
		for got := 0; got < 2*sawAfter; {
			b, err := s.next()
			if err != nil {
				t.Fatalf("after %d bytes: %v", got, err)
			}
			got += len(b)
		}
	}

	t.Run("the device's key", func(t *testing.T) {
		addr := serve(t, real)
		s, err := knock(addr, real)
		if err != nil {
			t.Fatal(err)
		}
		if peers.Known(here, time.Hour) {
			t.Error("known for the handshake alone")
		}
		list(t, s)
		if !peers.Known(here, 0) {
			t.Fatal("not known with the entities read")
		}
		s.Close()
		for i := 0; peers.Known(here, 0); i++ {
			if i > 500 {
				t.Fatal("still connected after it hung up")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !peers.Known(here, time.Minute) {
			t.Error("no grace after it hung up")
		}
	})
	t.Run("another key", func(t *testing.T) {
		addr := serve(t, real)
		for range 20 { // however often it tries
			s, err := knock(addr, other)
			if err == nil {
				t.Fatal("the handshake went through")
			}
			s.Close()
		}
		if peers.Known(here, time.Hour) {
			t.Error("a client with another key is known")
		}
	})
	t.Run("no key yet", func(t *testing.T) {
		addr := serve(t, esphome.PSK{})
		s, err := knock(addr, esphome.PSK{})
		if err != nil {
			t.Fatal(err)
		}
		list(t, s)
		if peers.Known(here, time.Hour) {
			t.Error("a client of a device open to anybody is known")
		}
		s.Close()
	})
}

// A key thrown away takes the addresses that had it with it.
func TestANewKeyForgetsHomeAssistant(t *testing.T) {
	was := peers
	defer func() { peers = was }()
	peers = &hapeers.Set{}
	peers.Joined(&net.TCPAddr{IP: net.ParseIP("198.51.100.7")})
	a := &API{}
	a.nextServer() // the same key again: Home Assistant is still Home Assistant
	if !peers.Known(netip.MustParseAddr("198.51.100.7"), 0) {
		t.Error("forgotten though the key is the same")
	}
	a.nextPSK = esphome.Unprovisioned()
	a.nextServer()
	if peers.Known(netip.MustParseAddr("198.51.100.7"), time.Hour) {
		t.Error("still known after the key was thrown away")
	}
}
