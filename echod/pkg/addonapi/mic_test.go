package addonapi

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"slices"
	"testing"
)

func TestMicFrameRoundTrip(t *testing.T) {
	samples := make([]int16, MicFrameSamples)
	for i := range samples {
		samples[i] = int16(i*100 - 16000)
	}
	var buf bytes.Buffer
	flags := MicFlagSpeakerPlaying | MicFlagVoiceTurn
	if err := WriteMicFrame(&buf, 42, flags, samples); err != nil {
		t.Fatalf("WriteMicFrame: %v", err)
	}
	if buf.Len() != MicPacketSize {
		t.Fatalf("encoded size = %d, want %d", buf.Len(), MicPacketSize)
	}

	// Verify exact wire layout: big-endian seq/flags/samples, little-endian signed int16 PCM.
	raw := buf.Bytes()
	if got := binary.BigEndian.Uint64(raw[0:8]); got != 42 {
		t.Errorf("wire seq = %d, want 42", got)
	}
	if got := binary.BigEndian.Uint16(raw[8:10]); got != flags {
		t.Errorf("wire flags = %#x, want %#x", got, flags)
	}
	if got := binary.BigEndian.Uint16(raw[10:12]); got != MicFrameSamples {
		t.Errorf("wire samples = %d, want %d", got, MicFrameSamples)
	}
	if got := int16(binary.LittleEndian.Uint16(raw[12:14])); got != samples[0] {
		t.Errorf("wire sample[0] = %d, want %d", got, samples[0])
	}

	got, err := ReadMicFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadMicFrame: %v", err)
	}
	if got.Seq != 42 || got.Flags != flags || !got.SpeakerPlaying() || !got.VoiceTurn() {
		t.Errorf("header = %+v", got)
	}
	if !slices.Equal(got.Samples, samples) {
		t.Errorf("decoded samples mismatch")
	}
}

func TestMicReaderMultipleAndErrors(t *testing.T) {
	s1 := make([]int16, MicFrameSamples)
	s2 := make([]int16, MicFrameSamples)
	s1[0], s1[MicFrameSamples-1] = -32768, 32767
	s2[0], s2[MicFrameSamples-1] = 1234, -5678

	var buf bytes.Buffer
	if err := WriteMicFrame(&buf, 1, MicFlagSpeakerPlaying, s1); err != nil {
		t.Fatal(err)
	}
	if err := WriteMicFrame(&buf, 5, MicFlagVoiceTurn, s2); err != nil {
		t.Fatal(err)
	}

	mr := NewMicReader(&buf)
	dst := make([]int16, MicFrameSamples)
	f1, err := mr.ReadFrameInto(dst)
	if err != nil {
		t.Fatalf("frame 1: %v", err)
	}
	if f1.Seq != 1 || !f1.SpeakerPlaying() || f1.VoiceTurn() || f1.Samples[0] != -32768 || f1.Samples[MicFrameSamples-1] != 32767 {
		t.Errorf("frame 1 = %+v", f1)
	}
	f2, err := mr.ReadFrameInto(dst)
	if err != nil {
		t.Fatalf("frame 2: %v", err)
	}
	if f2.Seq != 5 || f2.SpeakerPlaying() || !f2.VoiceTurn() || f2.Samples[0] != 1234 || f2.Samples[MicFrameSamples-1] != -5678 {
		t.Errorf("frame 2 = %+v", f2)
	}
	if _, err := mr.ReadFrameInto(dst); err != io.EOF {
		t.Errorf("after last frame: err = %v, want io.EOF", err)
	}

	// Wrong sample count on encode is refused.
	if _, err := EncodeMicFrame(nil, 1, 0, make([]int16, 10)); err == nil {
		t.Error("EncodeMicFrame accepted wrong sample count")
	}
	// Wrong sample count in wire header is refused.
	var bad [MicPacketSize]byte
	binary.BigEndian.PutUint64(bad[0:8], 1)
	binary.BigEndian.PutUint16(bad[10:12], 160)
	if _, err := ReadMicFrame(bytes.NewReader(bad[:])); err == nil {
		t.Error("ReadMicFrame accepted unexpected sample count")
	}
	// Truncated payload returns ErrUnexpectedEOF.
	if _, err := ReadMicFrame(bytes.NewReader(bad[:MicHeaderSize-1])); err == nil {
		t.Error("ReadMicFrame accepted truncated header")
	}
}

func TestMicStateOf(t *testing.T) {
	b, _ := json.Marshal(MicState{Flowing: true, Reason: MicReasonStarted})
	st, ok := MicStateOf(Event{Event: EventMicState, Data: b})
	if !ok || !st.Flowing || st.Reason != MicReasonStarted {
		t.Errorf("MicStateOf = %+v, %v", st, ok)
	}
	if _, ok := MicStateOf(Event{Event: EventVoice, Data: b}); ok {
		t.Error("MicStateOf decoded non-mic event")
	}
	if !slices.Contains(Capabilities, CapMicListen) {
		t.Error("Capabilities missing CapMicListen")
	}
}
