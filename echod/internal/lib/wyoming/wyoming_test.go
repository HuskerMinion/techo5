package wyoming

import (
	"bufio"
	"context"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

// server answers one connection with answer, once the request has been read.
func server(t *testing.T, answer func(c *conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		nc, err := l.Accept()
		if err != nil {
			return
		}
		defer nc.Close()
		c := &conn{c: nc, r: bufio.NewReader(nc), stop: func() bool { return true }}
		if _, _, _, err := c.recv(); err == nil {
			answer(c)
		}
	}()
	return l.Addr().String()
}

var speechFormat = Format{Rate: 24000, Width: 2, Channels: 1}

// The first sentence is handed on while the server is still making the second: waiting for the end is
// what kept a long answer silent until all of it was made.
func TestSynthesizeHandsSpeechOnAsItArrives(t *testing.T) {
	heard := make(chan struct{})
	addr := server(t, func(c *conn) {
		_ = c.send("audio-start", speechFormat, nil)
		_ = c.send("audio-chunk", speechFormat, []byte{1, 0, 2, 0})
		select {
		case <-heard:
		case <-time.After(5 * time.Second):
			return // the test sees a connection closed early
		}
		_ = c.send("audio-chunk", speechFormat, []byte{3, 0})
		_ = c.send("audio-stop", nil, nil)
	})

	var got []int16
	err := Synthesize(context.Background(), addr, "One. Two.", "", func(pcm []int16, f Format) error {
		if f != speechFormat {
			t.Errorf("format %+v, want %+v", f, speechFormat)
		}
		if len(got) == 0 {
			close(heard)
		}
		got = append(got, pcm...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []int16{1, 2, 3}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// A chunk can end inside a sample: the halves belong together, or the rest of the speech is noise.
func TestSynthesizeJoinsASampleSplitAcrossChunks(t *testing.T) {
	addr := server(t, func(c *conn) {
		for _, b := range [][]byte{{0x01}, {0x02, 0x03}, {0x04, 0x05, 0x06}} {
			_ = c.send("audio-chunk", speechFormat, b)
		}
		_ = c.send("audio-stop", nil, nil)
	})
	var got []int16
	if err := Synthesize(context.Background(), addr, "Hi.", "", func(pcm []int16, _ Format) error {
		got = append(got, pcm...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []int16{0x0201, 0x0403, 0x0605}; !slices.Equal(got, want) {
		t.Fatalf("got %x, want %x", got, want)
	}
}

func TestSynthesizeSaysWhatWentWrong(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		answer     func(c *conn)
	}{
		{"the server's own error", "no such voice", func(c *conn) {
			_ = c.send("error", map[string]string{"text": "no such voice"}, nil)
		}},
		{"stereo", "not 16-bit mono", func(c *conn) {
			_ = c.send("audio-chunk", Format{Rate: 24000, Width: 2, Channels: 2}, make([]byte, 8))
		}},
		{"closed part way", "EOF", func(c *conn) {
			_ = c.send("audio-chunk", speechFormat, make([]byte, 8))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := server(t, tc.answer)
			err := Synthesize(context.Background(), addr, "Hi.", "", func([]int16, Format) error { return nil })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want one saying %q", err, tc.want)
			}
		})
	}
}

// A server that changes rate part way says so with the chunk, and the speech from there is handed on
// with that rate.
func TestSynthesizeFollowsARateChange(t *testing.T) {
	other := Format{Rate: 48000, Width: 2, Channels: 1}
	addr := server(t, func(c *conn) {
		_ = c.send("audio-start", speechFormat, nil)
		_ = c.send("audio-chunk", speechFormat, []byte{1, 0})
		_ = c.send("audio-chunk", other, []byte{2, 0})
		_ = c.send("audio-stop", nil, nil)
	})
	var rates []int
	if err := Synthesize(context.Background(), addr, "Hi.", "", func(_ []int16, f Format) error {
		rates = append(rates, f.Rate)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []int{24000, 48000}; !slices.Equal(rates, want) {
		t.Fatalf("rates %v, want %v", rates, want)
	}
}

// A chunk that says only its rate keeps the width and channels said before it: it is a change of rate,
// not speech in a format that cannot be played.
func TestSynthesizeKeepsWhatAChunkLeavesOut(t *testing.T) {
	addr := server(t, func(c *conn) {
		_ = c.send("audio-start", speechFormat, nil)
		_ = c.send("audio-chunk", map[string]any{"rate": speechFormat.Rate}, []byte{1, 0, 2})
		_ = c.send("audio-chunk", nil, []byte{0})
		_ = c.send("audio-chunk", map[string]any{"rate": 48000}, []byte{3, 0})
		_ = c.send("audio-stop", nil, nil)
	})
	var formats []Format
	var samples []int16
	if err := Synthesize(context.Background(), addr, "Hi.", "", func(pcm []int16, f Format) error {
		formats = append(formats, f)
		samples = append(samples, pcm...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	other := speechFormat
	other.Rate = 48000
	if want := []Format{speechFormat, speechFormat, other}; !slices.Equal(formats, want) {
		t.Errorf("formats %v, want %v", formats, want)
	}
	// The sample split over the first two chunks is whole: the same rate said again is no change.
	if want := []int16{1, 2, 3}; !slices.Equal(samples, want) {
		t.Errorf("samples %v, want %v", samples, want)
	}
}
