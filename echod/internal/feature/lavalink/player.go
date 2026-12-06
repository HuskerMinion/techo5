// Package lavalink plays what a Lavalink server finds (lib/lavalink) on this device, one song after
// another. A song goes to the speaker as a received track, like Spotify Connect's, so the music page
// shows its title, cover and time, and the skip and pause controls work.
package lavalink

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/lavalink"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

const (
	channels = 2

	// startWait is how long a song has to make its first sound before it counts as not playing.
	startWait = 20 * time.Second

	// tail is how long the end of a song is given to leave the speaker before the next takes its place.
	tail = 1500 * time.Millisecond

	// follow is how often the playing song is looked at: its time, and whether it is still there.
	follow = 500 * time.Millisecond
)

// queue is the songs asked for and the one playing. run counts the starts: whatever belongs to an
// earlier one finds the number moved on and leaves things alone.
var queue struct {
	sync.Mutex
	songs []lavalink.Track
	at    int
	run   int
}

var once sync.Once

func setUp() {
	// A song held up by a reply or a pause waits; none of it is dropped.
	media.KeepWhileHeld(home.LavalinkName)
	media.ReceiverSkip(home.LavalinkName,
		func() bool { queue.Lock(); defer queue.Unlock(); return len(queue.songs) > 0 },
		func(t media.Transport) {
			step := 1
			if t == media.TransportPrevious {
				step = -1
			}
			safe.Go("lavalink skip", func() {
				if err := Skip(step); err != nil {
					slog.Info("lavalink: no skip", "err", err)
				}
			})
		})
	// Stop means the queue too, also between two songs.
	media.Get().OnStop.Listen(func(struct{}) { forget() })
}

func forget() {
	queue.Lock()
	defer queue.Unlock()
	queue.songs, queue.at = nil, 0
	queue.run++
}

// Play replaces the queue with songs and returns once the first that can be played is making sound,
// with that song.
func Play(songs []lavalink.Track) (lavalink.Track, error) {
	once.Do(setUp)
	queue.Lock()
	queue.songs, queue.at = songs, 0
	queue.run++
	run := queue.run
	queue.Unlock()
	return playFrom(run, 0, 1, false)
}

// Skip moves step songs along the queue. Before the first song it starts that one again.
func Skip(step int) error {
	queue.Lock()
	to := max(queue.at+step, 0)
	if len(queue.songs) == 0 {
		queue.Unlock()
		return errors.New("there is no queue of songs to skip through")
	}
	if to >= len(queue.songs) {
		queue.Unlock()
		return errors.New("that was the last song in the queue")
	}
	queue.run++
	run := queue.run
	queue.Unlock()
	_, err := playFrom(run, to, step, false)
	return err
}

// errSuperseded is a start that something newer (another request, a skip, a stop) took the place of.
var errSuperseded = errors.New("something else was asked for meanwhile")

// playFrom plays the song at i, going on by step past any that cannot be played. onward is the queue
// moving on by itself, which gives way to whatever else has started playing since.
func playFrom(run, i, step int, onward bool) (lavalink.Track, error) {
	if step == 0 {
		step = 1
	}
	var failed error
	for {
		queue.Lock()
		if queue.run != run {
			queue.Unlock()
			return lavalink.Track{}, errSuperseded
		}
		if i < 0 || i >= len(queue.songs) {
			queue.Unlock()
			return lavalink.Track{}, failed
		}
		song := queue.songs[i]
		queue.at = i
		queue.Unlock()

		err := start(run, song, onward)
		// A refusal by the server is the same for every song, so the rest are not tried.
		if err == nil || errors.Is(err, errSuperseded) || errors.Is(err, lavalink.ErrPassword) || errors.Is(err, lavalink.ErrStream) {
			return song, err
		}
		slog.Warn("lavalink: a song could not be played", "err", err)
		failed = err
		i += step
	}
}

