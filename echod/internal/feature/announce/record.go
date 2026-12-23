package announce

import (
	"context"
	"log/slog"
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/endpoint"
)

// Recording what somebody says, to send to the other rooms.
//
// An announcement is a voice, not a sentence: the device records the person standing in front of it
// and pushes the audio, so a Dot in a hallway carries it as well as a Show does, and nothing has to
// be typed or understood or sent anywhere to be turned into speech. The plan said so from the start
// — "record the clip on the device that is speaking, push it to each of the others".
//
// It is bounded at both ends. A tone says when to start, because the device cannot say it, unless
// the device has just asked for it in words (see opening); the recording stops when somebody stops
// talking, and gives up at the ceiling if they do not.

const (
	// longest is the ceiling: an announcement is a sentence or two, and anything longer is a mistake
	// nobody wants played in every room.
	longest = 15 * time.Second

	// hush is how much silence ends it. Long enough for the pause in the middle of a sentence, short
	// enough that nobody stands there wondering whether it is still listening.
	hush = 1500 * time.Millisecond

	// leadIn is dropped from the front: the prompt tone is still leaving the speaker when the
	// microphone opens, and the array hears it better than it hears the talker.
	leadIn = 250 * time.Millisecond

	// quietFloor is the level below which a frame counts as silence. The microphone's own noise
	// floor sits well under this; a voice across a room sits well over it.
	quietFloor = 600
)

// prompt is the two notes that say the device is listening, and confirm is the one that says it has
// stopped. They are not speech, so they need no language and no clips.
var (
	prompt  = []speaker.Note{{Freq: 587, Ms: 90}, {Freq: 880, Ms: 140}}
	confirm = []speaker.Note{{Freq: 880, Ms: 90}}
)

// Two ways a recording starts.
//
// From the screen's button nothing has been said, so the prompt is the only thing telling the person
// to start, and the recording begins after it. But Home Assistant can ask "What would you like to
// announce?" on this device and then call announce_house, and there the question is the prompt:
// people answer as it ends, and a tone played after it, with the microphone opened after that, lost
// their first words (#970). So a recording asked for while this device is speaking a reply or an
// announcement from Home Assistant (nothing else it sounds is a question), or just after,
// waits for the speech to end, plays no tone, and starts from where the speech ended, which the
// microphone's history still holds.
const (
	// justSpoke is how long after this device finished speaking a recording still counts as the
	// answer to what it said. Home Assistant calls the action within a second of its question; a call
	// that comes later than this is an automation or a dashboard button, and gets the tone.
	justSpoke = 3 * time.Second

	// mostBefore bounds how far back the recording reaches, however long ago the speech ended:
	// nobody starts answering later than this and is still in the middle of a word when the
	// microphone opens.
	mostBefore = 2 * time.Second

	// questionMost is how long a recording waits for the device to finish speaking before it gives
	// up. No question is this long.
	questionMost = 15 * time.Second

	// questionLook is how often it looks whether the speech is over.
	questionLook = 20 * time.Millisecond
)

// The speaker, the microphone and the clock, as variables for tests, where there is no hardware.
var (
	// chimePrompt plays the two notes that say the device is listening, and chimeConfirm the one that
	// says it has stopped.
	chimePrompt  = func() { speaker.Sound().Interject(func(p *speaker.Player) { p.Chime(promptLevel, prompt...) }) }
	chimeConfirm = func() { speaker.Sound().Interject(func(p *speaker.Player) { p.Chime(promptLevel, confirm...) }) }

	// micListen opens the microphone from now, and micListenFrom from a place in its history.
	// micTotal is where the history has got to, in samples.
	micListen     = func() (<-chan []int16, func()) { return mic.Get().Listen("announce") }
	micListenFrom = func(from uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
		return mic.Get().ListenFromSample("announce", from)
	}
	micTotal = func() uint64 { return mic.Get().TotalSamples() }

	clock = time.Now
)

// quietSince is when the room was last clear of this device's own speech: now while it is still
// speaking, a moment after the speech ended otherwise (which can still be ahead of now), and zero
// when it has not spoken (wired by feature/voice). Speech is a reply or an announcement from Home
// Assistant, which is what a question is made of; a call ringing, a timer, a chime or the failure
// tone is not, and after one of those the tone still plays. Zero is also the answer on a device with
// no voice at all, where there is never a question and the tone always plays.
var quietSince = func() time.Time { return time.Time{} }

