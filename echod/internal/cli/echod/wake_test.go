package echod

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/detect"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// wakeTestdata is the engine's own models and clips.
var wakeTestdata = filepath.Join("..", "..", "..", "third_party", "microwakeword", "testdata")

// wavFile builds a WAV: a fmt chunk of the given kind, the chunks in extra, then the samples as data.
func wavFile(format, channels uint16, rate uint32, bits uint16, extra []byte, samples []int16) []byte {
	fmtChunk := make([]byte, 16)
	binary.LittleEndian.PutUint16(fmtChunk[0:], format)
	binary.LittleEndian.PutUint16(fmtChunk[2:], channels)
	binary.LittleEndian.PutUint32(fmtChunk[4:], rate)
	binary.LittleEndian.PutUint32(fmtChunk[8:], rate*uint32(channels)*uint32(bits)/8)
	binary.LittleEndian.PutUint16(fmtChunk[12:], channels*bits/8)
	binary.LittleEndian.PutUint16(fmtChunk[14:], bits)

	pcm := make([]byte, 2*len(samples))
	for i, s := range samples {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(s))
	}

	body := append([]byte("WAVE"), wavChunk("fmt ", fmtChunk)...)
	body = append(body, extra...)
	body = append(body, wavChunk("data", pcm)...)
	return append(wavChunk("RIFF", body)[:8], body...)
}

func wavChunk(id string, body []byte) []byte {
	out := binary.LittleEndian.AppendUint32([]byte(id), uint32(len(body)))
	out = append(out, body...)
	if len(body)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

func TestWAVSamples(t *testing.T) {
	want := []int16{0, 1, -1, 32767, -32768, 1234}

	good := map[string][]byte{
		"a plain 44-byte header": wavFile(1, 1, 16000, 16, nil, want),
		// What ffmpeg and sox write, and the engine's own clips have: 44 bytes in is not the audio.
		"a LIST chunk before the audio": wavFile(1, 1, 16000, 16, wavChunk("LIST", []byte("INFOISFT\x05\x00\x00\x00Lavf\x00")), want),
		"a chunk of odd length, padded": wavFile(1, 1, 16000, 16, wavChunk("note", []byte("odd")), want),
	}
	for name, data := range good {
		got, err := wavSamples(data)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(got) != len(want) {
			t.Errorf("%s: %d samples, want %d", name, len(got), len(want))
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: sample %d is %d, want %d", name, i, got[i], want[i])
			}
		}
	}

	extensible := wavFile(0xFFFE, 1, 16000, 16, nil, want)
	// Grow the fmt chunk to the extensible form's 40 bytes, with PCM as its sub-format.
	ext := append([]byte{}, extensible[:36]...)
	ext = append(ext, 22, 0, 16, 0, 4, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0x10, 0, 0x80, 0, 0, 0xAA, 0, 0x38, 0x9B, 0x71)
	ext = append(ext, extensible[36:]...)
	binary.LittleEndian.PutUint32(ext[16:], 40)
	if got, err := wavSamples(ext); err != nil || len(got) != len(want) {
		t.Errorf("an extensible header for PCM: %d samples, %v", len(got), err)
	}

	whole := wavFile(1, 1, 16000, 16, nil, want)
	bad := map[string]struct {
		data []byte
		says string
	}{
		"the wrong rate":             {wavFile(1, 1, 44100, 16, nil, want), "PCM, 44100 Hz, 1 channel(s), 16-bit"},
		"stereo":                     {wavFile(1, 2, 16000, 16, nil, want), "PCM, 16000 Hz, 2 channel(s), 16-bit"},
		"24-bit":                     {wavFile(1, 1, 16000, 24, nil, want), "PCM, 16000 Hz, 1 channel(s), 24-bit"},
		"float":                      {wavFile(3, 1, 16000, 32, nil, want), "IEEE float, 16000 Hz, 1 channel(s), 32-bit"},
		"cut short in the audio":     {whole[:len(whole)-5], `its "data" chunk says 12 bytes and 7 are there`},
		"cut short in a header":      {whole[:40], "ends inside a chunk's header"},
		"cut short before the audio": {whole[:36], "no data chunk"},
		"no fmt chunk":               {append(wavChunk("RIFF", nil)[:8], append([]byte("WAVE"), wavChunk("data", make([]byte, 8))...)...), "no fmt chunk"},
		"a short fmt chunk":          {append(wavChunk("RIFF", nil)[:8], append([]byte("WAVE"), wavChunk("fmt ", make([]byte, 8))...)...), "fmt chunk is 8 bytes"},
		"not a WAV":                  {[]byte("OggS, or anything else that is long enough"), "not a WAV file"},
		"nothing":                    {nil, "not a WAV file"},
	}
	for name, c := range bad {
		got, err := wavSamples(c.data)
		if err == nil {
			t.Errorf("%s: read as %d samples of audio", name, len(got))
			continue
		}
		if !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: the refusal %q does not say %q", name, err, c.says)
		}
	}
	for name, c := range bad {
		if strings.Contains(c.says, "Hz") && !strings.Contains(mustErr(t, c.data), "it has to be PCM, 16000 Hz, mono, 16-bit") {
			t.Errorf("%s: the refusal does not say what the audio has to be", name)
		}
	}
}

