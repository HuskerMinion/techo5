package echod

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/detect"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mwwfront"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func newWakeCmd() *cobra.Command {
	var (
		dir     string
		secs    float64
		wav     string
		gain    float64
		compare bool
		modelID string
	)

	c := &cobra.Command{
		Use:   "wake",
		Short: "Listen for a wake word and report detections",
		Long: "Runs microWakeWord over the microphone array and prints every detection with the\n" +
			"sliding-window score, plus how long inference takes per frame.\n\n" +
			"The model is a .tflite file on the device: Wake word 1's, or the one --model names by its id.\n" +
			"The first line says which. A detection is the score reaching the model's threshold: the one\n" +
			"saved for the wake word slot the model is in, or the default for a model in neither slot.\n" +
			"openWakeWord models are not scored by this tool.\n\n" +
			"With --wav the audio is a file, PCM at 16 kHz, mono, 16-bit, and --gain applies to it as it\n" +
			"does to the microphone.\n\n" +
			"Nothing is sent anywhere. The feature front end is\n" +
			"the daemon's: the exact one on the Echo Dot 5th gen or when TECHO5_WAKE_FRONTEND=exact is set,\n" +
			"the approximate one elsewhere or when it is set to approx.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			models, err := wake.Installed(dir)
			if err != nil {
				return err
			}

			saved := config.Get().Wake
			m, err := pickWakeModel(models, modelID, saved.Slot(0).ID, dir)
			if err != nil {
				return err
			}
			cutoff, from := wakeCutoff(saved, m.ID)

			det, err := detect.NewDetector(m, cutoff)
			if err != nil {
				if m.Kind == wake.KindOpenWakeWord {
					return fmt.Errorf("%w; --model takes one of: %s", err, wakeModelList(models))
				}
				return err
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "model %s: %q, %s, cutoff %.2f (%s), window %d, step %dms, front end %s\n",
				m.ID, m.Phrase, engineOf(m), cutoff, from, m.Config.SlidingWindowSize,
				mwwfront.StepMs(m.Config.FeaturesStepMs), detect.FrontEnd(m))

			if wav != "" {
				return wakeFromWAV(out, det, wav, gain, cutoff)
			}

			source, err := mic.Acquire()
			if err != nil {
				return err
			}
			defer source.Close()

			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			go func() {
				if err := source.Run(ctx); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), "capture stopped:", err)
				}
			}()

			if compare {
				return compareMixes(ctx, out, source, m, cutoff, int(secs*1000)/20)
			}

			frames, unlisten := source.Listen("tools wake")
			defer unlisten()

			fmt.Fprintf(out, "listening on the center mic for %.0fs, gain x%.2f\n", secs, gain)

			deadline := time.Now().Add(time.Duration(secs * float64(time.Second)))
			var (
				processed int
				spent     time.Duration
				worst     time.Duration
				hits      = crossings{cutoff: cutoff}
				best      float64
				loudest   = math.Inf(-1)
				clipped   int
			)

			for time.Now().Before(deadline) {
				select {
				case <-ctx.Done():
					return nil
				case frame, ok := <-frames:
					if !ok {
						return nil
					}
					if gain != 1 {
						frame = amplify(frame, gain)
					}

					start := time.Now()
					hit := det.ProcessAudio(frame)
					took := time.Since(start)

					// A miss is invisible otherwise, and the interesting question is how close it
					// came, so report the peak score and level between hits.
					if s := det.SlidingAverage(); s > best {
						best = s
					}
					if lvl := peak(frame); lvl > loudest {
						loudest = lvl
					}
					clipped += clipping(frame)
					if processed%50 == 0 {
						fmt.Fprintf(out, "  best score %.3f, loudest %6.1f dBFS, clipped %d samples\n",
							best, loudest, clipped)
						best, loudest, clipped = 0, math.Inf(-1), 0
					}

					processed++
					spent += took
					if took > worst {
						worst = took
					}
					if hits.add(hit, det.SlidingAverage()) {
						fmt.Fprintf(out, "  DETECTED  score %.3f  (%d)\n", det.SlidingAverage(), hits.n)
					}
				}
			}

			if processed == 0 {
				return fmt.Errorf("no frames arrived")
			}

			// Frames are 20 ms of audio, so the real-time budget per frame is 20 ms.
			avg := spent / time.Duration(processed)
			fmt.Fprintf(out, "\n%d frames, %d detections at cutoff %.2f\n", processed, hits.n, cutoff)
			fmt.Fprintf(out, "inference: avg %s, worst %s, %.1f%% of real time\n",
				avg.Round(time.Microsecond), worst.Round(time.Microsecond),
				100*float64(avg)/float64(20*time.Millisecond))
			return nil
		},
	}

	c.Flags().StringVar(&dir, "models", layout.ModelDir, "directory of installed models")
	c.Flags().StringVar(&modelID, "model", "", "id of the model to score (default: Wake word 1's)")
	c.Flags().Float64Var(&secs, "seconds", 30, "how long to listen")
	c.Flags().Float64Var(&gain, "gain", 1, "multiply the audio before detection, to test level")
	c.Flags().BoolVar(&compare, "compare", false, "score several channel mixes on the same audio")
	c.Flags().StringVar(&wav, "wav", "", "run against a WAV (PCM, 16 kHz, mono, 16-bit) instead of the microphones")
	return c
}