// start fetches and decodes song and, once there is sound, gives it to the speaker.
func start(run int, song lavalink.Track, onward bool) error {
	c := config.Get().Lavalink
	ctx, cancel := context.WithCancel(context.Background())
	// The whole song's context; only the wait for its first sound is bounded.
	patience := time.AfterFunc(startWait, cancel)

	body, err := lavalink.Client{URL: c.URL, Password: c.Password}.Audio(ctx, song)
	if err != nil {
		cancel()
		return err
	}
	in := fill(body)
	pcm, err := video.DecodeAudio(ctx, in, speaker.Rate, channels)
	if err != nil {
		cancel()
		in.Close()
		return err
	}
	src := &source{pcm: pcm, in: in, cancel: cancel, closed: make(chan struct{})}

	first := make([]byte, 4096)
	_ = pcm.SetReadDeadline(time.Now().Add(startWait))
	n, err := io.ReadAtLeast(pcm, first, channels*2)
	if !patience.Stop() || err != nil {
		src.Close()
		return errors.New("no sound came from that song")
	}
	src.first = first[:n]

	// Held across the hand-over, so a newer start cannot slip in between the check and the speaker.
	queue.Lock()
	defer queue.Unlock()
	playing, paused := media.Get().Playing()
	if queue.run != run || onward && (playing || paused) {
		src.Close()
		return errSuperseded
	}
	media.Get().PlayReceived(home.LavalinkName, src, speaker.Rate, channels)
	media.Get().SetReceivedTrack(home.LavalinkName, song.Title, song.Author, "")
	home.ReceivedArt(home.LavalinkName, song.Artwork)
	safe.Go("lavalink follow", func() { watch(run, src, song) })
	return nil
}

// watch tells the music page where the song is, and starts the next when it has played to its end.
func watch(run int, src *source, song lavalink.Track) {
	tick := time.NewTicker(follow)
	defer tick.Stop()
	for range tick.C {
		queue.Lock()
		current := queue.run == run
		queue.Unlock()
		if !current {
			return
		}
		heard, ours := media.Get().Heard(home.LavalinkName)
		if !ours {
			break
		}
		rate := 1.0
		if _, paused := media.Get().ScreenState(); paused {
			rate = 0
		}
		media.SetPosition(media.Position{Title: song.Title, At: time.Now(), Pos: heard, Dur: song.Length, Rate: rate})
	}
	media.ClearPosition()

	// Gone: played out, or stopped, or something else took the speaker, and only the first goes on.
	if playing, paused := media.Get().Playing(); !src.finished() || playing || paused {
		queue.Lock()
		if queue.run == run {
			queue.songs, queue.at = nil, 0
		}
		queue.Unlock()
		return
	}
	queue.Lock()
	next := queue.at + 1
	last := next >= len(queue.songs)
	queue.Unlock()
	if last {
		return
	}
	if _, err := playFrom(run, next, 1, true); err != nil && !errors.Is(err, errSuperseded) {
		slog.Warn("lavalink: the queue ended early", "err", err)
	}
}

// source is one song's decoded sound as the speaker reads it (media.PCMSource).
type source struct {
	first  []byte // read already, while waiting for the song to start
	pcm    *os.File
	in     io.Closer
	cancel context.CancelFunc

	mu     sync.Mutex
	ended  bool
	once   sync.Once
	closed chan struct{}
}

func (s *source) Read(p []byte) (int, error) {
	if len(s.first) > 0 {
		n := copy(p, s.first)
		s.first = s.first[n:]
		return n, nil
	}
	n, err := s.pcm.Read(p)
	if !errors.Is(err, io.EOF) || n > 0 {
		return n, err
	}
	select {
	case <-time.After(tail):
		s.mu.Lock()
		s.ended = true
		s.mu.Unlock()
		return 0, io.EOF
	case <-s.closed:
		return 0, os.ErrClosed
	}
}

// finished is whether the song was read to its end.
func (s *source) finished() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

func (s *source) SetReadDeadline(t time.Time) error { return s.pcm.SetReadDeadline(t) }

func (s *source) Close() error {
	var err error
	s.once.Do(func() {
		close(s.closed)
		s.cancel()
		s.in.Close()
		err = s.pcm.Close()
	})
	return err
}