func mustErr(t *testing.T, data []byte) string {
	t.Helper()
	_, err := wavSamples(data)
	if err == nil {
		t.Fatal("no error")
	}
	return err.Error()
}

// heard is a detector that keeps what it was fed and fires on a sample at or over at.
type heard struct {
	samples []int16
	at      int16
	score   float64
}

func (h *heard) ProcessAudio(samples []int16) bool {
	h.samples = append(h.samples, samples...)
	hit := false
	for _, s := range samples {
		if s >= h.at {
			hit = true
		}
	}
	if hit {
		h.score = 1
	}
	return hit
}

func (h *heard) SlidingAverage() float64 { return h.score }
func (h *heard) Err() error              { return nil }

// --gain reaches the detector with --wav as it does with the microphones: it was read and dropped.
func TestWakeFromWAVAppliesGain(t *testing.T) {
	samples := make([]int16, 3*mic.FrameSamples)
	for i := range samples {
		samples[i] = 100
	}
	samples[mic.FrameSamples] = -20000
	path := filepath.Join(t.TempDir(), "level.wav")
	if err := os.WriteFile(path, wavFile(1, 1, 16000, 16, nil, samples), 0o600); err != nil {
		t.Fatal(err)
	}

	for gain, want := range map[float64][2]int16{1: {100, -20000}, 4: {400, -32768}, 0.5: {50, -10000}} {
		det, out := &heard{at: 400}, &bytes.Buffer{}
		if err := wakeFromWAV(out, det, path, gain, 0.85); err != nil {
			t.Fatal(err)
		}
		if len(det.samples) != len(samples) {
			t.Fatalf("gain %v: the detector was fed %d samples of %d", gain, len(det.samples), len(samples))
		}
		if det.samples[0] != want[0] || det.samples[mic.FrameSamples] != want[1] {
			t.Errorf("gain %v: the detector was fed %d and %d, want %d and %d (clipped, not wrapped)",
				gain, det.samples[0], det.samples[mic.FrameSamples], want[0], want[1])
		}
		// Only at x4 does the level reach what this detector fires on, and it stays there: one
		// detection, not one per frame.
		detections := "0 detections at cutoff 0.85"
		if gain == 4 {
			detections = "1 detections at cutoff 0.85, peak score 1.000 at 0.00s"
		}
		if !strings.Contains(out.String(), detections) {
			t.Errorf("gain %v: want %q in:\n%s", gain, detections, out)
		}
	}
}

