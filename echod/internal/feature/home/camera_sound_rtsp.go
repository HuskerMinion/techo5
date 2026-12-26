package home

import (
	"context"
	"io"
	"sync"
	"time"
)

// soundAlone is how long a camera asked for its sound alone has to bring some before it is asked for its
// picture too: shorter than soundStart, since a camera that will not send it that way (#1125) says
// nothing, and the view is up and silent meanwhile.
var soundAlone = 6 * time.Second

// needsPicture are the RTSP addresses whose sound came only with the picture asked for as well, so the
// next view of one does not wait for the other way first. Kept until the daemon restarts.
var needsPicture sync.Map

// rtspSounds are the ways to hear a camera at its RTSP address, best first: its sound alone, which costs
// the Wi-Fi least, then its sound with its picture, which is thrown away. A camera that has needed its
// picture is asked that way at once.
func rtspSounds(addr string, open func(ctx context.Context, picture bool) (io.ReadCloser, error)) []func(context.Context) (io.ReadCloser, error) {
	both := func(ctx context.Context) (io.ReadCloser, error) {
		r, err := open(ctx, true)
		if err != nil {
			return nil, err
		}
		return &rtspSound{ReadCloser: r, first: func() { needsPicture.Store(addr, true) }}, nil
	}
	if _, ok := needsPicture.Load(addr); ok {
		return []func(context.Context) (io.ReadCloser, error){both}
	}
	alone := func(ctx context.Context) (io.ReadCloser, error) {
		r, err := open(ctx, false)
		if err != nil {
			return nil, err
		}
		return &rtspSound{ReadCloser: r, most: soundAlone}, nil
	}
	return []func(context.Context) (io.ReadCloser, error){alone, both}
}

// rtspSound is a camera's sound as startSound reads it: with most, a deadline is never further off than
// that, and first is called once some of the sound has come.
type rtspSound struct {
	io.ReadCloser
	most  time.Duration
	first func()
}

func (s *rtspSound) Read(p []byte) (int, error) {
	n, err := s.ReadCloser.Read(p)
	if n > 0 && s.first != nil {
		s.first()
		s.first = nil
	}
	return n, err
}

// SetReadDeadline passes the deadline on, brought forward to most from now when it is further off.
func (s *rtspSound) SetReadDeadline(t time.Time) error {
	d, ok := s.ReadCloser.(interface{ SetReadDeadline(time.Time) error })
	if !ok {
		return nil
	}
	if s.most > 0 && !t.IsZero() {
		if soon := time.Now().Add(s.most); soon.Before(t) {
			t = soon
		}
	}
	return d.SetReadDeadline(t)
}

// Reason is why the decoder ended, when it says.
func (s *rtspSound) Reason() string {
	if r, ok := s.ReadCloser.(interface{ Reason() string }); ok {
		return r.Reason()
	}
	return ""
}