// pickWakeModel is the model the tool scores: the one asked for by id, or with no id the agent's own
// selection for Wake word 1 (slot0, from the saved config), which falls to the first one installed when
// that is not there. An id that is not installed is an error that lists the ones that are, never a
// quiet substitute: the scores would be read as the wrong model's.
func pickWakeModel(models []wake.Model, id, slot0, dir string) (wake.Model, error) {
	if len(models) == 0 {
		return wake.Model{}, fmt.Errorf("no wake word models in %s", dir)
	}
	if id == "" {
		return wake.Pick(models, slot0), nil
	}
	m, ok := wake.Find(models, id)
	if !ok {
		return wake.Model{}, fmt.Errorf("no model %q in %s; --model takes one of: %s", id, dir, wakeModelList(models))
	}
	return m, nil
}

// wakeModelList is the installed models by id, each with the engine that runs it.
func wakeModelList(models []wake.Model) string {
	ids := make([]string, len(models))
	for i, m := range models {
		ids[i] = fmt.Sprintf("%s (%s)", m.ID, engineOf(m))
	}
	return strings.Join(ids, ", ")
}

// engineOf names the engine that runs a model.
func engineOf(m wake.Model) string {
	_, name, _ := strings.Cut(detect.EngineName(m.Kind), " ")
	return name
}

// wakeCutoff is the score the daemon holds a model to in a quiet room, and where it comes from: the
// threshold saved for the wake word slot the model is chosen in, or the default for a model in none.
// A model's own file gives none (wake.load), so without this every frame counted as a detection.
func wakeCutoff(saved config.Wake, id string) (cutoff float64, from string) {
	for i, w := range saved.Words {
		if w.ID == id && id != "" && w.Threshold > 0 {
			return w.ThresholdAt(), fmt.Sprintf("Wake word %d's threshold", i+1)
		}
	}
	return config.DefaultThresholdFor(id), "the default threshold"
}

// crossings counts detections as the daemon would see them: once each time the score reaches the cutoff,
// not once per frame it stays there, which is several for one word said once. A detector reports a hit
// only on a frame that ran an inference, and not every 20 ms frame does, so a detection lasts until the
// score is back under the cutoff rather than until the first frame without a hit.
type crossings struct {
	cutoff float64
	n      int
	over   bool
}

// add takes one frame's result and the score after it, and reports whether a detection starts on it.
func (c *crossings) add(hit bool, score float64) bool {
	if score < c.cutoff {
		c.over = false
	}
	if !hit || c.over {
		return false
	}
	c.over = true
	c.n++
	return true
}

// wakeScorer is what the tool asks of a detector: detect.Detector, or a stand-in in a test.
type wakeScorer interface {
	ProcessAudio(samples []int16) bool
	SlidingAverage() float64
	Err() error
}

// wakeFromWAV checks the model and the interpreter without the microphones in the way.
func wakeFromWAV(out io.Writer, det wakeScorer, path string, gain, cutoff float64) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	samples, err := wavSamples(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	frames := len(samples) / mic.FrameSamples
	if frames == 0 {
		return fmt.Errorf("%s: %d samples is less than one 20ms frame", path, len(samples))
	}
	if gain != 1 {
		samples = amplify(samples, gain)
	}
	fmt.Fprintf(out, "%s: %d samples, %.2fs at 16 kHz, gain x%.2f, loudest %.1f dBFS, clipped %d samples\n",
		path, len(samples), float64(len(samples))/mic.Rate, gain, peak(samples), clipping(samples))

	var (
		hits   = crossings{cutoff: cutoff}
		spent  time.Duration
		best   float64
		bestAt int
	)
	for off := 0; off+mic.FrameSamples <= len(samples); off += mic.FrameSamples {
		start := time.Now()
		hit := det.ProcessAudio(samples[off : off+mic.FrameSamples])
		spent += time.Since(start)
		if err := det.Err(); err != nil {
			return fmt.Errorf("%s: the model did not run at %.2fs: %w", path, float64(off)/mic.Rate, err)
		}

		score := det.SlidingAverage()
		if score > best {
			best, bestAt = score, off
		}
		if hits.add(hit, score) {
			fmt.Fprintf(out, "  DETECTED at %.2fs  score %.3f\n", float64(off)/mic.Rate, score)
		}
	}

	fmt.Fprintf(out, "%d frames, %d detections at cutoff %.2f, peak score %.3f at %.2fs, avg inference %s per 20ms frame\n",
		frames, hits.n, cutoff, best, float64(bestAt)/mic.Rate, (spent / time.Duration(frames)).Round(time.Microsecond))
	return nil
}

