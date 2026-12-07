package yzrs

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

type Listen func() (<-chan []int16, func())
type PTTView struct {
	Connected bool
	Phase     string
	Wake      bool // phase 3B: a turn the wake word opened is listening
}
type PTT struct {
	Token, AllowedIP    string
	Listen              Listen
	Lease, MaxRecording time.Duration
	mu                  sync.Mutex
	connected           bool
	phase               string
	metricRequests      chan *metricRequest
	connectionDone      <-chan struct{}
	// Phase 2B: posts and route notices pushed by the PC bridge over this link.
	// Both run on the reader goroutine; the posts are validated again where
	// they are stored (normalizeTimeline), and route text is never logged.
	OnTimeline func(posts []Post, sync bool)
	OnRoute    func(dest, text string)
	// Phase 3B: a wake word detection asks the PC to open a turn.
	wakeRequests chan float64
	wakeTurn     bool
}

// wakeMessage tells the PC the wake word was heard. The PC opens the turn with
// the same start as F8; nothing about the audio before the detection is sent.
type wakeMessage struct {
	Op    string  `json:"op"`
	ID    string  `json:"id"`
	Score float64 `json:"score"`
}

// wakeStartWindow is how soon the PC's start must follow a wake for the turn
// to count as the wake word's (it shows the big listening sign).
const wakeStartWindow = 3 * time.Second

// Wake asks the PC to open a turn for a detection. It is false when no PC is
// connected or one is already pending.
func (p *PTT) Wake(score float64) bool {
	p.mu.Lock()
	ch := p.wakeRequests
	p.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- score:
		return true
	default:
		return false
	}
}

// Message size bounds. Commands keep the original 16KiB bound; timeline_sync
// carries up to MaxTimelineBytes of posts plus its envelope.
const maxCommand, maxSync = 16 * 1024, MaxTimelineBytes + 2048

type timelineMessage struct {
	Op    string `json:"op"`
	Post  *Post  `json:"post"`
	Posts []Post `json:"posts"`
	Dest  string `json:"dest"`
	Text  string `json:"text"`
}

// timelineOp handles the bridge's pushed messages. An invalid one is dropped
// and logged without its text; it never ends the connection.
func (p *PTT) timelineOp(op string, raw []byte) {
	var m timelineMessage
	if (op != "timeline_sync" && len(raw) > maxCommand) || json.Unmarshal(raw, &m) != nil {
		slog.Warn("yzrs timeline message rejected", "op", op, "reason", "size or shape")
		return
	}
	switch op {
	case "timeline_post":
		if m.Post == nil {
			slog.Warn("yzrs timeline message rejected", "op", op, "reason", "no post")
			return
		}
		if p.OnTimeline != nil {
			p.OnTimeline([]Post{*m.Post}, false)
		}
	case "timeline_sync":
		if p.OnTimeline != nil {
			p.OnTimeline(m.Posts, true)
		}
	case "route_notice":
		if m.Dest == "paste" {
			m.Text = "" // paste text never reaches the device's screen or logs
		}
		if !routeDest(m.Dest) || utf8.RuneCountInString(m.Text) > MaxPostText {
			slog.Warn("yzrs timeline message rejected", "op", op, "reason", "dest or text")
			return
		}
		if p.OnRoute != nil {
			p.OnRoute(m.Dest, m.Text)
		}
	}
}

// routeDest reports whether dest is one the PC bridge routes a spoken turn to.
func routeDest(dest string) bool {
	switch dest {
	case "muse", "cc", "memo", "paste":
		return true
	}
	return false
}

func (p *PTT) View() PTTView {
	p.mu.Lock()
	defer p.mu.Unlock()
	phase := p.phase
	if phase == "" {
		phase = "IDLE"
	}
	return PTTView{p.connected, phase, p.wakeTurn && phase == "LISTENING"}
}
func (p *PTT) setPhase(s string) { p.mu.Lock(); p.phase = s; p.mu.Unlock() }

type command struct {
	Op string `json:"op"`
	ID string `json:"id"`
}

type incomingCommand struct {
	command
	Metrics
}
type metricRequest struct {
	id     string
	ctx    context.Context
	result chan Metrics
}

// RequestMetrics uses the existing PC-IP-restricted authenticated TLS connection.
// It carries no command strings, and disconnect or timeout ends the request.
func (p *PTT) RequestMetrics(ctx context.Context) (Metrics, error) {
	inner, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	p.mu.Lock()
	requests, done := p.metricRequests, p.connectionDone
	p.mu.Unlock()
	if requests == nil {
		return Metrics{}, errors.New("PC unavailable")
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Metrics{}, errors.New("refresh unavailable")
	}
	job := &metricRequest{id: hex.EncodeToString(id[:]), ctx: inner, result: make(chan Metrics, 1)}
	select {
	case requests <- job:
	case <-done:
		return Metrics{}, errors.New("PC disconnected")
	case <-inner.Done():
		return Metrics{}, errors.New("PC timeout")
	}
	select {
	case result := <-job.result:
		return result, nil
	case <-done:
		return Metrics{}, errors.New("PC disconnected")
	case <-inner.Done():
		return Metrics{}, errors.New("PC timeout")
	}
}

var sessionID = regexp.MustCompile(`^[a-f0-9]{32}$`)

