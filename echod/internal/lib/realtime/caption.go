package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// The person's words as they are said, for a screen. The voice model writes down what it heard only once
// the speech is over, so the same sound also goes to Gemini's transcription model, which writes as it
// goes. It only shows: what the voice model heard is what is answered. Nothing waits on it, and when it
// fails the words come at the end of speech, as they did without it.

const captionModel = "models/gemini-3.5-transcribe-live"

const (
	// captionQueue is how many pieces of sound may wait: past it, as when the connection is too slow,
	// sound is dropped rather than held against the conversation.
	captionQueue = 512
	// captionDial is how long the connection may take to open.
	captionDial = 10 * time.Second
)

// Captioner is one transcription session, kept for a conversation's follow-ups too.
type Captioner struct {
	sound  chan captionPiece
	closed chan struct{}
	once   sync.Once
}

// captionPiece is some sound, or with end set the speech being over.
type captionPiece struct {
	pcm []int16
	end bool
}

// Caption opens one, and calls show with everything heard of the present speech each time there is more.
// Of c only the key and the endpoint are used. It returns at once.
func Caption(c Config, show func(text string)) *Captioner {
	s := &Captioner{sound: make(chan captionPiece, captionQueue), closed: make(chan struct{})}
	go func() {
		if err := s.run(c, show); err != nil {
			select {
			case <-s.closed:
			default:
				slog.Warn("realtime: no words while speaking", "err", err)
			}
		}
	}()
	return s
}

// Audio takes a piece of the speech, 16 kHz mono. It does not keep pcm and never blocks.
func (s *Captioner) Audio(pcm []int16) { s.put(captionPiece{pcm: append([]int16(nil), pcm...)}) }

// EndOfSpeech says the person has finished.
func (s *Captioner) EndOfSpeech() { s.put(captionPiece{end: true}) }

// Close ends it.
func (s *Captioner) Close() { s.once.Do(func() { close(s.closed) }) }

func (s *Captioner) put(p captionPiece) {
	select {
	case s.sound <- p:
	default:
	}
}

func (s *Captioner) run(c Config, show func(string)) error {
	addr, header, err := (&gemini{}).address(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), captionDial)
	defer cancel()
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, addr, header)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	// Closing the connection ends a read or a write under way.
	go func() {
		select {
		case <-s.closed:
		case <-done:
		}
		_ = conn.Close()
	}()
	conn.SetReadLimit(1 << 20)

	if err := conn.WriteJSON(map[string]any{"setup": map[string]any{
		"model":                   captionModel,
		"inputAudioTranscription": map[string]any{},
		// The device says when somebody has finished, as it does for the voice model.
		"realtimeInputConfig": map[string]any{"automaticActivityDetection": map[string]any{"disabled": true}},
	}}); err != nil {
		return err
	}
	// The setup's answer, before which nothing is sent.
	_ = conn.SetReadDeadline(time.Now().Add(captionDial))
	if _, _, err := conn.ReadMessage(); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Time{})

	failed := make(chan error, 1)
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				failed <- err
				return
			}
			var m struct {
				ServerContent struct {
					Interim struct{ Text string } `json:"interimInputTranscription"`
					Final   struct{ Text string } `json:"inputTranscription"`
				} `json:"serverContent"`
			}
			if json.Unmarshal(raw, &m) != nil {
				continue
			}
			for _, text := range []string{m.ServerContent.Interim.Text, m.ServerContent.Final.Text} {
				if text != "" {
					show(text)
				}
			}
		}
	}()

	speaking := false
	send := func(v map[string]any) error { return conn.WriteJSON(map[string]any{"realtimeInput": v}) }
	for {
		select {
		case <-s.closed:
			return nil
		case err := <-failed:
			return err
		case p := <-s.sound:
			if p.end {
				if speaking {
					speaking = false
					err = send(map[string]any{"activityEnd": map[string]any{}})
				}
			} else {
				if !speaking {
					speaking = true
					if err := send(map[string]any{"activityStart": map[string]any{}}); err != nil {
						return err
					}
				}
				err = send(map[string]any{"audio": map[string]any{"data": pcmBase64(p.pcm), "mimeType": "audio/pcm;rate=16000"}})
			}
			if err != nil {
				return err
			}
		}
	}
}
