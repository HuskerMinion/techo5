package main

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func writeMonoWAV(t *testing.T, path string, rate int, samples []int16) {
	t.Helper()
	dataSize := len(samples) * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], 1) // mono
	binary.LittleEndian.PutUint32(buf[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(rate*2))
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	for i, s := range samples {
		binary.LittleEndian.PutUint16(buf[44+2*i:], uint16(s))
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

// With -mic file.wav, the fake loops the WAV's 16 kHz mono samples into mic.sock between
// mic.start and mic.stop, sets the voice-turn flag during a voice turn, and stops sending frames
// while muted via "state muted on".
func TestTheFakeStreamsMicWAV(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	oldPace := micFrameEvery
	micFrameEvery = 5 * time.Millisecond
	t.Cleanup(func() { micFrameEvery = oldPace })

	dir, err := os.MkdirTemp("", "afakemic")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	want := make([]int16, addonapi.MicFrameSamples)
	for i := range want {
		want[i] = int16(1000 + i)
	}
	wavPath := filepath.Join(dir, "room.wav")
	writeMonoWAV(t, wavPath, addonapi.MicSampleRate, want)

	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"soundai","version":"0.1.0","command":["soundai"],"ports":[],"root":false,
	 "memory_mb":40,"api":1,"capabilities":["mic.listen"]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runFake(man, "", filepath.Join(dir, "run"), "dot", nil, in, out, drawing{}, nil, wavPath)
	}()
	waitFor(t, out, "export TECHO5_ADDON_API=")
	apiPath := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, apiPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	micPath := filepath.Join(filepath.Dir(apiPath), addonapi.MicSocketName)
	mr, err := addonapi.DialMic(ctx, micPath)
	if err != nil {
		t.Fatalf("DialMic: %v", err)
	}
	defer mr.Close()

	st, err := c.MicStart(ctx)
	if err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Fatalf("MicStart = %+v, %v", st, err)
	}

	// Read a frame and verify the WAV samples arrive intact.
	f, err := mr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if !slices.Equal(f.Samples, want) {
		t.Errorf("samples[0..2] = %v, want %v", f.Samples[:3], want[:3])
	}

	// Muting via keyboard stops frames and reports muted status.
	_, _ = io.WriteString(keys, "state muted on\n")
	waitFor(t, out, "mic listening stopped")
	st, err = c.MicStatus(ctx)
	if err != nil || st.Flowing || st.Reason != addonapi.MicReasonMuted {
		t.Errorf("MicStatus while muted = %+v, %v", st, err)
	}

	if _, err := c.MicStop(ctx); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
