//go:build linux

package asp

import (
	"bytes"
	"context"
	"testing"
)

func echoSession(t *testing.T, behavior string, withOptIn bool) (*Session, error) {
	t.Helper()
	root, _, env := fixture(t, selfExecutable(t))
	defer root.Close()
	env = append(env, "ASP_TEST_BEHAVIOR="+behavior)
	if withOptIn {
		env = append(env, StateEnv)
	}
	return startFixture(t, context.Background(), root, supported(), env)
}

func TestA6HelperGetsTheStateHeaderBeforeThePCM(t *testing.T) {
	s, err := echoSession(t, "echo-a6", true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !s.Stateful() {
		t.Fatal("0xA6 session is not stateful")
	}
	for _, flags := range []uint16{
		0, StateSpeakerPlaying, StateVoiceTurn, StateListening, StateReplying,
		StateSpeakerPlaying | StateReplying | StateVoiceTurn,
	} {
		out, err := s.ExchangeState(context.Background(), flags, pcm())
		if err != nil {
			t.Fatal(err)
		}
		want := StateHeader(flags)
		if !bytes.Equal(out[:4], want[:]) || out[2] != 0 || out[3] != 0 || out[4] != 1 {
			t.Fatalf("flags %#x: helper read % x, env %d", flags, out[:5], out[4])
		}
	}
}

func TestStateFlagBitValues(t *testing.T) {
	for flag, bit := range map[uint16]uint16{StateSpeakerPlaying: 1, StateVoiceTurn: 2, StateListening: 4, StateReplying: 8} {
		h := StateHeader(flag)
		if h[0] != byte(bit) || h[1] != 0 || h[2] != 0 || h[3] != 0 {
			t.Fatalf("flag %#x header % x", flag, h)
		}
	}
}

func TestA5HelperSeesNoHeader(t *testing.T) {
	s, err := echoSession(t, "echo-a5", true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Stateful() {
		t.Fatal("0xA5 session is stateful")
	}
	// Flags are ignored: the helper's first bytes are the start of the PCM, as before.
	for _, flags := range []uint16{0, StateSpeakerPlaying | StateReplying} {
		out, err := s.ExchangeState(context.Background(), flags, pcm())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out[:4], pcm()[0][:4]) {
			t.Fatalf("0xA5 helper read % x, want the PCM start", out[:4])
		}
	}
	out, err := s.Exchange(context.Background(), pcm())
	if err != nil || !bytes.Equal(out[:4], pcm()[0][:4]) {
		t.Fatalf("Exchange: %v % x", err, out[:4])
	}
}

func TestA6WithoutTheOptInAndUnknownReadyAreRefused(t *testing.T) {
	if s, err := echoSession(t, "echo-a6", false); err == nil {
		s.Close()
		t.Fatal("0xA6 READY without TECHO5_ASP_STATE was accepted")
	}
	if s, err := echoSession(t, "bad-ready", true); err == nil {
		s.Close()
		t.Fatal("unknown READY byte was accepted")
	}
}