// SetQuietSince wires how this package learns when the device last finished speaking.
func SetQuietSince(fn func() time.Time) {
	if fn != nil {
		quietSince = fn
	}
}

// spoke is what quiet, the answer quietSince gave when asked at at, says about the device: whether it
// is speaking still, and whether it is or was within justSpoke. While something plays quietSince
// answers with the time it was asked, which is never before at, and just after it a time still ahead,
// until the room has cleared: both are speaking still.
func spoke(quiet, at time.Time) (speaking, lately bool) {
	if quiet.IsZero() {
		return false, false
	}
	if !quiet.Before(at) {
		return true, true
	}
	return false, at.Sub(quiet) <= justSpoke
}

// opening is how a recording starts: after the prompt, or, when asked is set, without one and from
// quiet, when the room was clear of the device's own speech. waited is how long it waited for that.
type opening struct {
	asked  bool
	quiet  time.Time
	waited time.Duration
}

// afterQuestion decides how a recording asked for by the action starts. A device that has not spoken
// lately gets the prompt. One that is speaking is waited for, and ok is false when it never stops or
// ctx ends first, which is nothing to record.
func afterQuestion(ctx context.Context) (o opening, ok bool) {
	began := clock()
	var last time.Time // the last time it was seen speaking
	for {
		at := clock()
		quiet := quietSince()
		speaking, lately := spoke(quiet, at)
		if !speaking {
			if last.IsZero() && !lately {
				return opening{}, true
			}
			// An end from before a look that found it speaking is not the end of that speech. The
			// speech was over by this look at the latest, and starting from here cannot reach back
			// into it. feature/voice does not answer so; this holds whatever does the answering.
			if quiet.Before(last) {
				quiet = at
			}
			return opening{asked: true, quiet: quiet, waited: at.Sub(began)}, true
		}
		last = quiet
		if at.Sub(began) >= questionMost {
			slog.Info("nothing announced: the device was still speaking", "seconds", questionMost.Seconds())
			return opening{}, false
		}
		select {
		case <-ctx.Done():
			return opening{}, false
		case <-time.After(questionLook):
		}
	}
}

// startPoint is where in the microphone's history a recording that follows the device's own speech
// starts, as a sample position: at quiet, when the room was clear of the speech, and never more than
// mostBefore before now. total is the position of now, and held how many samples before it the
// history still has. It never reaches back past quiet, so the question is not in the clip, and it is
// total, which is no history at all, when the room has only now cleared.
//
// No gap of this package's own is added after quiet. What the speaker and the room still carry
// after the last word depends on the output's latency, on whether echo cancellation is on and on
// whether the sound goes to a Bluetooth speaker, and feature/voice, which knows all three, has
// already counted them into quiet (its QuietSince), along with how far the history runs behind the
// room. A fixed gap here was too short for a Bluetooth speaker and is not needed for the rest.
func startPoint(quiet, now time.Time, total, held uint64) uint64 {
	back := min(now.Sub(quiet), mostBefore)
	if back <= 0 {
		return total
	}
	return total - min(uint64(samplesIn(back)), held, total)
}

// record takes what is said and hands it back at the microphone's rate. From the screen it plays the
// prompt first; after a question (how.asked) it plays nothing and starts with what the microphone
// already heard since the question ended. It returns nothing when there was nothing to hear, which
// is somebody pressing the button and walking away, and is not an announcement.
//
// It ends on whichever comes first: somebody stopping talking, the ceiling, a finish (the screen
// saying that is the end of it) or ctx (the screen throwing it away). Finishing keeps what was
// said; canceling does not, which is the difference between changing your mind and being done.
func record(ctx context.Context, finish <-chan struct{}, how opening) []int16 {
	e := ending{asked: how.asked}

	var (
		frames <-chan []int16
		before []int16
		stop   func()
	)
	if how.asked {
		total := micTotal()
		held := min(total, uint64(samplesIn(mic.Held)))
		frames, before, _, _, stop = micListenFrom(startPoint(how.quiet, clock(), total, held))
	} else {
		chimePrompt()
		frames, stop = micListen()
	}
	defer stop()
	slog.Info("announcement recording started", "after_question", how.asked,
		"preroll_ms", len(before)*1000/mic.Rate, "waited_ms", how.waited.Milliseconds())

	deadline := time.NewTimer(longest)
	defer deadline.Stop()

	// What was said before the microphone was asked for goes in first, in frames the size the
	// microphone hands out, since the end of speech is measured in them.
	for len(before) > 0 {
		n := min(len(before), mic.FrameSamples)
		if e.take(before[:n]) {
			return e.clip()
		}
		before = before[n:]
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-finish:
			return e.clip()
		case <-deadline.C:
			slog.Info("announcement recording reached the ceiling", "seconds", longest.Seconds())
			return e.clip()
		case f, ok := <-frames:
			if !ok || e.take(f) {
				return e.clip()
			}
		}
	}
}