// wavSamples reads the audio out of a RIFF/WAVE file: the fmt chunk says what it is and the data chunk
// holds it, wherever in the file each is (a LIST chunk between the two is common, and a fixed 44-byte
// header scored it as audio). Anything but PCM at 16 kHz, mono, 16-bit is refused with what it is: the
// models take nothing else, and another format read as that one scores as noise without a word of why.
func wavSamples(data []byte) ([]int16, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file: no RIFF/WAVE header")
	}

	var (
		pcm      []byte
		haveFmt  bool
		haveData bool
	)
	for rest := data[12:]; len(rest) > 0 && (!haveFmt || !haveData); {
		if len(rest) < 8 {
			return nil, errors.New("the WAV file is cut short: it ends inside a chunk's header")
		}
		id, size := string(rest[:4]), uint64(binary.LittleEndian.Uint32(rest[4:8]))
		rest = rest[8:]
		if size > uint64(len(rest)) {
			return nil, fmt.Errorf("the WAV file is cut short: its %q chunk says %d bytes and %d are there",
				id, size, len(rest))
		}
		body := rest[:size]
		// A chunk of odd length is followed by one byte of padding.
		rest = rest[min(size+size%2, uint64(len(rest))):]

		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, fmt.Errorf("the WAV file's fmt chunk is %d bytes, too short to say what the audio is", len(body))
			}
			format := binary.LittleEndian.Uint16(body[0:])
			channels := binary.LittleEndian.Uint16(body[2:])
			rate := binary.LittleEndian.Uint32(body[4:])
			bits := binary.LittleEndian.Uint16(body[14:])
			// WAVE_FORMAT_EXTENSIBLE keeps the real format in the first two bytes of its sub-format.
			if format == wavExtensible && len(body) >= 26 {
				format = binary.LittleEndian.Uint16(body[24:])
			}
			if format != wavPCM || channels != 1 || rate != mic.Rate || bits != 16 {
				return nil, fmt.Errorf("the audio is %s, %d Hz, %d channel(s), %d-bit; it has to be PCM, %d Hz, mono, 16-bit",
					wavFormatName(format), rate, channels, bits, mic.Rate)
			}
			haveFmt = true
		case "data":
			pcm, haveData = body, true
		}
	}

	switch {
	case !haveFmt:
		return nil, errors.New("the WAV file has no fmt chunk to say what the audio is")
	case !haveData:
		return nil, errors.New("the WAV file has no data chunk: no audio in it")
	}

	samples := make([]int16, len(pcm)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
	}
	return samples, nil
}

// The format tags of a WAV file's fmt chunk that are named here.
const (
	wavPCM        = 1
	wavFloat      = 3
	wavExtensible = 0xFFFE
)

func wavFormatName(format uint16) string {
	switch format {
	case wavPCM:
		return "PCM"
	case wavFloat:
		return "IEEE float"
	}
	return fmt.Sprintf("format %#x (not PCM)", format)
}

// amplify scales a frame, clipping rather than wrapping.
func amplify(frame []int16, gain float64) []int16 {
	out := make([]int16, len(frame))
	for i, s := range frame {
		v := float64(s) * gain
		out[i] = int16(math.Max(math.MinInt16, math.Min(math.MaxInt16, v)))
	}
	return out
}

// clipping counts samples at or near full scale, which is what loud speech close to the array
// looks like when the codec's 20 dB of microphone gain runs out of headroom.
func clipping(frame []int16) int {
	const ceiling = 32000

	var n int
	for _, s := range frame {
		if s >= ceiling || s <= -ceiling {
			n++
		}
	}
	return n
}

func peak(frame []int16) float64 {
	var top float64
	for _, s := range frame {
		if a := math.Abs(float64(s)); a > top {
			top = a
		}
	}
	if top == 0 {
		return math.Inf(-1)
	}
	return 20 * math.Log10(top/math.MaxInt16)
}
