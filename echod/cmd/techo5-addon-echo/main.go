// Command techo5-addon-echo is a test add-on for live voice (talk1, docs/addon-api.md): it says back what it
// heard, and stops when somebody talks over it. It uses no service, keeps no sound, and logs what a run on a
// device is to show: how often the device took its own voice for a person, and how much of an answer was heard
// before one cut in.
package main

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	c, err := addonapi.Dial(ctx, "")
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.TalkReady(ctx, true, ""); err != nil {
		return err
	}
	log.Print("ready")
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-c.Events():
			if !ok {
				return errors.New("the device is gone")
			}
			if st, ok := addonapi.TalkStartOf(e); ok {
				log.Printf("turn %d: %d seconds at most, tells a person from its speaker: %v", st.Turn, st.Seconds, st.NearSpeech)
				go func() {
					if err := turn(ctx, c, st, ""); err != nil {
						log.Printf("turn %d: %v", st.Turn, err)
					}
				}()
			}
			if en, ok := addonapi.TalkEndedOf(e); ok {
				log.Printf("turn %d is over: %s", en.Turn, en.Reason)
			}
		}
	}
}

// turn is one conversation, until the device ends it.
func turn(ctx context.Context, c *addonapi.Client, st addonapi.TalkStart, dir string) error {
	tk, err := c.DialTalk(ctx, st, dir)
	if err != nil {
		return err
	}
	defer tk.Close()
	opened := time.Now()
	var (
		e     echo
		seq   uint64
		lost  uint64
		heard int
		said  chan struct{} // closed once the answer has been sent
		buf   = make([]int16, addonapi.MicFrameSamples)
	)
	for {
		f, err := tk.Hear(buf)
		if errors.Is(err, io.EOF) {
			log.Printf("turn %d: %d frames heard, %d lost; while it spoke, the device heard a person in %d of %d frames and could not tell in %d",
				st.Turn, heard, lost, e.near, e.speaking, e.unknown)
			return nil
		}
		if err != nil {
			return err
		}
		if heard == 0 {
			log.Printf("turn %d: the first sound came %d ms after the start", st.Turn, time.Since(opened).Milliseconds())
		}
		heard++
		if seq != 0 && f.Seq > seq+1 {
			lost += f.Seq - seq - 1
		}
		seq = f.Seq
		sent := false
		if said != nil {
			select {
			case <-said:
				sent = true
			default:
			}
		}
		switch what, answer := e.hear(f, sent); what {
		case say:
			log.Printf("turn %d: says back %.1f seconds", st.Turn, float64(len(answer))/addonapi.MicSampleRate)
			done := make(chan struct{})
			said = done
			go func() {
				defer close(done)
				if _, err := tk.State(ctx, addonapi.TalkSpeaking); err != nil {
					return // the turn is over
				}
				_ = tk.Say(answer, addonapi.MicSampleRate, true)
			}()
		case cut:
			go func() {
				out, err := tk.Flush(ctx)
				if err != nil {
					return
				}
				log.Printf("turn %d: cut off after %d ms, %d ms not heard", st.Turn, out.PlayedMS, out.DroppedMS)
				_, _ = tk.State(ctx, addonapi.TalkListening)
			}()
		case quiet:
			go func() { _, _ = tk.State(ctx, addonapi.TalkListening) }()
		}
	}
}