// toneOut is how long after the microphone opens the prompt can still be heard in it. The end of
// speech is measured against the loudest thing heard, and the prompt is not the talker.
const toneOut = 500 * time.Millisecond

// ending is a recording as it comes in, and when it is over.
//
// It is over on whichever says so first. A stretch of hush with nothing in it over quietFloor is a
// quiet room after somebody stopped. But a room with people or a television in it goes over that
// floor every second or so, and noise reduction and the microphone's leveling only make that more
// likely, so there it would run to the ceiling and send the room to every other room (#787). The
// other is how a request ends (package endpoint): the talker is near the device and the room is
// not, so once the level has fallen well under the talker's own loudest and stayed there for hush,
// they have stopped, however loud the room is. That one also says where they stopped, so the room
// after the last word is cut off rather than sent.
type ending struct {
	// asked is a recording with no prompt before it (after a question): nothing is dropped from the
	// front and the end of speech is looked for from the first frame, since leadIn and toneOut are
	// there for the prompt alone.
	asked bool

	said  []int16
	heard int // samples taken in, the dropped lead-in too

	lastLoud int // len(said) at the end of the last loud frame, or 0 for none yet

	ep   *endpoint.Detector // from the first loud frame after the prompt, nil until then
	from int                // len(said) when ep started
	cut  int                // where ep said the talker stopped, or 0
}

// hushWindows is hush in the endpoint's windows.
var hushWindows = int(hush / (time.Second * endpoint.Window / mic.Rate))

// take adds a frame and reports whether the recording is over.
func (e *ending) take(f []int16) bool {
	before := e.heard
	e.heard += len(f)
	lead, tone := samplesIn(leadIn), samplesIn(toneOut)
	if e.asked {
		lead, tone = 0, 0
	}
	if before < lead {
		return false
	}
	e.said = append(e.said, f...)
	if len(e.said) >= samplesIn(longest) {
		slog.Info("announcement recording reached the ceiling", "seconds", longest.Seconds())
		return true
	}

	// Silence only ends it once something has been said: a device that gave up before anybody
	// started would be a device you have to talk over. The prompt, still in the microphone for its
	// first moments, is not something said: a Dot 3 took it for that and stopped 1.8 s in. A word
	// that is over by then is too short for trim to keep anyway.
	if before >= tone && loud(f) {
		e.lastLoud = len(e.said)
		if e.ep == nil {
			e.ep = endpoint.New(endpoint.Settings{On: endpoint.Default.On, Off: endpoint.Default.Off,
				Quiet: hushWindows, Speech: endpoint.Default.Speech})
			e.from = len(e.said) - len(f)
		}
	}
	if e.ep != nil && e.ep.Feed(f) {
		e.cut = e.from + e.ep.EndedAt()
		return true
	}
	return e.lastLoud > 0 && len(e.said)-e.lastLoud > samplesIn(hush)
}

// clip is what was said: up to where the talker stopped, if that is known, less the trailing
// silence. Where they stopped is the last window near their own level, and a last word said softer
// than the rest falls under that sooner than under the floor, so twice the tail is kept after it
// (#464).
func (e *ending) clip() []int16 {
	said := e.said
	if e.cut > 0 {
		said = said[:min(len(said), e.cut+2*tail)]
	}
	return trim(said)
}

func samplesIn(d time.Duration) int { return int(d * mic.Rate / time.Second) }