// Handler is served ONLY over TLS. No browser clients; exact PC IP and independent bearer token.
func (p *PTT) Handler(ctx context.Context) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if r.URL.Path != "/ptt" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if len(p.Token) < 32 || p.AllowedIP == "" || host != p.AllowedIP || r.Header.Get("Origin") != "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+p.Token)) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		p.mu.Lock()
		if p.connected {
			p.mu.Unlock()
			http.Error(w, "busy", 409)
			return
		}
		p.connected = true
		p.phase = "IDLE"
		p.mu.Unlock()
		defer func() { p.mu.Lock(); p.connected = false; p.phase = "IDLE"; p.mu.Unlock() }()
		conn, e := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, ReadBufferSize: 1024, WriteBufferSize: 1024}).Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer conn.Close()
		lease := p.Lease
		if lease <= 0 {
			lease = 6 * time.Second
		}
		maximum := p.MaxRecording
		if maximum <= 0 || maximum > 60*time.Second {
			maximum = 60 * time.Second
		}
		inner, cancel := context.WithCancel(ctx)
		defer cancel()
		requests := make(chan *metricRequest, 1)
		wakes := make(chan float64, 1)
		p.mu.Lock()
		p.metricRequests, p.connectionDone, p.wakeRequests = requests, inner.Done(), wakes
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.metricRequests, p.connectionDone, p.wakeRequests, p.wakeTurn = nil, nil, nil, false
			p.mu.Unlock()
		}()
		var wakeSent time.Time
		setWake := func(on bool) { p.mu.Lock(); p.wakeTurn = on; p.mu.Unlock() }
		commands := make(chan incomingCommand, 8)
		conn.SetReadLimit(maxSync)
		go func() {
			defer cancel()
			for {
				_ = conn.SetReadDeadline(time.Now().Add(lease))
				_, raw, err := conn.ReadMessage()
				if err != nil {
					return
				}
				var head struct {
					Op string `json:"op"`
				}
				if json.Unmarshal(raw, &head) != nil {
					return
				}
				switch head.Op {
				case "timeline_post", "timeline_sync", "route_notice":
					p.timelineOp(head.Op, raw)
					continue
				}
				var c incomingCommand
				if len(raw) > maxCommand || json.Unmarshal(raw, &c) != nil {
					return
				}
				select {
				case commands <- c:
				case <-inner.Done():
					return
				default:
					return
				}
			}
		}()
		// Close the socket on daemon shutdown, including a blocked reader.
		go func() { <-inner.Done(); _ = conn.Close() }()
		write := func(v any) bool {
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			return conn.WriteJSON(v) == nil
		}
		send := func(op, id string) bool { return write(command{op, id}) }
		if !send("ready", "") {
			return
		}
		var frames <-chan []int16
		var release func()
		stop := func() {
			if release != nil {
				release()
				release = nil
			}
			frames = nil
		}
		defer stop()
		var id, lastID string
		var pending *metricRequest
		var deadline <-chan time.Time
		var timer *time.Timer
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()
		// endTurn returns to IDLE after done, cancel or the turn's deadline.
		endTurn := func() {
			stop()
			if timer != nil {
				timer.Stop()
			}
			deadline = nil
			setWake(false)
			p.setPhase("IDLE")
			id = ""
		}
		for {
			select {
			case <-inner.Done():
				return
			case <-deadline:
				endTurn()
				if !send("aborted", lastID) {
					return
				}
			case c := <-commands:
				switch c.Op {
				case "dashboard_result":
					if pending != nil && c.ID == pending.id && pending.ctx.Err() == nil {
						pending.result <- c.Metrics
						pending = nil
					}
				case "ping":
					if !send("pong", "") {
						return
					}
				case "start":
					if id != "" || !sessionID.MatchString(c.ID) || c.ID == lastID {
						if !send("rejected", c.ID) {
							return
						}
						continue
					}
					id, lastID = c.ID, c.ID
					frames, release = p.Listen()
					setWake(!wakeSent.IsZero() && time.Since(wakeSent) < wakeStartWindow)
					wakeSent = time.Time{}
					p.setPhase("LISTENING")
					if timer != nil {
						timer.Stop()
					}
					timer = time.NewTimer(maximum)
					deadline = timer.C
					if !send("started", id) {
						return
					}
				case "stop":
					if id == "" || c.ID != id || frames == nil {
						if !send("rejected", c.ID) {
							return
						}
						continue
					}
					stop()
					setWake(false)
					p.setPhase("TRANSCRIBING")
					timer.Stop()
					timer = time.NewTimer(180 * time.Second)
					deadline = timer.C
					if !send("stopped", id) {
						return
					}
				case "done", "cancel":
					if id == "" || c.ID != id {
						if !send("rejected", c.ID) {
							return
						}
						continue
					}
					endTurn()
					if !send("idle", c.ID) {
						return
					}
				default:
					return
				}
			case score := <-wakes:
				// A turn already running wins; the detection is dropped, not queued.
				if id != "" {
					continue
				}
				wakeSent = time.Now()
				if !write(wakeMessage{"wake", "", math.Round(score*100) / 100}) {
					return
				}
			case job := <-requests:
				if job.ctx.Err() != nil {
					continue
				}
				if pending != nil && pending.ctx.Err() == nil {
					continue
				}
				pending = job
				if !send("dashboard_refresh", job.id) {
					return
				}
			case frame, ok := <-frames:
				if !ok {
					return
				}
				if len(frame) != 320 {
					return
				}
				pcm := make([]byte, 640)
				for i, s := range frame {
					binary.LittleEndian.PutUint16(pcm[i*2:], uint16(s))
				}
				_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if conn.WriteMessage(websocket.BinaryMessage, pcm) != nil {
					return
				}
			}
		}
	})
}