func TestWakeFromWAVRefusesLessThanAFrame(t *testing.T) {
	path := filepath.Join(t.TempDir(), "short.wav")
	if err := os.WriteFile(path, wavFile(1, 1, 16000, 16, nil, make([]int16, 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	err := wakeFromWAV(&bytes.Buffer{}, &heard{}, path, 1, 0.85)
	if err == nil || !strings.Contains(err.Error(), "less than one 20ms frame") {
		t.Errorf("100 samples: %v", err)
	}
}

func TestPickWakeModel(t *testing.T) {
	models := []wake.Model{
		{ID: "alexa", Kind: wake.KindMicroWakeWord},
		{ID: "glados", Kind: wake.KindOpenWakeWord},
		{ID: "hey_jarvis", Kind: wake.KindMicroWakeWord},
	}

	for _, c := range []struct{ id, slot0, want string }{
		{"", "hey_jarvis", "hey_jarvis"},      // Wake word 1's
		{"", "", "alexa"},                     // none chosen: the first installed, as the agent picks
		{"", "gone", "alexa"},                 // a stale choice
		{"hey_jarvis", "alexa", "hey_jarvis"}, // asked for
		{"glados", "alexa", "glados"},
	} {
		m, err := pickWakeModel(models, c.id, c.slot0, "/models")
		if err != nil || m.ID != c.want {
			t.Errorf("--model %q with Wake word 1 at %q: %q, %v; want %q", c.id, c.slot0, m.ID, err, c.want)
		}
	}

	_, err := pickWakeModel(models, "hey_jarvs", "alexa", "/models")
	if err == nil {
		t.Fatal("an id that is not installed picked a model")
	}
	for _, want := range []string{`"hey_jarvs"`, "alexa (microWakeWord)", "glados (openWakeWord)", "hey_jarvis (microWakeWord)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q does not say %s", err, want)
		}
	}

	if _, err := pickWakeModel(nil, "", "alexa", "/models"); err == nil || !strings.Contains(err.Error(), "/models") {
		t.Errorf("no models installed: %v", err)
	}
}

func TestWakeCutoff(t *testing.T) {
	saved := config.Wake{Words: []config.WakeWord{
		{ID: "okay_nabu", Threshold: 0.7},
		{ID: "hey_jarvis", Threshold: 0.93},
	}}
	for _, c := range []struct {
		id     string
		cutoff float64
		from   string
	}{
		{"okay_nabu", 0.7, "Wake word 1's threshold"},
		{"hey_jarvis", 0.93, "Wake word 2's threshold"},
		{"alexa", config.DefaultThreshold, "the default threshold"},
	} {
		if cutoff, from := wakeCutoff(saved, c.id); cutoff != c.cutoff || from != c.from {
			t.Errorf("%s: cutoff %v from %q, want %v from %q", c.id, cutoff, from, c.cutoff, c.from)
		}
	}
	// A slot with no word in it, or a threshold never saved, is not a cutoff of nothing.
	empty := config.Wake{Words: []config.WakeWord{{ID: ""}, {ID: "alexa"}}}
	for _, id := range []string{"", "alexa"} {
		if cutoff, _ := wakeCutoff(empty, id); cutoff != config.DefaultThreshold {
			t.Errorf("%q: cutoff %v, want the default", id, cutoff)
		}
	}
	// "Home Assistant" has a default of its own, in a slot nobody changed as in none.
	untouched := config.Wake{Words: []config.WakeWord{{ID: "home_assistant", Threshold: config.DefaultThreshold}}}
	for _, saved := range []config.Wake{untouched, empty} {
		if cutoff, _ := wakeCutoff(saved, "home_assistant"); cutoff != config.HomeAssistantDefaultThreshold {
			t.Errorf("home_assistant: cutoff %v, want its own default", cutoff)
		}
	}
}

func TestCrossingsCountAWordOnce(t *testing.T) {
	c := crossings{cutoff: 0.85}
	// A frame with no inference in it reports no hit while the score is still over the cutoff.
	frames := []struct {
		hit   bool
		score float64
	}{{false, 0.2}, {true, 0.9}, {false, 0.9}, {true, 0.95}, {false, 0.5}, {false, 0.5}, {true, 0.86}, {false, 0.1}}
	var started []int
	for i, f := range frames {
		if c.add(f.hit, f.score) {
			started = append(started, i)
		}
	}
	if c.n != 2 || len(started) != 2 || started[0] != 1 || started[1] != 6 {
		t.Errorf("%d detections, starting at frames %v; want 2, at 1 and 6", c.n, started)
	}
}

// runWake runs the command against a model directory holding the engine's own models, with the saved
// settings in settings (JSON; empty for a device never set up).
func runWake(t *testing.T, settings string, args ...string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	for _, id := range []string{"alexa", "hey_jarvis"} {
		raw, err := os.ReadFile(filepath.Join(wakeTestdata, id+".tflite"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".tflite"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "config.json")
	if settings != "" {
		if err := os.WriteFile(path, []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	defer config.UseWithRestore(path)()

	var out bytes.Buffer
	c := newWakeCmd()
	c.SetOut(&out)
	c.SetErr(&out)
	c.SilenceUsage, c.SilenceErrors = true, true
	c.SetArgs(append([]string{"--models", dir}, args...))
	err := c.Execute()
	return out.String(), err
}

// The whole tool on a clip of the word: it says which model it scored and at what cutoff, finds the
// word once, and gives the peak. Before, the cutoff was 0.00 and every frame was a detection.
func TestWakeToolOnAClip(t *testing.T) {
	clip := filepath.Join(wakeTestdata, "hey_jarvis.wav")

	out, err := runWake(t, "", "--model", "hey_jarvis", "--wav", clip)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`model hey_jarvis: "Hey Jarvis", microWakeWord, cutoff 0.85 (the default threshold)`,
		"gain x1.00",
		" 1 detections at cutoff 0.85, peak score ",
		"DETECTED at ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "peak score 0.000") {
		t.Errorf("no peak score:\n%s", out)
	}

	// The same clip with the level taken away scores nothing: --gain is applied to a file.
	out, err = runWake(t, "", "--model", "hey_jarvis", "--wav", clip, "--gain", "0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, " 0 detections at cutoff 0.85") || !strings.Contains(out, "gain x0.00") {
		t.Errorf("--gain 0 still detected:\n%s", out)
	}

	// Another model on the same clip, by id: it is named, and it does not hear its own word.
	out, err = runWake(t, "", "--model", "alexa", "--wav", clip)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `model alexa: "Alexa"`) || !strings.Contains(out, " 0 detections at cutoff 0.85") {
		t.Errorf("--model alexa on a Hey Jarvis clip:\n%s", out)
	}
}

// With no --model it is Wake word 1's, held to the threshold saved for that slot, and it says both.
func TestWakeToolUsesTheSlotsModelAndThreshold(t *testing.T) {
	clip := filepath.Join(wakeTestdata, "hey_jarvis.wav")
	settings := `{"wake":{"words":[{"id":"hey_jarvis","threshold":0.6},{"id":"alexa","threshold":0.95}]}}`

	out, err := runWake(t, settings, "--wav", clip)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `model hey_jarvis: "Hey Jarvis", microWakeWord, cutoff 0.60 (Wake word 1's threshold)`) ||
		!strings.Contains(out, " detections at cutoff 0.60") {
		t.Errorf("Wake word 1's model and threshold are not what was scored:\n%s", out)
	}

	out, err = runWake(t, settings, "--model", "alexa", "--wav", clip)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "cutoff 0.95 (Wake word 2's threshold)") {
		t.Errorf("Wake word 2's threshold is not what alexa was held to:\n%s", out)
	}
}

func TestWakeToolRefusals(t *testing.T) {
	clip := filepath.Join(wakeTestdata, "hey_jarvis.wav")

	_, err := runWake(t, "", "--model", "hey_mycroft", "--wav", clip)
	if err == nil || !strings.Contains(err.Error(), "alexa (microWakeWord), hey_jarvis (microWakeWord)") {
		t.Errorf("a model that is not installed: %v", err)
	}

	stereo := filepath.Join(t.TempDir(), "stereo.wav")
	if err := os.WriteFile(stereo, wavFile(1, 2, 48000, 16, nil, make([]int16, 9600)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = runWake(t, "", "--model", "hey_jarvis", "--wav", stereo)
	if err == nil || !strings.Contains(err.Error(), "48000 Hz, 2 channel(s), 16-bit") {
		t.Errorf("a 48 kHz stereo file: %v", err)
	}
}

// An openWakeWord model is refused by name and engine, and the list of what can be scored says which
// engine runs each.
func TestWakeToolNamesAnOpenWakeWordModel(t *testing.T) {
	glados := wake.Model{ID: "glados", Phrase: "GLaDOS", Kind: wake.KindOpenWakeWord}
	if got := engineOf(glados); got != "openWakeWord" {
		t.Errorf("engineOf: %q", got)
	}
	_, err := detect.NewDetector(glados, 0.85)
	if err == nil || !strings.Contains(err.Error(), `glados ("GLaDOS") is an openWakeWord model`) {
		t.Errorf("an openWakeWord model: %v", err)
	}
	list := wakeModelList([]wake.Model{glados, {ID: "alexa", Kind: wake.KindMicroWakeWord}})
	if list != "glados (openWakeWord), alexa (microWakeWord)" {
		t.Errorf("the list: %q", list)
	}
}