// promptLevel is how loud the prompt is: enough to be heard by whoever asked for it, not enough to
// carry into the next room at night.
const promptLevel = 0.35

// loud reports whether a frame has anything in it worth keeping.
func loud(frame []int16) bool {
	for _, s := range frame {
		if s > quietFloor || s < -quietFloor {
			return true
		}
	}
	return false
}

// tail is kept after the last loud block: the fade of the last word is below the floor, and cutting
// it there clips the word in the other rooms (#464).
const tail = mic.Rate / 4 // a quarter of a second

// trim takes the trailing silence off, since it would be played in every room, and reports nothing
// at all when what is left is too short to be anybody speaking.
func trim(said []int16) []int16 {
	const shortest = mic.Rate / 2 // half a second
	end := len(said)
	for end > 0 && !loud(said[max(0, end-mic.Rate/20):end]) {
		end -= mic.Rate / 20
	}
	if end < shortest {
		return nil
	}
	return said[:min(len(said), end+tail)]
}

// How a recording is leveled before it is sent.
//
// The live gain in front of the microphone is set for what speech recognition needs, not for
// playing back in another room: a clip can leave here peaking forty decibels below full scale, which
// is perfectly good for a recognizer and far too quiet to hear over a kitchen. It adapts slowly too,
// so the first seconds of a short recording are the quietest part of it.
//
// None of that matters once the whole clip is in hand. The peak and the loudness are exactly
// measurable, so the gain is worked out in one go rather than estimated as it goes.
const (
	// wantRMS is how loud the result should be on average. The average is what carries across a
	// room: a clip can sit at the very top of the scale on one transient and still be too quiet to
	// hear, which is exactly what the first attempt at this produced.
	//
	// It is set near ordinary program material, so an announcement is about as loud as the music it
	// interrupts rather than noticeably under it.
	wantRMS = -16.0

	// knee is where peaks start being folded rather than passed, as a fraction of full scale. Speech
	// peaks twelve to eighteen decibels above its own average, so letting the loudest sample decide
	// the gain throws away everything the average needed; instead the gain serves the average and the
	// few samples that then overshoot are rounded off here. Below the knee nothing is touched at all,
	// which is the great majority of every clip.
	knee = 0.7

	// mostLift bounds it. A recording of an empty room is mostly noise, and enough gain would make
	// that noise sound like a fault; anything needing more than this was too quiet to save.
	mostLift = 30.0
)

// level brings a recording up to something that can be heard in another room.
func level(said []int16) []int16 {
	if len(said) == 0 {
		return said
	}

	var peak float64
	var sum float64
	for _, s := range said {
		v := float64(s)
		if a := math.Abs(v); a > peak {
			peak = a
		}
		sum += v * v
	}
	if peak == 0 {
		return said
	}
	rms := math.Sqrt(sum / float64(len(said)))

	const full = 32767.0
	gain := math.Pow(10, mostLift/20)
	if rms > 0 {
		gain = math.Min(gain, full*math.Pow(10, wantRMS/20)/rms)
	}
	// Only a clip that arrived too hot to play is turned down, and then by the peak.
	if peak*gain > full {
		if down := full / peak; down < 1 {
			gain = math.Min(gain, down)
		}
	}

	if gain >= 0.999 && gain <= 1.001 {
		return said
	}
	slog.Info("announcement leveled",
		"gain_db", math.Round(20*math.Log10(gain)*10)/10,
		"was_peak_dbfs", math.Round(20*math.Log10(peak/full)*10)/10,
		"was_rms_dbfs", math.Round(20*math.Log10(math.Max(rms, 1)/full)*10)/10)

	for i, s := range said {
		said[i] = fold(float64(s) * gain)
	}
	return said
}

// fold applies the gain's result to one sample, rounding off anything above the knee instead of
// letting it clip. Below the knee it is arithmetic and nothing else; above it, the remaining
// headroom is spread over everything louder, so a plosive that would have been a click becomes a
// plosive. Nothing can reach the rail, so nothing wraps.
func fold(v float64) int16 {
	const full = 32767.0
	const t = knee * full

	a := math.Abs(v)
	if a <= t {
		return int16(v)
	}
	over := math.Tanh((a - t) / (full - t))
	out := t + (full-t)*over
	if v < 0 {
		return int16(-out)
	}
	return int16(out)
}
