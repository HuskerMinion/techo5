package voice

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/feedback"
	"github.com/HuskerMinion/techo5/echod/internal/feature/light"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/recording"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/agc"
	"github.com/HuskerMinion/techo5/echod/internal/lib/endpoint"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/triggers"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// errDuplicate is what Home Assistant reports to the devices that lost a race to answer: "Duplicate
// wake-up detected for Glados". Every satellite in earshot hears the wake word and starts a turn, and
// only the first is served.
const errDuplicate = "duplicate_wake_up_detected"

// yieldFlash is how long the ring says the turn went elsewhere. Long enough to be seen by somebody
// looking at the wrong device, short enough not to compete with the one that is answering.
const yieldFlash = 900 * time.Millisecond

// phase is what the conversation is doing. It is the whole of its state: everything that used to be
// inferred from a handful of booleans is a phase, and every transition happens in one goroutine, so
// there is no combination to get into that the transitions do not describe.
type phase int

const (
	// phaseIdle is nothing happening.
	phaseIdle phase = iota

	// phaseListening is microphone audio going up to Home Assistant.
	phaseListening

	// phaseThinking is having stopped listening and waiting on an answer.
	phaseThinking

	// phaseReplying is speaking. The reply outlives the turn as far as Home Assistant is concerned:
	// it ends the run as soon as it has handed over the text, which is before the audio exists.
	phaseReplying
)

func (p phase) String() string {
	switch p {
	case phaseListening:
		return "listening"
	case phaseThinking:
		return "thinking"
	case phaseReplying:
		return "replying"
	}
	return "idle"
}

type eventKind int

const (
	evStart          eventKind = iota // a wake word fired, or something asked for a turn
	evHeard                           // Home Assistant has heard enough
	evReplyText                       // a reply is coming
	evReplyProgress                   // the words of a realtime answer so far (event.text)
	evReplyURL                        // the reply can be fetched whole
	evStreamStart                     // reply audio is about to arrive over the API
	evStreamAudio                     // a chunk of it
	evStreamEnd                       // all of it has been sent
	evPlayed                          // the reply has finished playing
	evRunEnd                          // Home Assistant closed the run
	evError                           // the pipeline failed
	evCancel                          // the user gave up on it
	evTimeout                         // Home Assistant never closed the run
	evPending                         // a turn held back for the last one to close has waited long enough
	evPlaying                         // the reply (event.reply) has audio, so the pipeline owes nothing more
	evReplyAudio                      // the reply (event.reply) has reached the speaker for the first time
	evContinue                        // Home Assistant wants the answer to a question it just asked
	evSpeaking                        // VAD detected speech has started
	evSpokeEnd                        // the device heard the speaker finish; text is the turn's id
	evLookHere                        // the answer put something on the screen: no listening again after it
	evCutOff                          // another sound took the speaker from the reply (event.reply)
	evEffect                          // an effect asked for the step the turn is in (c.effect, askEffect)
	evWakeStart                       // Home Assistant's wake word engine is listening (hawake.go)
	evWakeEnd                         // and has heard the word
	evWakeRejected                    // Home Assistant's check of the wake word said it wasn't (D912)
	evUnconfirmed                     // a wake asked about was not heard in time
	evCandidate                       // a wake the device was not sure of (event.slot, event.peak)
	evCandidateStart                  // the score of one going over the confirm threshold, before it is known (event.slot)
	evFaint                           // a wake won with a low nearest-device score (event.slot, event.at, event.then)
	evWatch                           // something a stream to Home Assistant depends on may have changed
	evRunStart                        // Home Assistant opened a run (event.url: where its reply will be)
	evNeverRan                        // leftRunFor is over for the turn event.text names (leftRunEnds)
	evEarlyReply                      // the reply can be fetched while the agent is still writing it
	evAnnouncing                      // an announcement that asks for an answer is being said (event.text, event.reply)
	evAnnounceAudio                   // that announcement's speech (event.reply) has reached the speaker
	evAnnounced                       // and was cut off, so no answer follows (event.reply)
	evScored                          // the peak a wake word reached (event.slot, event.peak)
	evContested                       // the devices decided on a wake Home Assistant confirmed (event.gen, event.answer)
	evAfterWord                       // whether the request ran straight on from a word Home Assistant heard (event.gen, event.answer)
	evPeerConfirmed                   // another device's wake was confirmed by Home Assistant (event.text)
	evWakeDropped                     // wake word audio could not be sent (queue full or subscription changed); text is the turn's id
	evSTTStart                        // Home Assistant moved the run on to speech-to-text, after any wake check passed (#954)
	evChimeFallback                   // held wake sound waited long enough for Voice Support; play it now (#954)
	evLonger                          // an add-on's answer asks for longer listening (longer.go)
	evLongerHeard                     // somebody has begun to speak in it
	evStopped                         // only a stop was said to realtime voice, which has nothing to answer
	evLive                            // something changed in an add-on's live turn (live.go)
)

type event struct {
	kind  eventKind
	slot  int
	text  string
	url   string
	audio []byte
	code  string
	msg   string
	at    time.Time

	// longer is what an evLonger asks for.
	longer *Longer

	// rate is what an evStreamAudio's audio is at, 0 for the voice rate.
	rate int

	// reach, on an evAfterWord, is how long before the word was heard the request began.
	reach time.Duration

	// taken, on an evStreamAudio, is counted on once the reply's errand has the chunk (stream.chunk), or
	// once it is dropped on the way there (dropped).
	taken *atomic.Int64

	// reply is which reply an evPlaying or evCutOff is about (reply.id). One from a reply that was
	// stopped, or from anything that is not a reply, must not take the turn's deadline away or end
	// the turn after it.
	reply uint64

	// woke is an evStart from the wake word (Woke), not a button or Home Assistant (Start).
	woke bool

	// unsent is an evWakeDropped whose start request never went out (the subscription changed
	// first), so Home Assistant has no run whose end is to be waited out.
	unsent bool

	// asked is an evStart Home Assistant asked for, by an announcement that wants an answer.
	asked bool

	// remote is an evStart from a button in Home Assistant, on a slot an add-on answers (Voice.request).
	remote bool

	// waited is how long after the wake word an evStart comes, deciding which device answers
	// (WokeAt): what was said meanwhile is in the history, and the turn sends that much more of it.
	waited time.Duration

	// peak is an evCandidate's or an evScored's score.
	peak float64

	// clarity is how clearly Nearest device heard an evStart's or an evFaint's wake, when it measured.
	clarity wakeClarity

	// chimed is when an evStart's wake sound was played, as the word was heard and ahead of the turn
	// (Voice.ChimeNow, #727); zero for a turn that chimes as it opens, as every other does.
	chimed time.Time

	// overTurn is an evStart or evContested won while a device in the contest had a turn running
	// (#102): the turn opens without wake word audio so another device's reply underneath the word
	// cannot get it turned down by Home Assistant's verifier.
	overTurn bool

	// claimed is an evContested whose answer came of a claim, the wake's clarity weighed by the devices.
	claimed bool

	// gen and answer are an evContested's: which decision (deciding.gen), and whether this device answers.
	gen    uint64
	answer bool

	// spoken is an evReplyText whose audio has already been sent: realtime voice has the whole text only
	// once the answer is over, the words before that coming as evReplyProgress.
	spoken bool

	// replyEnd is when the reply's or announcement's last speech left the speaker's queue (before
	// any trailing silence tail), zero if nothing played on this speaker (#960).
	replyEnd time.Time

	// wakeToken pairs an add-on wake turn with the exact wakeCrossing recorded by WakeCrossedAddon.
	wakeToken uint64

	// then is what an evFaint does instead when Home Assistant can't be asked: open the turn as any
	// wake would. It runs off the conversation's goroutine.
	then func()
}

// conversation runs one turn at a time: microphone audio up, pipeline events back, spoken reply out.
//
// One goroutine owns the phase and everything derived from it. Everything else — the API read loop,
// the audio streamer, the reply fetch, the buttons — posts events, so no state is read while it is
// being written and an event that does not fit the phase is dropped by the transition rather than by
// a guard flag.
type conversation struct {
	// elsewhere is the id of the last reply that went to the chosen reply player rather than this
	// device's speaker (playElsewhere), for the end of the turn to say so (Reply.Elsewhere) of the
	// reply it is about: a reply given up on that reaches the player late cannot mark a later one.
	elsewhere atomic.Uint64

	vs *esphome.VoiceSatellite

	// ha and direct are the two backends a turn can run against, and be the one the open turn is
	// running against (backend.go). be is chosen as a turn opens and is only the loop's to change.
	ha     ha
	direct *direct
	// realtime answers a slot chosen for realtime voice (realtime.go).
	realtime *rtBackend
	be       backend

	source  *mic.Source
	speaker *speaker.Player

	// sound is who may make one. Everything audible goes through it, so canceling is one call
	// wherever the sound came from.
	sound  *speaker.Driver
	player *media.Player
	ring   *light.Light
	leds   *led.Driver
	log    *activity.Log

	events chan event

	// out is everything bound for Home Assistant, so nothing local waits on the socket.
	out chan func() error

	// conn is Home Assistant's connection, for requests the satellite has no call for: a run at the
	// wake word stage (hawake.go), two-channel audio (assist.go) and wake word audio (wakeaudio.go).
	// subMu serializes updates to conn and wakeWordAudio so an older connection closing or
	// unsubscribing cannot clear a newer one.
	subMu         sync.Mutex
	conn          atomic.Pointer[esphome.Conn]
	wakeWordAudio atomic.Bool

	// crossingMu guards crossings, the latest detection score and cutoff per slot (wakeaudio.go).
	crossingMu   sync.Mutex
	crossings    map[int]wakeCrossing
	nextCrossing atomic.Uint64

	// leveled is what the last turn's leveling for speech-to-text learned (assist.go), for the next
	// turn to start from. Nil before the first.
	leveled atomic.Pointer[agc.State]

	// hears is Home Assistant listening for the first slot's wake word, so a candidate is not asked about.
	hears atomic.Bool

	// effect is the latest effect asked for (askEffect), and effectPosted whether an evEffect is on
	// its way to draw it: an automation asking over and over has one event in the queue at a time,
	// so it cannot crowd out the pipeline's own.
	effect       atomic.Pointer[string]
	effectPosted atomic.Bool

	// words is what the satellite advertises as listening, by slot, kept here as it is set
	// (Voice.setActiveWakeWords): read from any goroutine (ChimeNow runs on the wake engine's), where the
	// satellite's own field is written on the connection's. Nil where nothing set it (a test's bare
	// satellite), which then reads the field.
	words atomic.Pointer[[]string]

	// now is the clock, for tests.
	now func() time.Time

	// busy stands in for the microphones being cut or somebody else's, for tests (micBusy).
	busy func() bool

	// listen stands in for source.ListenHistory, for tests.
	listen func(name string, d time.Duration) (<-chan []int16, []int16, func())

	// listenFromSample stands in for source.ListenFromSample, for tests.
	listenFromSample func(name string, fromSample uint64) (<-chan []int16, []int16, uint64, uint64, func())

	// buffered stands in for source.Buffered, for tests (ringSamples).
	buffered func() int

	// visible is the phase, published for anything outside the loop that needs to ask. Only the loop
	// writes it, and a reader tolerates being a moment out of date: the button uses it to choose
	// between starting and canceling, and posting either is safe whichever it picks.
	visible atomic.Int32

	// Below here belongs to the run goroutine alone.
	phase phase

	// slot is the wake word slot that owns the turn, which decides the tone, the animation and the
	// pipeline. A wake from another slot takes it over rather than being ignored, so the feedback
	// follows the word that actually just fired.
	slot int

	claim *led.Claim
	// waitingLook is the ring showing a turn that is held back (pending) as listening already (showWaiting).
	waitingLook bool
	stopAudio   func()
	deadline    *time.Timer

	// Held wake sound state for a local wake Home Assistant's Voice Support is checking (#954).
	// chimeHeld is true while waiting on evSTTStart or chimeTimer; chimeNotify closes once the sound
	// plays (or is skipped for quiet hours) so the audio pump times tone hold and end-of-speech
	// from the sound rather than from turn start.
	chimeHeld   bool
	chimeTimer  *time.Timer
	chimeNotify chan struct{}

	// holding is whether the turn has taken the speaker from a track, so that taking it twice or
	// giving it back twice cannot happen however the turn ends.
	holding bool

	// followUp says this turn was opened without a wake word, so hearing nothing is a normal ending
	// rather than Home Assistant having gone away. followUps is how many follow-ups in a row there have
	// been since the wake word (wakeword.FollowUps).
	followUp  bool
	followUps int

	// askedLonger is the longer listening an answer of the open turn asked for, longer what the open turn
	// is of it, nil for any other, and saidAt when something was last said to the device, the wake word (or
	// the button) included (longer.go).
	askedLonger *Longer
	longer      *longTurn
	saidAt      time.Time
	inLonger    atomic.Bool // longer is not nil, for a reader off the loop

	// live is the open turn's when an add-on answers it (live.go), nil for any other, inLive the same for a
	// reader off the loop, and counting the live turns' minutes being written.
	live     *liveTurn
	inLive   atomic.Bool
	counting sync.WaitGroup

	// woke is the open turn's nextTurn.woke, asked its nextTurn.asked, and opened when it was asked
	// for (nextTurn.at).
	woke   bool
	asked  bool
	opened time.Time

	// lookHere says this turn's answer put a page on the screen (the rain map, the forecast), so it is
	// not followed by listening again: the listening screen would cover the page asked for.
	lookHere bool

	// overRing says an alarm or timer was ringing when this turn opened: the wake word was said at it,
	// and silenced it (Voice.open, answerHeard). It is kept for the turn, because the ring can end
	// before the transcript comes (the stop word heard in the same "stop", #754), and a stop said to a
	// ring is answered by the ring ending, whenever that was.
	overRing bool

	// overVideo says a video was playing when this turn opened, which the turn's screen paused under
	// it (video.Covered). A stop said in the turn is meant for it: Home Assistant has nothing of the
	// device's playing to stop, and its "OK, stopped." would leave the video going on once the turn
	// was over.
	overVideo bool

	// closing says what was heard was only a way of ending the conversation ("thank you", "that's
	// all"), so the reply to it is the last thing said: no follow-up listens after it (#510).
	// closingExact is that it was the phrase alone, with no filler before it or name after it (#532).
	closing      bool
	closingExact bool

	// turn measures the one that is open and reports it when it closes. Nil while idle, and every
	// method on it tolerates that, so the phases do not each have to check.
	turn *activity.Turn

	// scores matches a wake word's peak to the turn it opened (wakescore.go).
	scores wakeScores

	// pending is a turn owed once the current one has finished closing, nil when none.
	//
	// Home Assistant's events carry no run identifier, so a turn started while the last one is still
	// ending cannot tell that one's events from its own — and the first thing to arrive is the old
	// run's RUN_END, which would end the new turn instead. Waiting for the old run to close makes
	// that event the go-ahead rather than a stray.
	pending *nextTurn
	grace   *time.Timer

	// draining is a turn ended as a mistake whose run Home Assistant has yet to close: until it does,
	// or grace runs out, a new turn waits in pending.
	draining bool

	// staleStream is Home Assistant's streamed copy of a reply played from its url. It sends one all
	// the same, in real time from TTS_END, and stops it only when the next run starts: an early reply
	// is heard out first, and what is left of the copy, its end included, arrived in the follow-up and
	// was taken for that turn's own reply. Dropped until its TTS_STREAM_END.
	staleStream bool

	// runURL is where the open run's reply will be served, from its start; fetched early when the
	// slot's delivery is Early and Home Assistant says it can be.
	runURL string

	reply reply

	// progressAt is when words of a reply still being said were last told (evReplyProgress).
	progressAt time.Time

	// replies counts the replies spoken, to give each its id.
	replies uint64

	// shown is what a screen is told: the phase and the words so far. Reset when a turn opens, so a
	// new turn never shows the last one's answer. questionID identifies the announced question
	// currently on the screen, so its audio and cut-off events only apply to it.
	shown      State
	questionID uint64

	// watch is a run open at Home Assistant's wake word stage, nil when there is none (hawake.go).
	// While one is, the conversation is idle.
	watch *watching

	// early is the unsure claim made as a candidate's score first went over the confirm threshold
	// (#685), for the question asked about it once it is known to stay unsure.
	early *earlyClaim

	// deciding is a wake Home Assistant confirmed, waiting on the devices to decide which answers it
	// (#685); decided numbers them, so a late decision is told from the current one.
	deciding *deciding
	decided  uint64

	// runOpen is a run Home Assistant has yet to close, and stoppedAt when it was last told to stop.
	// A run at the wake word stage waits for the last one to close: its RUN_END would end it.
	runOpen   bool
	stoppedAt time.Time

	// fallback is the device listening for itself because Home Assistant's wake word engine failed,
	// failures how many times in a row, and retryAt when it is tried again.
	fallback bool
	failures int
	retryAt  time.Time

	// proven is Home Assistant's engine having said it is listening (WAKE_WORD_START) since the last
	// failure or connection: until it has, the device goes on listening for itself as well.
	proven bool

	// staleRun is a run at the wake word stage that was let go of before its RUN_END came. Its last
	// events can still arrive, after a turn has opened, and would end that turn: until the next run
	// starts, a RUN_END or an error is the old run's.
	staleRun bool

	// leftRun is a connection on which no run has started yet: Home Assistant can still have one open from
	// before it (leftRunEnds). endless is the turn whose RUN_END was taken for that run's, until its own run
	// starts.
	leftRun atomic.Bool
	endless string

	// thinkingAt is when the last turn to wait on its answer began to, in Unix nanoseconds: the stop word asks
	// it off this goroutine (waitedFor).
	thinkingAt atomic.Int64

	// runTail is a turn that ended thinking or replying, whose run can still be sending: a reply
	// interrupted by the wake word goes on streaming for a moment, past its RUN_END. lateRun is a turn
	// opened after one, on Home Assistant, whose own RUN_START has not come yet: until it does, what
	// arrives is the run before's. Taken for the new turn's, a chunk of the old reply had it replying
	// before anything was said, which ended its audio, so Home Assistant heard nothing and the turn
	// closed, the ring dark, within 30 ms of opening.
	runTail, lateRun bool

	// nextConfirm is the soonest another wake may be asked about, and confirmGap the wait after this
	// one: it grows with every wake Home Assistant did not hear, so a steady sound near the word is
	// not asked about every couple of seconds, and starts again from a wake that was real.
	nextConfirm time.Time
	confirmGap  time.Duration
	// refusedPeak is the score of the last wake Home Assistant said no to or did not hear, while that
	// wait runs: a try clearly stronger than it (confirmStronger) is asked about without the wait (#1032).
	refusedPeak float64
	// unheard is how many wakes in a row Home Assistant was asked about and did not hear (unheardWarn).
	unheard int

	// busyAt is the last time the microphones were seen to be somebody else's (a call, a camera
	// talkback, a mute). What goes up when confirming, or as wake word audio, includes up to two seconds
	// before the wake, which must not be theirs; it is kept even while neither is on, so turning one on
	// right after a call doesn't find it stale. busyAtNS mirrors busyAt in Unix nanoseconds for
	// off-loop readers (willCheckWake via ChimeNow).
	busyAt   time.Time
	busyAtNS atomic.Int64

	// quietAt is when this device last finished speaking a reply or chime on the loop, and soundEnded
	// when an announcement finished off the loop (announce.go), in Unix nanoseconds: a confirmed wake's
	// pre-ask history (#832) never reaches back into the device's own speech.
	quietAt    time.Time
	soundEnded atomic.Int64

	// replyEnded is when this device last finished speaking a reply (replyOver), in Unix nanoseconds
	// and zero for never, for a reader off the loop (spokeSince). It is not quietAt: that also moves
	// for a failure tone and for any sound a cancel stopped, and neither is speech.
	replyEnded atomic.Int64

	// announcing counts Home Assistant announcements currently holding or awaiting AnnounceFinished,
	// questions numbers announced questions shown as replying so their audio and cut-off events stay
	// paired with the one on screen, replyingID is the reply currently claiming the speaker, and
	// preemptedReply is a reply cut off by a Home Assistant announcement (#830), so leaving
	// phaseReplying never steals that announcement's AnnounceFinished response.
	announcing     atomic.Int32
	questions      atomic.Uint64
	replyingID     atomic.Uint64
	preemptedReply atomic.Uint64

	// audioDropped counts the audio messages sendAudio dropped because the queue to Home Assistant was
	// full, for the turn's "sent audio" line. Written by the streamers, read by them.
	audioDropped atomic.Uint64
}

// graceStart is how long to wait for a stopped run to close before starting the next one anyway.
const graceStart = 750 * time.Millisecond

// drainFor is the same for a run stopped as a mistake, which Home Assistant goes on with: long enough
// for a quick answer to arrive and be dropped, short enough that a wake held behind it still feels
// like an answer to the word.
const drainFor = 3 * time.Second

// nextTurn is a turn to open: which slot, and whether it follows a reply rather than a wake word.
type nextTurn struct {
	slot     int
	followUp bool

	// longer is a follow-up that is longer listening (longer.go).
	longer *longTurn

	// woke is a turn the wake word opened, rather than a button, Home Assistant or a follow-up: the
	// only kind that can have been opened by mistake.
	woke bool

	// asked is a turn Home Assistant opened, after an announcement that wants an answer.
	asked bool

	// remote is a turn asked for with a button in Home Assistant, on a slot an add-on answers.
	remote bool

	// at is when it was asked for, which a turn held back in pending opens later than.
	at time.Time

	// waited is the event's waited: how much more history the turn sends.
	waited time.Duration

	// afterWatch is a turn that waited for a run at the wake word stage to close. Home Assistant's engine
	// may have heard the same word in it just before, and refuses that phrase again for a moment as a
	// second device hearing it: so the first slot's turn reports no phrase, which reaches the same
	// first pipeline (hawake.go).
	afterWatch bool

	// continued is a turn on a run that is already open: Home Assistant's wake word engine heard the
	// word, and the run went on to listening by itself (hawake.go).
	continued bool

	// confirmed is a wake the device was not sure of that Home Assistant confirmed (hawake.go): at is
	// then when the device's own engine scored it, and the turn reaches back to there (historyFor).
	// candidate is an under-threshold candidate (rather than a faint wake over the threshold), whose
	// pre-roll reaches mic.ConfirmHistory before the ask (#832) and reports peak as its wake score.
	// wordEnded is when a faint wake's word ended, zero when the engine does not say.
	confirmed bool
	candidate bool
	peak      float64
	wordEnded time.Time

	// clarity is how clearly Nearest device heard the wake that opened it, for the turn's event (#727).
	clarity wakeClarity

	// chimed is when its wake sound played, at the word and before the devices decided which answers
	// (#727): the turn opens without a second one, and what it sends is timed from that one. Zero for
	// a turn that chimes as it opens.
	chimed time.Time

	// overTurn is a wake word won while a device in the contest had a turn running (#102): the turn
	// opens without wake word audio, since another device's reply may be underneath the word in the
	// microphones and Home Assistant's verifier would reject it.
	overTurn bool

	// rtResume is a realtime follow-up that keeps the session the last turn opened, rather than opening
	// one of its own, so the provider still has the conversation (#487). idle keeps the session for it
	// instead of closing it, and start reuses it rather than dialing.
	rtResume bool

	// replyEnd is when the reply or announcement that preceded this turn handed its last speech to
	// the speaker's playback buffer (excluding any trailing silence tail), zero otherwise (#960).
	replyEnd time.Time

	// wakeToken pairs an add-on wake turn with the exact wakeCrossing recorded by WakeCrossedAddon.
	wakeToken uint64

	// ranOn is a request that ran straight on from a word Home Assistant heard in a streaming run
	// (afterword.go): at is when it heard it, and the turn sends reach from before that.
	ranOn bool
	reach time.Duration
}

// reply is which answer is being spoken, and how. Only one of them is set: a url means it is being
// fetched whole, a stream means it is arriving over the API. Both play under one claim on the speaker.
type reply struct {
	url    string
	stream *stream

	// early is a reply fetched from url as it arrives, through the slot's Reply buffer (Streamed, or
	// Early, where the url sent again at the end is the same reply).
	early bool

	// id tells this reply's evPlaying from a stopped one's. Zero is no reply.
	id uint64

	// began is when its audio started, zero until it has (Replying).
	began time.Time
}

func newConversation(vs *esphome.VoiceSatellite) *conversation {
	c := &conversation{
		vs:      vs,
		source:  mic.Get(),
		speaker: speaker.Get(),
		sound:   speaker.Sound(),
		player:  media.Get(),
		ring:    light.Get(),
		leds:    led.Get(),
		log:     activity.Get(),
		events:  make(chan event, 128),
		out:     make(chan func() error, outDepth),
		now:     time.Now,
	}
	c.ha = ha{vs: vs, watch: c.startWatch, startWake: c.startWithWake, send: c.sendChannels}
	c.direct = newDirect(c.postSure)
	c.realtime = newRealtime(c.postSure)
	c.be = c.ha

	vs.OnPipelineEvent = c.pipeline
	vs.OnTTSAudio = c.tts
	vs.OnAnnounce = c.announce
	vs.OnStartRequestAccepted = func(port uint32, failed bool) {
		if failed {
			slog.Error("home assistant refused the turn")
			c.post(event{kind: evError, code: "refused"})
			return
		}
		if port != 0 {
			// The legacy UDP path is not implemented; audio goes over the API.
			slog.Warn("home assistant asked for udp audio", "port", port)
		}
	}
	return c
}

// outDepth is how far behind Home Assistant may fall before audio is dropped, in frames of 20ms.
const outDepth = 64

// send queues a message rather than writing it. Ordering is why there is one queue and not a
// goroutine each: Start, the audio, End and Stop only mean anything in that order.
func (c *conversation) send(what string, fn func() error) {
	select {
	case c.out <- fn:
	default:
		slog.Warn("dropped a message to home assistant", "what", what)
	}
}

// sendAudio queues a frame or drops it. Audio held back until a stalled link recovers is audio
// nobody wants by then, and the frame is copied because the caller reuses it.
func (c *conversation) sendAudio(be backend, b []byte) {
	frame := append([]byte(nil), b...)
	select {
	case c.out <- func() error { return be.Audio(frame) }:
	default:
		c.audioDropped.Add(1)
	}
}

// historyWait is how long a turn's history may wait for room in the queue to Home Assistant. Unlike a
// frame it is the start of the request, said before the turn opened and nowhere else (#477).
//
// It is kept under what the microphone holds for a listener (eight frames, 160 ms; mic.listenLocked):
// the turn reads no frames while it waits, and a longer wait would trade the end of the history for
// the speech right after it.
const historyWait = 120 * time.Millisecond

// sendHistory queues a turn's history as sendAudio does a frame, but waits up to historyWait for room
// rather than dropping it at once. It reports whether the leading wakeBytes of pre-detection wake
// word audio all made it into the queue (always true when wakeBytes is zero).
//
// It goes in pieces of confirmChunk samples, as the history of a wake Home Assistant is asked about does
// (watchAudio): one message of it all broke a turn that had waited on another device's question
// (#728), since a wake held for the house's decision reaches back up to mic.Held, ten seconds or 320 KB,
// and one encrypted message to Home Assistant carries at most 65515 bytes, which the wire refuses
// outright rather than splitting. Single frames would be the other choice, but 150 of them overflow
// a queue sized for 64. The wait is one for the whole history, so the turn still reads its frames
// in time; what found no room by then is counted once, and its length logged.
func (c *conversation) sendHistory(ctx context.Context, be backend, b []byte, wakeBytes int) bool {
	return c.sendPieces(ctx, len(b), wakeBytes, func(from, to int) func() error {
		chunk := append([]byte(nil), b[from:to]...)
		return func() error { return be.Audio(chunk) }
	})
}

// sendPieces queues size bytes of history as sendHistory does, piece making the message for each.
// It returns false when a piece overlapping the leading wakeBytes could not be queued within
// historyWait: continuing would shift where Home Assistant thinks the wake word ends, so the caller
// ends the turn quietly instead. Drops after wakeBytes behave as before and return true. Without
// wake word audio (wakeBytes == 0), a canceled context still counts and logs the unsent history just
// like a timeout, keeping behavior unchanged for pipelines without Voice Support.
func (c *conversation) sendPieces(ctx context.Context, size, wakeBytes int, piece func(from, to int) func() error) bool {
	t := time.NewTimer(historyWait)
	defer t.Stop()
	for at := 0; at < size; {
		if wakeBytes > 0 && ctx.Err() != nil {
			return true
		}
		n := min(size-at, 2*confirmChunk)
		select {
		case c.out <- piece(at, at+n):
			at += n
			continue
		case <-ctx.Done():
			if wakeBytes > 0 {
				return true
			}
		case <-t.C:
		}
		c.audioDropped.Add(1)
		if at < wakeBytes {
			slog.Warn("ending turn quietly: wake word audio could not be queued to home assistant",
				"sent_ms", at*1000/(2*mic.Rate), "wake_ms", wakeBytes*1000/(2*mic.Rate))
			return false
		}
		slog.Warn("a turn's history was not sent: the queue to home assistant stayed full", "ms", (size-at)*1000/(2*mic.Rate))
		return true
	}
	return true
}

// clearOut empties any messages still waiting in c.out without blocking if another goroutine drains
// the last one concurrently.
func (c *conversation) clearOut() {
	for {
		select {
		case <-c.out:
		default:
			return
		}
	}
}

// sends drains the queue. A failure ends the turn through the same path a pipeline error takes, and
// whatever is still queued belonged to that turn, so it goes with it.
func (c *conversation) sends(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case fn := <-c.out:
			if err := fn(); err != nil {
				slog.Error("sending to home assistant failed", "err", err)
				c.clearOut()
				c.post(event{kind: evError, code: "send", msg: err.Error()})
			}
		}
	}
}

// post hands an event to the run loop. It never blocks: an event dropped because the queue is full
// is better than stalling the connection's read loop.
func (c *conversation) post(e event) {
	select {
	case c.events <- e:
	default:
		e.dropped()
		slog.Warn("conversation event dropped", "kind", e.kind, "phase", c.Phase())
	}
}

// postSure is post for what must arrive (an answer's speech and its end, from realtime or direct voice): it
// waits a while for room rather than dropping it. Never from the conversation's own goroutine, which empties the
// queue.
func (c *conversation) postSure(e event) {
	select {
	case c.events <- e:
	case <-time.After(postWait):
		e.dropped()
		slog.Warn("conversation event dropped after waiting", "kind", e.kind, "phase", c.Phase())
	}
}

// dropped counts a chunk that will never reach the reply's errand as taken: its sender would otherwise go
// on holding room for it (speechAhead).
func (e event) dropped() {
	if e.taken != nil {
		e.taken.Add(1)
	}
}

// postWait is how long postSure waits for room.
const postWait = 2 * time.Second

// Phase is what it is doing, for anything outside that needs to know.
func (c *conversation) Phase() phase { return phase(c.visible.Load()) }

// progressEvery is the least time between two tellings of a reply's words so far: each lays the screen's
// words out again, and is a message to every add-on given them, which one that falls behind is
// disconnected over. A variable for the tests.
var progressEvery = 150 * time.Millisecond

// watchTick is how often the conversation checks for changes that have no event of their own,
// including whether the microphones are held by a call, a camera talkback, or a mute (evWatch).
// Because busyAt is only refreshed on this tick, a busy period can end up to one watchTick after it.
const watchTick = time.Second

// Run owns the conversation until ctx is canceled.
func (c *conversation) Run(ctx context.Context) {
	c.claim = c.leds.Claim(led.PriorityTurn)
	defer c.claim.Release()

	safe.Go("voice sender", func() { c.sends(ctx) })

	tick := time.NewTicker(watchTick)
	defer tick.Stop()

	for {
		var expired, waited, chimeFallback <-chan time.Time
		if c.deadline != nil {
			expired = c.deadline.C
		}
		if c.grace != nil {
			waited = c.grace.C
		}
		if c.chimeTimer != nil {
			chimeFallback = c.chimeTimer.C
		}

		select {
		case <-ctx.Done():
			c.handle(event{kind: evCancel})
			return
		case <-expired:
			c.handle(event{kind: evTimeout})
		case <-waited:
			c.handle(event{kind: evPending})
		case <-chimeFallback:
			c.handle(event{kind: evChimeFallback})
		case <-c.watchTimeout():
			c.handle(event{kind: evUnconfirmed})
		case <-tick.C:
			c.handle(event{kind: evWatch})
		case e := <-c.events:
			c.handle(e)
		}
	}
}

// handle is the transition table. Anything an event cannot do from the current phase is dropped
// here, which is what makes the whole thing idempotent. A run at Home Assistant's wake word stage
// takes its own events first, and whether one should be open is considered after every event.
func (c *conversation) handle(e event) {
	if !c.watchEvent(e) {
		c.turnEvent(e)
	}
	if e.kind == evWatch {
		c.longerCheck()
		c.liveCheck()
	}
	c.consider()
}

// ofRun is whether an event is one Home Assistant sends for a run: one that arrives for a turn before its
// own run has started (lateRun) is the run before's. Not an error, which the new run may send before it
// starts at all (another device answered first).
func ofRun(k eventKind) bool {
	switch k {
	case evSTTStart, evHeard, evSpeaking, evReplyText, evReplyURL, evEarlyReply, evContinue,
		evStreamStart, evStreamAudio, evStreamEnd, evRunEnd:
		return true
	}
	return false
}

// dropQuestion takes an announced question off the screen when no turn is there to answer it.
func (c *conversation) dropQuestion() {
	c.questionID = 0
	if c.phase == phaseIdle && c.shown.Phase == phaseReplying.String() {
		c.shown.Phase = phaseIdle.String()
		c.shown.Audio = false
		Changed.Emit(c.shown)
	}
}

func (c *conversation) turnEvent(e event) {
	if c.live != nil && c.liveEvent(e) {
		return
	}
	if c.lateRun && c.phase != phaseIdle && ofRun(e.kind) {
		e.dropped()
		slog.Debug("an event of the run before this turn's, dropped", "kind", e.kind, "phase", c.phase)
		return
	}
	switch e.kind {
	case evScored:
		c.scored(e.slot, e.peak, e.at)

	case evStart:
		// A turn that could not open (no pipeline, the microphones on a camera call) leaves no answer
		// to follow an announced question, so the question goes as a cut-off one does. One only put off
		// (a wake word run or a mistaken turn still closing) opens in a moment: the question stays.
		if !c.start(nextTurn{slot: e.slot, woke: e.woke, asked: e.asked, remote: e.remote, at: e.at, waited: e.waited, clarity: e.clarity, chimed: e.chimed, overTurn: e.overTurn, replyEnd: e.replyEnd, wakeToken: e.wakeToken}) && c.pending == nil {
			c.dropQuestion()
		}

	case evSpeaking:
		if c.followUp && c.phase == phaseListening {
			c.arm(wakeword.MaxListen(c.slot))
		}

	case evSpokeEnd:
		// The device heard the speaker finish before the pipeline did, which with a television or
		// other voices in the room it may never do. Ending the audio is what the pipeline's own end
		// does, and it goes on to transcribe and answer what it has. The id keeps a late one from an
		// earlier turn from ending this one.
		if c.phase == phaseListening && e.text == c.turn.ID() {
			slog.Info("end of speech heard here, ending the turn", "slot", c.slot+1)
			c.think()
		}

	case evLookHere:
		if c.phase != phaseIdle {
			c.lookHere = true
		}

	case evAnnouncing:
		// A question from Home Assistant (start_conversation) is on the screen as a reply would be,
		// while it is said; the turn that answers it opens after it. Not over a turn of its own.
		if c.phase == phaseIdle {
			c.questionID = e.reply
			c.shown = State{Phase: phaseReplying.String(), Reply: e.text}
			Changed.Emit(c.shown)
		}

	case evAnnounceAudio:
		if c.phase == phaseIdle && e.reply != 0 && e.reply == c.questionID &&
			c.shown.Phase == phaseReplying.String() && !c.shown.Audio {
			c.shown.Audio = true
			Changed.Emit(c.shown)
		}

	case evAnnounced:
		if e.reply == 0 || e.reply == c.questionID {
			c.dropQuestion()
		}

	case evLonger:
		if c.phase != phaseIdle && e.longer != nil {
			c.askedLonger = e.longer
		}

	case evLongerHeard:
		c.longerStarted(e.text)

	case evEffect:
		c.effectPosted.Store(false)
		if name := c.effect.Load(); name != nil {
			c.showEffect(*name)
		}

	case evContinue:
		// The pipeline asked a question. Its answer is owed after the reply has been spoken, so this
		// only records the intent; evPlayed opens it.
		// Never for realtime voice, whose next turn is a session of its own (rtBackend.finish): a
		// Home Assistant run's late question is not its.
		if _, rt := c.be.(*rtBackend); c.phase != phaseIdle && !rt {
			slog.Info("pipeline asked for an answer", "slot", c.slot+1)
			c.pending = &nextTurn{slot: c.slot, followUp: true}
		}

	case evHeard:
		if pageAsked(e.text) {
			c.lookHere = true
		}
		// The last words heard decide (#510): realtime voice can hear more than once in a turn, and
		// "thanks... and turn on the lights" is not a goodbye.
		if e.text != "" {
			c.saidAt = c.now()
			phrase, _ := c.phraseFor(c.slot)
			c.closing = closingPhrase(e.text) || stopAlone(e.text, phrase)
			c.closingExact = closingExact(e.text)
		}
		if e.text != "" {
			slog.Info("heard", "slot", c.slot+1, "text", activity.Said(e.text))
			c.log.Heard(e.text)
			c.shown.Heard = e.text
			Changed.Emit(c.shown)
		}
		// Home Assistant has no alarm of this device's to stop or snooze, so "stop the alarm" and
		// "snooze for ten minutes" are acted on here, whatever it goes on to answer.
		if ring.IsSounding() {
			if stopsRing(e.text) {
				slog.Info("heard a stop over a ring, ending it", "text", activity.Said(e.text))
				ring.End()
			} else if minutes, ok := ring.SnoozeAsked(e.text); ok {
				slog.Info("heard a snooze over a ring", "text", activity.Said(e.text), "minutes", minutes)
				ring.SnoozeFor(minutes)
			}
		}
		c.turn.Heard(e.text)

		// "Stop" and "that's all" in longer listening are said to the device: it stops, with no answer.
		if c.longer != nil && c.phase != phaseIdle && !ring.IsSounding() && longerOver(e.text) {
			slog.Info("longer listening ended by what was said", "slot", c.slot+1)
			c.clearPending()
			c.idle("longer listening over", activity.Answered)
			return
		}

		// A stop said to a ring is answered by the ring ending, here or by the stop word a moment
		// before (#754): Home Assistant has no ring of the device's to stop, and "Stop" sent on to it
		// is a stop for media, answered "Sorry, no device is playing". The turn ends quietly, as one
		// woken by mistake does, and the rest of Home Assistant's run is not taken up. Only in a turn
		// opened over a ring: a "stop" said with nothing ringing is Home Assistant's to answer.
		if c.overRing && c.phase != phaseIdle && stopsRing(e.text) {
			slog.Info("heard a stop in a turn opened over a ring, answered by the ring ending", "slot", c.slot+1)
			c.clearPending()
			c.idle("stopped the ring", activity.Answered)
			if !c.stopsAtOnce() {
				c.draining = true
				c.grace = time.NewTimer(drainFor)
			}
			return
		}

		// The same for a video the turn was opened over: "stop", "stop playing", "stop the video" end it
		// here, and the turn ends quietly with it, the picture going being the answer. A ring over the
		// video is what a stop is for first, so not while one sounds or the turn was opened over one.
		if c.overVideo && !c.overRing && !ring.IsSounding() && c.phase != phaseIdle && stopsVideo(e.text) {
			slog.Info("heard a stop in a turn opened over a video, stopping it", "slot", c.slot+1)
			// Before the turn ends, so the screen it leaves has no video to uncover and carry on.
			stopVideo()
			c.clearPending()
			c.idle("stopped the video", activity.Answered)
			if !c.stopsAtOnce() {
				c.draining = true
				c.grace = time.NewTimer(drainFor)
			}
			return
		}

		// "Show the front door": the screen has put the camera up on hearing it (it heard the transcript
		// above, before this), and Home Assistant, with no way to show this device's cameras, would only
		// answer that it cannot. The turn ends quietly, the camera being the answer. Not for realtime
		// voice, whose model answers the audio, nor when no camera on the device's list is named: that
		// one is Home Assistant's to answer.
		if _, rt := c.be.(*rtBackend); !rt && c.phase != phaseIdle && e.text != "" && shownHere != nil && shownHere(e.text) {
			slog.Info("heard a camera asked for, shown here", "slot", c.slot+1)
			c.clearPending()
			c.idle("showed the camera", activity.Answered)
			if !c.stopsAtOnce() {
				c.draining = true
				c.grace = time.NewTimer(drainFor)
			}
			return
		}

		// A wake word followed by only what speech-to-text writes for noise was a wake by mistake. It
		// ends here, before the answer to "Thank you." is spoken to an empty room. A follow-up is left
		// alone: "yeah" and "okay" are answers there.
		//
		// Home Assistant goes on with the run it was told to stop, and its last events are still to
		// come: a wake in the meantime waits for them (draining), or they would land in its turn.
		// Realtime voice is answered by the model that heard the audio, whatever its transcript was
		// taken for, and the transcript can come after the answer has begun: only nothing heard at all
		// is a mistake there.
		_, rt := c.be.(*rtBackend)
		if c.woke && c.phase != phaseIdle && onlyNoise(e.text) && (!rt || e.text == "") {
			slog.Info("heard only what noise is written as; the wake was a mistake", "slot", c.slot+1)
			slot, opened := c.slot, c.opened
			c.clearPending()
			c.idle("woken by mistake", activity.NoSpeech)
			// The built-in brain and realtime voice stop at once and send nothing more.
			if !c.stopsAtOnce() {
				c.draining = true
				c.grace = time.NewTimer(drainFor)
			}
			Mistaken.Emit(Mistake{Slot: slot, Heard: e.text, Opened: opened})
			return
		}
		// "Call Mom", with Mom in the phone book: the device places the call itself (callvoice.go).
		if who, words, ready, ok := c.heardCall(e.text, rt); ok {
			c.callFromTurn(who, words, ready)
			return
		}
		// Realtime voice's listening is ended by this device hearing the speaker finish (evSpokeEnd),
		// never by a transcript, which can be of part of the question.
		if c.phase == phaseListening && !rt {
			c.think()
		}

	case evReplyProgress:
		// The words of a realtime answer so far, while it is being said. Only the screen's and the
		// add-ons': the log and the history have the answer whole (evReplyText). One that comes while
		// the device listens is left from the turn before.
		if c.phase != phaseThinking && c.phase != phaseReplying {
			return
		}
		shown := withoutTags(withoutOpenTag(e.text))
		if shown == "" || c.shown.Reply == shown {
			return
		}
		if c.shown.Reply == "" {
			// The clock is the answer before's until this one's audio plays, and has all of it said: a
			// long answer would open on its last page.
			replyArrived(time.Now(), false)
		}
		c.shown.Reply = shown
		// Ahead of the audio they are kept for the change to replying that comes with it (enter). A
		// provider can send dozens of pieces in a second: what is held back goes with the next one, or
		// with the whole reply.
		if now := time.Now(); c.phase == phaseReplying && now.Sub(c.progressAt) >= progressEvery {
			c.progressAt = now
			Changed.Emit(c.shown)
		}

	case evReplyText:
		// The reply to a turn that has ended, one taken as a mistake say: its run is being stopped, and
		// marking the player as sounding now would hold the music down with nothing to give it back.
		if c.phase == phaseIdle {
			return
		}
		// The log keeps the reply as the voice got it, tags and all, to tell what the voice was asked for.
		slog.Info("replying", "slot", c.slot+1, "text", activity.Said(e.text))
		shown := withoutTags(e.text)
		c.log.Replied(shown)
		c.turn.Replying(shown)
		// Words that came as they were said have their clock, and the audio of an answer that came
		// quicker than it is said is still playing: ending the clock would turn to the last page.
		if !e.spoken || c.shown.Reply == "" {
			replyArrived(time.Now(), e.spoken)
		}
		c.shown.Reply = shown
		Changed.Emit(c.shown)
		if c.phase == phaseListening {
			c.think()
		}
		c.player.Sounding(true)

	case evStreamStart:
		c.staleStream = c.reply.url != ""
		if c.staleStream {
			return
		}
		// The turn has to be claimed before the audio arrives: Home Assistant closes the run as soon
		// as it has handed over the text, and a turn still only thinking would take that as the end
		// and go idle, discarding everything that followed.
		if c.phase != phaseIdle && c.streamsReply() {
			c.speak("")
		}

	case evEarlyReply:
		if c.phase == phaseIdle || c.phase == phaseReplying || c.runURL == "" ||
			wakeword.Delivery(c.slot) != config.DeliveryEarly || c.streamsReply() {
			return
		}
		// A player chosen for replies is handed the url now too, rather than once the reply is written
		// and downloaded (#707): playElsewhere sees the reply is early.
		slog.Info("reply fetched early", "slot", c.slot+1)
		c.speakReply(c.runURL, true, true)

	case evReplyURL:
		// The url is where Home Assistant serves the reply, at the announcement rate, as it is made:
		// how every reply played here comes (FeaturesFor). It arrives once the agent has written the
		// reply; the speech may still be being made, and plays as it arrives.
		//
		// On a connection offered the speaker the reply is streamed over the API as well, as 16 kHz,
		// and this arrives before the first streamed byte. Ignoring the url then leaves the streamed
		// copy to arrive on its own, exactly as it would have if Home Assistant had sent no url.
		if c.phase == phaseIdle || c.streamsReply() {
			return
		}
		// A player chosen for replies is sent the url whole, whatever the slot's setting is, as it
		// always was; Early's reply already playing there is not sent again (below).
		switch wakeword.Delivery(c.slot) {
		case config.DeliveryEarly:
			// Already playing as it is written, here or on the chosen player: this is the same reply,
			// and sending it again would have it said twice. Without the offer (an agent that does not
			// stream), it is fetched here as it arrives, as Streamed is.
			if c.phase == phaseReplying && c.reply.early {
				return
			}
			if replyPlayer() == "" {
				c.speakReply(e.url, true, false)
				return
			}
		case config.DeliveryStream:
			// Streamed plays the url as it arrives through the slot's Reply buffer, which is what the
			// stream over the API was played through.
			if replyPlayer() == "" {
				c.speakReply(e.url, true, false)
				return
			}
		}
		c.speak(e.url)

	case evStreamAudio:
		// Retired as soon as a url arrives.
		if c.phase == phaseIdle || c.reply.url != "" || c.staleStream {
			e.dropped()
			return
		}
		if c.phase != phaseReplying {
			c.speak("")
		}
		if !c.reply.stream.send(e.audio, e.rate, e.taken) {
			e.dropped()
		}

	case evStreamEnd:
		// Everything Home Assistant is going to send has been sent. What the errand is still holding
		// back for the cushion plays, and it finishes once that has been heard.
		if c.staleStream {
			c.staleStream = false
			return
		}
		if c.phase == phaseReplying && c.reply.stream != nil {
			c.reply.stream.done()
		}

	case evPlayed:
		c.reported(e.at)
		if c.phase == phaseReplying {
			slot := c.slot
			_, rt := c.be.(*rtBackend)

			// Continual conversation: the slot keeps listening after every reply, not only the ones Home
			// Assistant asked to continue - as many times in a row as the slot allows. Realtime voice used to
			// be left out, each of its turns a session of its own with no memory of the last; it now keeps
			// that session open across the follow-up (#487, rtResume), so the provider still has the
			// conversation. Its pending turn is set before idle, which then keeps the session rather than
			// closing it; every other pipeline's is set after, opening a turn of its own as before.
			// An add-on's answer that asked for longer listening has it whatever the slot's follow-ups are,
			// and with its page on the screen: it is what the page is talked to with.
			long := c.longerNext()
			willFollow := long != nil || c.followsReply(slot)
			if long != nil {
				c.pending = &nextTurn{slot: slot, followUp: true, rtResume: rt, longer: long}
			} else if rt && willFollow {
				c.pending = &nextTurn{slot: slot, followUp: true, rtResume: true}
			}
			c.idle("spoken", activity.Answered)
			if willFollow && c.pending == nil {
				c.pending = &nextTurn{slot: slot, followUp: true}
			}
			if c.pending != nil && c.pending.followUp && !e.replyEnd.IsZero() {
				c.pending.replyEnd = e.replyEnd
			}
			c.startPending()
		}

	case evRunEnd:
		// While idle this is the stopped run closing, which is what a held-back turn is waiting for.
		if c.phase == phaseIdle {
			c.startPending()
			return
		}
		// A reply is on its way or playing and owns the ring and the player until it has been heard.
		if c.phase != phaseReplying {
			if long := c.longerAgain(); long != nil {
				_, rt := c.be.(*rtBackend)
				c.pending = &nextTurn{slot: c.slot, followUp: true, rtResume: rt, longer: long}
				c.idle("nothing said", activity.NoSpeech)
				c.startPending()
				return
			}
			c.idle("ended", activity.Answered)
		}

	case evStopped:
		// "Stop", "aus": over, with nothing said and no listening after it. Whatever else a stop is for (a
		// ring, a video) has been seen to as it was heard.
		if c.phase == phaseIdle {
			return
		}
		slog.Info("heard only a stop; the conversation is over", "slot", c.slot+1)
		c.clearPending()
		c.shown.Reply = "" // words that came before the stop was made out: the answer is not given, nor left up
		if c.phase == phaseReplying {
			c.sound.Silence() // what was said before the words came: nothing else gives the speaker back
		}
		c.idle("stopped", activity.Answered)

	case evPending:
		c.startPending()

	case evPlaying:
		// Only the reply being spoken. An announcement used to post this too, and one made while a
		// turn was thinking took its deadline away, so a pipeline that never answered left the turn
		// thinking for good. And a reply stopped just after its audio was queued can have left its own
		// waiting in the loop, to be handled in the next turn.
		if e.reply == 0 || e.reply != c.reply.id {
			return
		}
		c.disarm()
		// Told once a turn: a repeat of its evPlaying, or that of the url that took a streamed reply
		// over (speakReply), is not a second start.
		if c.reply.began.IsZero() {
			c.reply.began = c.now()
			Replying.Emit(Reply{Began: c.reply.began})
		}

	case evReplyAudio:
		// Told once a turn when the first reply audio reaches the speaker; a late event from a
		// canceled reply or a URL taking over a streamed reply that already played does not fire again.
		if c.phase != phaseReplying || e.reply == 0 || e.reply != c.reply.id || c.shown.Audio {
			return
		}
		c.shown.Audio = true
		Changed.Emit(c.shown)

	case evCutOff:
		// An announcement, or an alarm, took the speaker from the reply. Nothing else would end the
		// turn: its deadline went when the reply's audio arrived, and only a reply that played out
		// posts evPlayed, so it stayed replying until somebody canceled it. It ends here, and nothing
		// follows it: listening again would open over whatever cut it off.
		if c.phase != phaseReplying || e.reply != c.reply.id {
			return
		}
		slog.Info("the reply was cut off by another sound", "slot", c.slot+1)
		c.clearPending()
		c.turn.Cancels(activity.CutOff)
		c.idle("cut off", activity.Canceled)

	case evError:
		// Two devices in earshot both hear the wake word and both start a turn. Home Assistant keeps the
		// first and refuses the rest, so this arrives on every device that lost — which is not a failure
		// of any of them, and a chime and a red ring say the opposite to the room. It ends the turn and
		// says nothing: the device that won is about to light up and answer.
		if e.code == errDuplicate {
			slog.Info("another device answered first", "slot", c.slot+1, "message", e.msg)
			c.clearPending()
			c.turn.Cancels(activity.AnsweredElsewhere)
			c.idle("answered elsewhere", activity.Canceled)
			c.leds.Busy().Flash(led.WorkElsewhere, yieldFlash)
			return
		}

		// Nothing to write down: nobody spoke after the wake word, or not to this device. The chime and
		// the red ring are for something failing, and nothing has: the turn ends quietly.
		if e.code == errNoText {
			slog.Info("nothing was said", "slot", c.slot+1, "follow-up", c.followUp)
			slot, opened, mistaken := c.slot, c.opened, c.woke && c.phase != phaseIdle
			c.clearPending()
			c.idle("nothing said", activity.NoSpeech)
			if mistaken {
				Mistaken.Emit(Mistake{Slot: slot, Opened: opened})
			}
			return
		}

		slog.Error("pipeline error", "slot", c.slot+1, "code", e.code, "message", e.msg)
		c.clearPending()
		c.fails(failureFor(e.code))
		c.turn.Fails(e.code)
		c.idle("failed", activity.Failed)
		c.trouble()

	case evSTTStart:
		// Home Assistant moved the run on to speech-to-text, which only happens once Voice Support
		// has accepted the wake word audio (WAKE_WORD_END can precede WAKE_WORD_REJECTED, hawake.go).
		// Play the held wake sound now (#954).
		c.playHeldChime("accepted")

	case evChimeFallback:
		// No verdict arrived within wakeChimeFallback: play the wake sound anyway so a slow or
		// unreachable Voice Support app never leaves a live turn silent, and disarm any second play.
		c.playHeldChime("fallback")

	case evWakeRejected:
		// Home Assistant's own check of the wake word (Next-generation voice with a verifier, D912) heard
		// something else, and goes on with the run unless the device ends it, as ESPHome's satellite does:
		// it stops listening and goes back to waiting. Nothing has failed, so no chime and no red ring,
		// and nothing is answered. A rejection that arrives after the turn has ended has nothing to end.
		//
		// Wait for the rejected run's RUN_END (or drainFor) before letting a new turn open, as every
		// mistaken-turn path does: otherwise a RUN_END arriving later than graceStart could close a
		// retry turn.
		if c.phase == phaseIdle {
			return
		}
		slog.Info("Home Assistant's wake word check said no; ending the turn quietly", "slot", c.slot+1,
			"phase", c.phase)
		slot, opened, woke := c.slot, c.opened, c.woke
		c.clearPending()
		c.turn.Cancels(activity.WakeRejected)
		c.idle("wake word rejected", activity.Canceled)
		if !c.stopsAtOnce() {
			c.draining = true
			c.grace = time.NewTimer(drainFor)
		}
		if woke {
			Mistaken.Emit(Mistake{Slot: slot, Opened: opened})
		}

	case evWakeDropped:
		// A piece of the pre-detection wake word audio could not be queued in time, or the
		// subscription changed before StartWake ran, so continuing would stream misaligned or
		// unrequested audio. Stop the pump and empty any queued audio from this turn before idling
		// so the stop request is never dropped by a full queue; the id keeps a late event from an
		// earlier turn from ending this one.
		if c.phase == phaseIdle || c.turn == nil || e.text != c.turn.ID() {
			return
		}
		if c.stopAudio != nil {
			c.stopAudio()
		}
		c.clearOut()
		c.clearPending()
		c.turn.Cancels(activity.Stopped)
		why := e.msg
		if why == "" {
			why = "wake audio dropped"
		}
		c.idle(why, activity.Canceled)
		// Home Assistant may already have started the run: its RUN_END is waited out, as a rejected
		// one's is, so the wake word said again at once is not closed by it. A start that was never
		// sent (the subscription changed first) started no run, and there is nothing to wait out.
		if !c.stopsAtOnce() && !e.unsent {
			c.draining = true
			c.grace = time.NewTimer(drainFor)
		}

	case evCancel:
		c.clearPending()

		// Stopping the sound comes first and does not care whether a turn is open: an announcement
		// plays with nothing else happening, and used to be the one thing cancel could not reach.
		sounding := c.sound.Busy()
		c.sound.Silence()
		if sounding {
			c.quietAt = c.now()
		}

		// The track is left alone. Canceling means the turn is over, and a turn ending is what puts
		// music back up to where it was — whoever wanted the music itself gone said so somewhere else.
		if c.phase == phaseIdle && !sounding {
			// The turn it was for ended before it got here, and may have been remembered as it did: what
			// realtime voice remembers is let go as below. With nothing ever to stop, no cancel comes
			// here; the stop word lets go of it itself (Voice.Interrupt).
			c.realtime.forget()
			return
		}
		slog.Info("canceled", "phase", c.phase, "slot", c.slot+1, "sounding", sounding)
		c.turn.Cancels(activity.Stopped)
		c.idle("canceled", activity.Canceled)
		// What realtime voice remembers goes at every cancel, and after the turn is stopped: Voice.Stop
		// let go of it as it asked for this, and an answer that ended since is not kept either.
		c.realtime.forget()
		feedback.Canceled()

	case evTimeout:
		c.clearPending()

		// Nobody spoke into a turn nobody asked for, which is how a follow-up is meant to end. Every
		// other timeout is something failing: listening means Home Assistant stopped answering,
		// thinking means its pipeline is slower than the slot allows for.
		if c.longer != nil && c.longer.spoke && c.phase == phaseListening {
			slog.Info("listened to the limit; answering what was heard", "slot", c.slot+1)
			c.think()
			return
		}
		if c.followUp && c.phase == phaseListening {
			slog.Info("nothing followed", "slot", c.slot+1)
			c.idle("nothing said", activity.NoSpeech)
			return
		}

		// Realtime voice is answered by what it was sent, and nobody else ends its listening: at the
		// limit, what was heard is the question, as when the device hears the speaker stop.
		if _, rt := c.be.(*rtBackend); rt && c.phase == phaseListening {
			slog.Info("listened to the limit; asking realtime voice to answer what it heard", "slot", c.slot+1)
			c.think()
			return
		}

		switch c.phase {
		case phaseListening:
			slog.Warn("gave up listening", "slot", c.slot+1, "after", wakeword.MaxListen(c.slot))
		case phaseThinking:
			slog.Warn("gave up waiting for an answer", "slot", c.slot+1, "after", wakeword.MaxThink(c.slot))
		}
		c.fails(FailedTimeout)
		c.turn.TimesOut()
		c.idle("timed out", activity.Failed)
		c.trouble()
	}
}

// muted reports whether the microphones are cut. A device that could not take the pin has none.
func (c *conversation) muted() (bool, error) { return mute.Get().Muted() }

// start opens a turn on the pipeline paired with a slot, and reports whether it did.
func (c *conversation) start(n nextTurn) (started bool) {
	slot := n.slot

	// A realtime follow-up keeps the last turn's session open (#487). If the turn cannot open after all -
	// the microphones muted or taken, the day's minutes gone - that session must not be left open and
	// billing: stop it. c.be is still the realtime backend here, kept across idle.
	if n.rtResume {
		defer func() {
			if !started {
				if rt, ok := c.be.(*rtBackend); ok {
					_ = rt.Stop()
				}
			}
		}()
	}

	// A wake the device's own engine was sure of: the word is being said the way it hears it, so what
	// is asked about next is not held back by the ones Home Assistant did not hear before.
	if n.woke && !n.continued && !n.confirmed {
		c.confirmGap, c.nextConfirm, c.refusedPeak = 0, time.Time{}, 0
	}

	// A cut microphone hears nothing, so a turn started from a button would stream silence until it
	// gave up — and worse, would look like the device is listening while it is muted.
	if muted, err := c.muted(); err == nil && muted {
		slog.Info("microphone muted, not starting a turn", "slot", slot+1)
		c.trouble()
		return false
	}

	// Saying the wake word while the device is still listening is part of the sentence, not a new
	// request: acting on it would cut off what the user is in the middle of saying. Once it is
	// thinking or speaking, a wake word is a deliberate interruption and takes the turn over. So it is in
	// longer listening, which waits for somebody who need not say it, and in an add-on's live turn, which
	// listens for minutes.
	if c.phase == phaseListening && c.longer == nil && c.live == nil {
		slog.Info("wake word ignored, still listening", "slot", slot+1)
		return false
	}

	// A wake Home Assistant confirmed is waiting on the devices' decision: a turn asked for here
	// meanwhile, by a button or the device's own engine, takes over before we wait on any closing
	// watch run so a late contest decision cannot overwrite pending (#832).
	if d := c.deciding; c.phase == phaseIdle && d != nil {
		if d.afterWord && n.woke && slot == d.w.slot {
			slog.Info("wake word ignored, home assistant has just heard it", "slot", slot+1)
			return false
		}
		slog.Info("a turn asked for while the devices decide on a confirmed wake", "slot", slot+1)
		c.undecide()
		n.afterWatch = true
		if d.continued {
			c.closeRun()
		}
	}

	// A run is open at Home Assistant's wake word stage: it is stopped, and the turn waits for it to
	// close, as one that interrupts a turn does.
	if c.phase == phaseIdle && c.watch != nil {
		if !c.watch.closing {
			c.closeWatch()
		}
		slog.Info("waiting for the wake word run to close", "slot", slot+1)
		n.afterWatch = true
		c.pending = &n
		if c.grace == nil {
			c.grace = time.NewTimer(graceStart)
		}
		return false
	}

	// A turn ended as a mistake is still being closed by Home Assistant (draining): this one waits for
	// that, as one that interrupts a turn does.
	if c.phase == phaseIdle && c.draining {
		if p := c.pending; p != nil && p.ranOn && n.woke && slot == p.slot {
			// The device's own engine on the same word: the turn waiting has its start already, and
			// reports no phrase, which Home Assistant would refuse so soon after hearing it.
			slog.Info("wake word ignored, home assistant has just heard it", "slot", slot+1)
			return false
		}
		slog.Info("waiting for the mistaken turn's run to close", "slot", slot+1)
		c.pending = &n
		return false
	}

	if c.phase != phaseIdle {
		slog.Info("conversation interrupted", "was", c.phase, "from", c.slot+1, "slot", slot+1)
		c.sound.Silence()
		// A wake sound played at the word (#727) and still sounding has just been cut with the rest: the
		// turn chimes again as it opens, or it would open with no sound at all.
		chimed := n.chimed
		if !chimed.IsZero() && c.now().Sub(chimed) < toneEnds(slot, n.followUp) {
			slog.Info("the early wake sound was cut by the interrupt; the turn chimes as it opens", "slot", slot+1)
			chimed = time.Time{}
		}

		// Held back before the turn ends, so that ending it does not hand the speaker back to a track
		// for the moment it takes the next turn to open. A wake word interrupting this device's own
		// turn also marks overTurn (#102), so its turn opens without wake word audio even with nearest
		// device off or alone.
		c.pending = &nextTurn{
			slot: slot, woke: n.woke, asked: n.asked, remote: n.remote, at: n.at, waited: n.waited,
			afterWatch: n.afterWatch, confirmed: n.confirmed, candidate: n.candidate, peak: n.peak,
			clarity: n.clarity, chimed: chimed, overTurn: n.overTurn || n.woke, replyEnd: n.replyEnd,
			wakeToken: n.wakeToken, wordEnded: n.wordEnded, ranOn: n.ranOn, reach: n.reach,
		}
		c.turn.Cancels(activity.Interrupted)
		c.idle("interrupted", activity.Canceled)
		c.showWaiting(slot)

		// The stopped run has yet to close, and its last events are still on their way.
		c.grace = time.NewTimer(graceStart)
		return false
	}
	c.clearPending()

	// The microphones are going out of a camera (feature/talkback) or into takes of a word
	// (feature/takes): no turn opens on them, however it was asked for - a wake word, the button,
	// Home Assistant's announcement, or a follow-up.
	if micTaken() {
		slog.Info("turn not started: the microphones are taken", "by", heldBy(), "follow_up", n.followUp)
		return false
	}

	// A run Home Assistant's engine heard the word in is its own, whatever the brain.
	c.be = c.backendFor(slot)
	if n.continued {
		c.be = c.ha
	}
	if _, live := c.be.(*liveBackend); live {
		switch {
		case n.asked || n.remote || n.followUp:
			// Only somebody in the room opens an add-on's turn, with the wake word or a button. Home
			// Assistant's question is its own to have answered, and what follows it.
			c.be = c.usualBackend()
		case ring.IsSounding():
			// The wake word quieted the ring, and that is all it does here: a ring ends a live turn.
			slog.Info("no live turn over a ring", "slot", slot+1)
			return false
		}
	}
	// A realtime follow-up that idle kept the session open for, on a slot no longer answered by realtime (a
	// config reload between the reply and the follow-up): nothing reuses that session now, so stop it rather
	// than leave it open and billing until its cap (#487).
	if n.rtResume {
		if _, ok := c.be.(*rtBackend); !ok && c.realtime != nil {
			_ = c.realtime.Stop()
		}
	}
	if !c.be.Ready() {
		slog.Warn("no voice pipeline ready, ignoring wake", "slot", slot+1, "backend", c.be.Name())
		if n.chimed.IsZero() {
			soundWake(slot, n.followUp)
		}
		why := FailedNoAssistant
		if _, home := c.be.(ha); home {
			why = FailedNotReady
		}
		c.refuses(n, why)
		c.trouble()
		return false
	}

	// Which pipeline runs is resolved from the phrase, so a slot with no wake word in it cannot be
	// reached: an empty phrase means the first pipeline. That is right for slot 0, where no wake word
	// is a legitimate way to open a turn, and wrong for any other, where it would quietly run the
	// wrong assistant instead of saying it could not run the one asked for.
	phrase, ok := c.phraseFor(slot)
	if slot > 0 && !ok {
		slog.Warn("no wake word in that slot, nothing to reach its pipeline with", "slot", slot+1)
		c.refuses(n, FailedNoAssistant)
		c.trouble()
		return false
	}

	c.slot = slot
	c.followUp = n.followUp
	c.woke = n.woke
	c.asked = n.asked
	c.opened = n.at
	if c.opened.IsZero() {
		c.opened = c.now()
	}
	c.lookHere = false
	c.askedLonger, c.longer = nil, n.longer
	c.inLonger.Store(n.longer != nil)
	if !n.followUp {
		c.saidAt = c.now()
	}
	// A silenced ring still counts as sounding (ring.Silence), so a wake word said at one is seen here.
	c.overRing = ring.IsSounding()
	// Asked before the turn's screen comes up and pauses the video, and after it too (a follow-up)
	// that pause still counts as playing (video.Running).
	c.overVideo = videoRunning()
	c.closing, c.closingExact = false, false
	// Counted from the wake word: a turn it opens starts again, a follow-up is one more in a row.
	if n.followUp {
		c.followUps++
	} else {
		c.followUps = 0
	}

	// Before the chime, and before Home Assistant is told anything. Ducking is what the room hears
	// first, and it has a second of queued music to get through, so every step it waits behind is a
	// step of full-volume music over somebody who has already started talking.
	//
	// The chime is never ducked, whether it plays right after this, waits for Home Assistant's
	// Voice Support (#954), or played at the word (#727): it is mixed into the speaker's own queue,
	// and ducking rewrites only the track's (speaker.Bed), so it sounds at its own level rather than
	// being faded along with the track underneath it.
	c.hold(true)

	// A follow-up is not a wake, so it does not report a phrase nobody spoke.
	if !n.followUp {
		c.log.Woke(phrase)
	}
	c.turn = c.log.Begin(slot+1, phrase, n.trigger())
	switch {
	case n.woke && n.candidate:
		c.turn.Scored(n.peak)
		Confirmed.Emit(Confirmation{Slot: slot, Peak: n.peak})
	case n.woke && !n.ranOn && (!n.continued || n.confirmed):
		c.wakeOpened(slot, n.at)
	}
	// Only a wake's: a follow-up or a button never had one measured, and one it carried over would be
	// another turn's.
	if n.woke && !n.followUp && n.clarity.measured {
		c.turn.Clarified(n.clarity.dB)
	}
	be := c.be
	lb, isLive := be.(*liveBackend)
	if isLive {
		recording.Get().Opens("", slot) // nothing of a live turn is kept
	} else {
		recording.Get().Opens(c.turn.ID(), slot)
	}
	// Set for every turn, not only one that waits: a turn on another backend, or one continued on Home
	// Assistant's own run, has no RUN_START coming to clear it, and a lateRun left over from a turn that
	// never got its own (refused as a duplicate, canceled first) would drop everything it is sent.
	_, onHA := be.(ha)
	c.lateRun = onHA && !n.continued && c.runTail
	var preAudio *preOpenedAudio
	var wakeSamples int
	var cr wakeCrossing
	if n.woke && !n.followUp {
		cr, _ = c.crossingEntryFor(slot, c.opened, n.wakeToken)
		if cr.addon && cr.probability > 0 {
			c.turn.Scored(float64(cr.probability))
		}
	}
	// A follow-up chimes like the wake word that started the conversation, unless the slot has been
	// told a follow-up should be silent: the microphone is open again with nothing said to say so.
	//
	// A wake word that chimed as it was heard, while the devices decided which of them answers, has
	// had its sound (#727): a second would be heard as a second turn, and would land on the request.
	//
	// Decide before the wake-audio block whether this turn will hold its wake sound for Home
	// Assistant's Voice Support (#954). Unchecked turns chime immediately here, before any tail
	// wait, history subscription, or start send. Checked turns wait for StartWake to succeed; if
	// they fall back to a plain start (clamped duration or ring below wakeAudioMin), they chime
	// immediately at the fallback instead.
	wantWake := !n.continued && onHA && c.wantsWakeAudio(n, phrase, slot)
	mayHold := wantWake && !cr.addon && !c.isAddonSlot(slot)
	if n.chimed.IsZero() && !mayHold && (n.longer == nil || !n.longer.again) {
		soundWake(slot, n.followUp)
	}
	begin := func() error { return nil }
	if !n.continued {
		asked := phrase
		if slot == 0 && (n.afterWatch || n.unspoken()) {
			asked = ""
		}
		if rt, ok := be.(*rtBackend); ok {
			if n.rtResume {
				// Reuse the session kept open from the last turn (#487): its context, tools and lockout carry
				// over, and the day's minutes go on counting from when it opened. The generation is captured
				// now, as the start path does, so a Stop before the queued resume runs makes it a no-op
				// rather than dialing a session with no turn behind it.
				gen := rt.generation()
				if n.longer != nil {
					// Once somebody speaks, not now: the provider is told of no turn until there is one.
					begin = func() error { return rt.resume(gen) }
				} else {
					c.send("resume", func() error { return rt.resume(gen) })
				}
			} else {
				// Stopped at once, not through the queue: a start still queued when the turn ends is refused.
				gen := rt.generation()
				c.send("start", func() error { return rt.startFrom(gen, phrase) })
			}
		} else if h, ok := be.(ha); ok && wantWake {
			conn, want := c.wakeAudioSub()
			wakeAt := c.opened
			if cr.addon && !cr.at.IsZero() {
				wakeAt = cr.at
			}
			now := c.now()
			after := max(now.Sub(wakeAt), 0)
			// A sound played at the word, heard as it is with no echo canceller, would be in the word's
			// tail: the wake audio then ends at the detection, as it did before the tail. For an add-on
			// wake word, the tail wait is opt-in (wake.register.tail, default false) because an add-on
			// reports the exact sample where its wake word ended.
			tail := wakeAudioTail
			if cr.addon && !cr.tail {
				tail = 0
			}
			if !n.chimed.IsZero() && holdsForTone(slot, n.followUp) {
				tail = 0
			}
			if want && after < tail && c.wakeAudioDuration(wakeAt, after) > 0 {
				// The end of the word is still being heard: at most wakeAudioTail, once, before the start.
				// Not for a start that sends no wake audio anyway.
				waitWakeTail(tail - after)
				now = c.now()
				after = max(now.Sub(wakeAt), 0)
			}
			if wakeDur := c.wakeAudioDuration(wakeAt, after); want && wakeDur > 0 {
				// Take the history and subscribe to live frames before queueing the start request, so
				// wake_word_audio_bytes matches the exact samples in pre even when the ring is only
				// partially filled. If the ring holds less than wakeAudioMin before detection (for
				// instance right after start-up), drop the subscription and fall back to a plain start.
				var (
					frames       <-chan []int16
					pre          []int16
					unlisten     func()
					got          int
					afterSamples int
				)
				if cr.addon {
					beforeSamples := uint64(samplesIn(wakeDur.Truncate(time.Millisecond)))
					var fromSample uint64
					if cr.endSample > beforeSamples {
						fromSample = cr.endSample - beforeSamples
					}
					var startSample, endSample uint64
					frames, pre, startSample, endSample, unlisten = c.listenWakeSample("turn", fromSample,
						cr.endSample+uint64(samplesIn(tail)))
					switch {
					case cr.endSample <= startSample:
						got = 0
					case cr.endSample >= endSample:
						got = len(pre)
					default:
						got = int(cr.endSample - startSample)
					}
					afterSamples = len(pre) - got
				} else {
					reqDur := wakeDur.Truncate(time.Millisecond) + after.Truncate(time.Millisecond)
					frames, pre, unlisten = c.listenWake("turn", reqDur, max(after.Truncate(time.Millisecond)-tail, 0))
					afterSamples = int(after/time.Millisecond) * mic.Rate / 1000
					got = max(len(pre)-afterSamples, 0)
				}
				if got >= samplesIn(wakeAudioMin) {
					// The word's tail, heard after the detection, is the wake word's too (wakeAudioTail).
					wakeSamples = got + min(samplesIn(tail), afterSamples)
					audioCtx, cancelAudio := context.WithCancel(context.Background())
					audioDone := make(chan struct{})
					lv := c.assistLeveler(be)
					preAudio = &preOpenedAudio{
						frames:      frames,
						pre:         pre,
						unlisten:    unlisten,
						wakeSamples: wakeSamples,
						lv:          lv,
						at:          now,
						ctx:         audioCtx,
						cancel:      cancelAudio,
						done:        audioDone,
					}
					bytes := uint32(wakeSamples * 2)
					var bytes2 uint32
					if lv != nil {
						bytes2 = bytes
					}
					w := wakeStart{
						conn:        conn,
						phrase:      asked,
						id:          c.wordID(slot),
						audioBytes:  bytes,
						audioBytes2: bytes2,
						probability: cr.probability,
						cutoff:      cr.cutoff,
					}
					id := c.turn.ID()
					c.send("start", func() error {
						err := h.StartWake(w)
						if errors.Is(err, errWakeAudioChanged) {
							// Stop and wait for this turn's audio pump before emptying c.out so no
							// further history pieces or live frames can be queued onto a connection
							// that did not ask for wake word audio.
							slog.Info("ending turn quietly: wake word audio subscription changed before start")
							cancelAudio()
							<-audioDone
							c.clearOut()
							c.post(event{kind: evWakeDropped, text: id, msg: "wake audio subscription changed", unsent: true})
							return nil
						}
						return err
					})
				} else {
					unlisten()
					if mayHold && n.chimed.IsZero() {
						soundWake(slot, n.followUp)
					}
					c.send("start", func() error { return be.Start(asked) })
				}
			} else {
				if mayHold && n.chimed.IsZero() {
					soundWake(slot, n.followUp)
				}
				c.send("start", func() error { return be.Start(asked) })
			}
		} else {
			c.send("start", func() error { return be.Start(asked) })
		}
	}
	if preAudio == nil && cr.addon && !n.continued {
		// Plain start for an add-on wake word (wake word audio off, direct/realtime backend, or
		// clamped below wakeAudioMin): slice history starting cleanly at the reported end sample so
		// speech said during arbitration is kept without leaking the wake word into speech-to-text.
		// If endSample was already evicted from the ring (clamped forward to startSample), drop pre
		// and start from live audio so pre-wake room audio is never sent to speech-to-text.
		frames, pre, startSample, _, unlisten := c.listenSample("turn", cr.endSample)
		if cr.endSample < startSample {
			pre = nil
		}
		preAudio = &preOpenedAudio{
			frames:   frames,
			pre:      pre,
			unlisten: unlisten,
			lv:       c.assistLeveler(be),
			at:       c.now(),
		}
	}
	if !c.stopsAtOnce() {
		c.runOpen = true
	}

	c.shown = State{}
	if n.longer != nil {
		c.shown.Longer, c.shown.Until = n.longer.addon, n.longer.until
	}
	c.enter(phaseListening)
	c.turn.Listening()
	c.reply = reply{}

	// When Home Assistant's Voice Support is checking this local wake word (wakeSamples > 0 on a
	// built-in model), hold the sound until the run moves on to speech-to-text (evSTTStart) or
	// wakeChimeFallback elapses, so a turned-down wake stays silent (#954). Unchecked turns and
	// plain-start fallbacks have already chimed above.
	if mayHold && n.chimed.IsZero() && wakeSamples > 0 && preAudio != nil && wakeword.Tones(slot, n.followUp) {
		preAudio.chimePlayed = c.holdWakeChime(slot)
	}

	if effect := wakeword.Effect(slot); effect != "" {
		c.claim.Play(led.LookFor(effect, c.phase.String()), c.ring.Base())
	}

	c.arm(c.listenFor(n))
	if n.longer != nil {
		var hold time.Duration
		if !n.replyEnd.IsZero() {
			hold = followUpHold(max(c.now().Sub(n.replyEnd), 0), c.speakerLatency(), c.speakerSinking())
		}
		if wakeword.Tones(slot, n.followUp) && !n.longer.again {
			hold = max(hold, toneEnds(slot, n.followUp))
		}
		c.startLonger(slot, hold, begin)
		slog.Info("turn started", "slot", slot+1, "phrase", phrase, "follow_up", true, "longer_for", n.longer.addon)
		return true
	}
	var history, afterAsk, replyHold time.Duration
	ended := cr.ended
	if n.confirmed {
		ended = n.wordEnded // not the crossing's, which can be the word said again since (#1444)
	}
	if preAudio == nil {
		// A wake word's turn opens a moment after the word was heard (the mute check, the ducking, the
		// sound queued): the history covers that too.
		var heard time.Duration
		if n.woke && !n.at.IsZero() {
			heard = max(c.now().Sub(n.at), 0)
		}
		if n.candidate {
			before := mic.ConfirmHistory
			if since := c.quietSince(); !since.IsZero() {
				before = min(before, max(n.at.Sub(since), 0))
			}
			if !c.busyAt.IsZero() {
				before = min(before, max(n.at.Sub(c.busyAt), 0))
			}
			history = min(heard+before, mic.Held)
			afterAsk = heard
		} else if n.ranOn {
			// The end of the word can be in it, and is not the speaker starting on the request (afterAsk).
			history = min(max(heard+n.reach, 0), mic.Held, c.clearOfReply())
			afterAsk = max(heard, time.Millisecond)
		} else if !n.replyEnd.IsZero() {
			sinceEnd := max(c.now().Sub(n.replyEnd), 0)
			out := c.speakerLatency()
			sinking := c.speakerSinking()
			history = followUpHistory(slot, n.followUp, sinceEnd, out, sinking)
			replyHold = followUpHold(sinceEnd, out, sinking)
		} else {
			history = historyFor(slot, n.followUp, n.confirmed, n.waited, heard)
			// A wake Home Assistant confirmed starts there with a wake sound too, where that sends a history
			// (holdsForTone): the request is said while it is asked, before any sound (#1444).
			if !ended.IsZero() && (n.confirmed || !wakeword.Tones(slot, n.followUp) || prerollWithSound()) {
				atEnd := endHistory(c.now().Sub(ended))
				if n.confirmed {
					// Never later than the fixed reach: on a Show 8 the engine put the end of a word with the
					// request run straight on after the request's first sound (#1444).
					atEnd = max(atEnd, history)
				}
				history = atEnd
			}
			if n.overTurn && !n.confirmed && !holdsForTone(slot, n.followUp) {
				var sinceEnd time.Duration
				if !ended.IsZero() {
					sinceEnd = max(c.now().Sub(ended), 0)
				}
				history = max(history, min(overTurnHistory(slot, n.followUp, heard, sinceEnd), c.clearOfReply()))
			}
		}
		if !n.chimed.IsZero() {
			history = sinceChime(history, max(c.now().Sub(n.chimed), 0))
		}
	}
	if isLive && !n.woke {
		history = min(history, n.waited) // a press: what was said before it is not the add-on's to hear
	}
	if isLive {
		if err := c.startLive(lb, slot, history, n.chimed, preAudio); err != nil {
			slog.Warn("the add-on's live turn could not open", "slot", slot+1, "addon", lb.addon, "err", err)
			c.fails(FailedNoAssistant)
			c.turn.Fails("talk")
			c.idle("failed", activity.Failed)
			c.trouble()
			return false
		}
	} else {
		// Only where the history starts at the word's end, or before: what was waited for a sound or asked of
		// Home Assistant has a start of its own.
		var wordEnd time.Duration
		if preAudio == nil && n.woke && !n.confirmed && !n.continued && !n.ranOn && !ended.IsZero() && !wakeword.Tones(slot, n.followUp) {
			wordEnd = endHistory(c.now().Sub(ended)) - wordEndMargin
		}
		c.startAudio(slot, n.followUp, hadAudio(n), history, wordEnd, afterAsk, replyHold, n.chimed, preAudio)
	}
	// The phrase is logged for a follow-up too, because it is what chose the pipeline — not because
	// anyone said it.
	switch {
	case wakeSamples > 0:
		slog.Info("turn started", "slot", slot+1, "phrase", phrase, "follow_up", n.followUp, "on_ha", n.continued,
			"chimed_early", !n.chimed.IsZero(), "wake_ms", wakeSamples*1000/mic.Rate)
	case n.overTurn:
		slog.Info("turn started", "slot", slot+1, "phrase", phrase, "follow_up", n.followUp, "on_ha", n.continued,
			"chimed_early", !n.chimed.IsZero(), "wake_audio", false, "reason", "said over a turn")
	default:
		slog.Info("turn started", "slot", slot+1, "phrase", phrase, "follow_up", n.followUp, "on_ha", n.continued,
			"chimed_early", !n.chimed.IsZero(), "history_ms", history.Milliseconds(), "word_end_known", !ended.IsZero())
	}
	return true
}

// unspoken is a turn nobody said a wake word for: a tap, a button, or Home Assistant asking. Home Assistant
// refuses a phrase it was sent within the last 2 s, by this device or another, as a second device hearing
// the same word, so a tap soon after any turn ended as answered elsewhere (#1242). The first slot's turn
// reports no phrase instead, which runs the first pipeline. A hold for the second assistant still has to
// report its phrase, the only way to reach that pipeline, and a follow-up reports the one that chose the
// assistant it goes on with.
func (n nextTurn) unspoken() bool { return !n.woke && !n.followUp }

// trigger is what opened the turn, for the event it ends with. A run Home Assistant's engine heard the
// word in is a wake word as much as one the device heard.
func (n nextTurn) trigger() activity.Trigger {
	switch {
	case n.followUp:
		return activity.FollowUp
	case n.woke:
		return activity.WakeWord
	case n.asked:
		return activity.HomeAssistant
	}
	return activity.Button
}

// listenFor is how long a turn may listen. A follow-up gets its own, shorter, window when the slot
// sets one: it was not asked for, so silence is a likely answer and holding the microphone open
// through the full limit is what the wake word is there to avoid.
func (c *conversation) listenFor(n nextTurn) time.Duration {
	if n.longer != nil {
		return max(n.longer.until.Sub(c.now()), longerLeast)
	}
	if n.followUp {
		if d := wakeword.FollowUp(n.slot); d > 0 {
			return d
		}
	}
	return wakeword.MaxListen(n.slot)
}

// endpointSettings is endpoint.Default with the pause set on the device (End of speech pause): a
// window is a tenth of a second, as the setting is.
func endpointSettings() endpoint.Settings {
	s := endpoint.Default
	s.Quiet = config.Get().Microphone.EndPauseTenths()
	return s
}

// followsReply is whether slot listens again once the reply has been heard: after every reply while the
// slot's follow-ups allow it, unless a turn is already owed or the answer put a page on the screen.
//
// A closing phrase ("thank you", "that's all") ends it, even a question Home Assistant asked: "never
// mind" is the answer to that too (#510). With a filler before it or a word after it (#532) it may
// have been an answer ("yes, thank you"), so a question asked back is still listened for.
func (c *conversation) followsReply(slot int) bool {
	asked := c.pending != nil && c.pending.followUp
	if c.closing && (c.closingExact || !asked) {
		if asked {
			c.pending = nil
		}
		slog.Info("heard a closing phrase; not listening again", "slot", slot+1)
		return false
	}
	limit := wakeword.FollowUps(slot)
	follow := c.pending == nil && !c.lookHere && wakeword.FollowUp(slot) > 0 && (limit == 0 || c.followUps < limit)
	if follow {
		slog.Info("listening again after the reply", "slot", slot+1, "for", wakeword.FollowUp(slot))
	}
	return follow
}

// deviceEnds is whether the device hearing the speaker stop ends a turn on be: always where nobody else
// would (the direct pipeline, and realtime voice, which is told when the speaker has finished), follow-ups
// too, or a follow-up would run to its limit and be dropped as nothing said; for Home Assistant, only
// after a wake word and with End of speech on the device on.
func deviceEnds(be backend, followUp bool) bool {
	switch be.(type) {
	case *direct, *rtBackend:
		return true
	}
	return !followUp && !config.Get().Microphone.PipelineEnds
}

// think stops sending audio. The same animation turned around says the device has stopped listening
// and is waiting on an answer, which is a different thing to be doing and looks like one.
func (c *conversation) think() {
	c.clearHeldChime()
	c.stopStreaming(true)
	c.enter(phaseThinking)
	c.arm(wakeword.MaxThink(c.slot))
	if !config.Quiet() {
		speaker.Sound().Chime(speaker.ListenEndSound())
	}

	c.showPhase(wakeword.ThinkingEffect(c.slot))
}

// streamsReply is whether this turn's reply plays from the copy Home Assistant streams over the API
// rather than from its url: only on a connection offered the speaker (streamedReplies), for a reply
// played here, and for a slot set to Streamed or on a device whose fetch of a reply failed
// (urlUnreachable), where the url would fail again.
func (c *conversation) streamsReply() bool {
	return streamedReplies() && replyPlayer() == "" &&
		(wakeword.Delivery(c.slot) == config.DeliveryStream || urlUnreachable.Load())
}

// speak moves to playing the reply. url is empty when it is arriving over the API instead.
//
// Either way it becomes one claim on the speaker, so silencing it stops the whole errand: a fetch
// still downloading is abandoned rather than arriving to play into a canceled turn, and a stream
// still receiving stops taking chunks.
func (c *conversation) speak(url string) { c.speakReply(url, false, false) }

// speakReply is speak, for a reply fetched from url as it arrives through the slot's Reply buffer, the
// cushion a streamed one plays through, when early. offered is a reply fetched while Home Assistant is
// still writing it (Early, from the offer), whose failure says nothing about the url.
func (c *conversation) speakReply(url string, early, offered bool) {
	c.clearHeldChime()
	c.stopStreaming(true)
	c.enter(phaseReplying)
	c.replies++
	id := c.replies
	// A reply taken over by its url (a streamed one, or one fetched early) keeps when its audio began:
	// the turn has had audio, and is told as ended whether or not the url's own audio came (Replying).
	c.reply = reply{url: url, id: id, early: early, began: c.reply.began}
	playing := func() { c.post(event{kind: evPlaying, reply: id}) }
	audible := func() { c.post(event{kind: evReplyAudio, reply: id}) }
	playingAndAudible := func() {
		playing()
		audible()
	}

	c.showPhase(wakeword.ReplyingEffect(c.slot))
	c.player.Sounding(true)

	// The deadline is left as it was. Text arriving is not the pipeline delivering: it still owes the
	// audio, and the limit it was given when the device stopped listening goes on running until some
	// of that audio turns up.
	var playedHere bool
	var tail time.Duration
	errand := func(ctx context.Context, p *speaker.Player) error {
		if c.playElsewhere(ctx, id, url, playingAndAudible, false) {
			return nil
		}
		playedHere = true
		err := c.play(ctx, url, playingAndAudible, phone.RepliesIntoCall())
		if err == nil {
			queued := time.Duration(p.Queued()) * time.Second / speaker.Rate
			tail = min(queued, time.Duration(media.Tail)*time.Millisecond)
		}
		return err
	}
	// Neither stream.fetch (media.FetchVoice + SpeechStream.Finish) nor stream.play
	// (SpeechStream.Finish) appends media.Tail — only media.PlaySpeech on the whole-file path above
	// does — so tail stays 0 on both the early and API-streamed paths.
	switch {
	case early:
		s := newStream(c.speaker.Splices(), c.speaker.Underruns(), wakeword.Buffer(c.slot))
		s.speech.Started = audible
		c.reply.stream = s
		errand = func(ctx context.Context, p *speaker.Player) error {
			if c.playElsewhere(ctx, id, url, playingAndAudible, true) {
				return nil
			}
			playedHere = true
			return s.fetch(ctx, p, url, playing)
		}
	case url == "":
		s := newStream(c.speaker.Splices(), c.speaker.Underruns(), wakeword.Buffer(c.slot))
		s.speech.Started = audible
		c.reply.stream = s
		errand = func(ctx context.Context, p *speaker.Player) error {
			playedHere = true
			return s.play(ctx, p, playing)
		}
	}

	// A call up meanwhile sends the reply, not the room, until it and its echo are over (phone's uplink).
	replied := phone.Get().ReplyStarted()
	c.replyingID.Store(id)
	held := c.sound.ClaimSpeech("reply", errand)
	// The slot is read here, on the loop: by the time the reply is over, the loop may be on another
	// turn, and the slot is not the reply goroutine's to read.
	slot := c.slot
	safe.Go("reply", func() {
		<-held.Done()
		time.AfterFunc(speaker.HardwareTail, replied)

		// A reply that was stopped - canceled, interrupted by a wake word, or cut off by another sound -
		// fails its fetch with the context canceled, which says nothing about the url. Taken as a
		// failure, it moved the wake word to streamed replies for good. Canceling and a wake word end
		// the turn themselves; another sound taking the speaker does not, so the loop is told.
		if held.Stopped() {
			if held.Preempted() {
				c.post(event{kind: evCutOff, reply: id})
			}
			return
		}
		if err := held.Err(); err != nil {
			slog.Error("playing the reply failed", "url", media.Shown(url), "err", media.ShownErr(err, url))
			// A url that cannot be fetched would be silence every turn; the streamed copy arrives
			// over the connection the device already has (replyURLFailed). Not for a fetch from the
			// early offer: it starts before the agent has written anything, so a slow agent or a dropped
			// connection fails it once, which says nothing about the next turn.
			if url != "" && !offered {
				replyURLFailed(slot)
			}
		}
		quiet := held.Quiet()
		var replyEnd time.Time
		if playedHere && held.Err() == nil && !quiet.IsZero() {
			replyEnd = quiet.Add(-tail)
		}
		c.post(event{kind: evPlayed, at: quiet, replyEnd: replyEnd})
	})
}

// idle puts everything back. why is only for the log.
// idle closes whatever is open. The ending is passed rather than read back out of why, so a new way
// for a turn to end cannot quietly report itself as one of the old ones.
func (c *conversation) idle(why string, how activity.Ending) {
	was := c.phase
	replyID := c.reply.id
	c.endLive(how) // before anything else: the add-on hears nothing from here on
	c.replyOver()
	c.clearHeldChime()
	c.stopStreaming(false)
	c.disarm()
	c.closing, c.closingExact = false, false
	// What comes now is past any turn: nothing is waiting on its own run's start.
	c.lateRun, c.endless = false, ""

	if was != phaseIdle {
		if rt, ok := c.be.(*rtBackend); ok {
			if c.pending != nil && c.pending.rtResume {
				// Kept open for the follow-up (#487): the session goes on with the conversation in it,
				// billed from when it opened, until the follow-up turn reuses it, or nothing is said and it
				// is stopped then (start stops it where the follow-up cannot open).
			} else {
				// Stopped here and now, never dropped with a full queue: a session left open goes on, and is
				// billed, until its limit.
				_ = rt.Stop()
			}
		} else {
			c.send("stop", c.be.Stop)
			// Home Assistant's chat_session follow-up waits on VoiceAssistantAnnounceFinished before opening
			// its next question (#830): tell it whether the reply finished speaking, unless a Home Assistant
			// announcement preempted the reply and owns AnnounceFinished itself.
			if h, ok := c.be.(ha); ok && was == phaseReplying &&
				c.announcing.Load() == 0 && (replyID == 0 || c.preemptedReply.Load() != replyID) {
				done := why == "spoken"
				c.send("reply finished", func() error { return h.ReplyFinished(done) })
			}
		}
		c.stoppedAt = c.now()
		if was == phaseReplying {
			c.quietAt = c.now()
		}
	}

	kept := recording.Get()
	kept.Closes()
	c.turn.Records(kept.Seconds(c.turn.ID()))
	c.turn.Ends(how)
	c.turn = nil

	if was == phaseThinking || was == phaseReplying {
		c.runTail = true
	}
	c.enter(phaseIdle)
	if why != "interrupted" { // the next turn takes the ring at once (showWaiting)
		c.leds.ReactorDown(c.claim.Showing().Effect, c.ring.Base())
	}
	c.claim.Clear()
	c.player.Sounding(false)
	// Every way out of replying comes through here, so a reply that had audio is told as ended
	// whichever way that was.
	if !c.reply.began.IsZero() {
		Replying.Emit(Reply{Began: c.reply.began, Ended: c.now(), Why: why, Elsewhere: c.reply.id != 0 && c.elsewhere.Load() == c.reply.id})
	}
	c.reply = reply{}
	c.hold(c.pending != nil)

	if was != phaseIdle {
		slog.Info("turn ended", "was", was, "slot", c.slot+1, "why", why)
	}
}

// askEffect has the loop show name for the step the turn is in (Voice.ShowEffect). Only the latest
// name asked for is kept, and only one event is posted until the loop has taken it.
func (c *conversation) askEffect(name string) {
	c.effect.Store(&name)
	if c.effectPosted.Swap(true) {
		return
	}
	select {
	case c.events <- event{kind: evEffect}:
	default:
		c.effectPosted.Store(false)
		slog.Warn("conversation event dropped", "kind", evEffect, "phase", c.Phase())
	}
}

// showEffect puts name on the ring for the step the turn is in (Voice.ShowEffect): Default, or no
// name, draws the step as entering it did, and None clears it. A turn that has ended shows nothing.
func (c *conversation) showEffect(name string) {
	switch {
	case c.phase == phaseIdle:
	case name == "", name == component.EffectDefault:
		c.restyle()
	case name == component.EffectNone:
		c.claim.Clear()
	default:
		c.claim.Play(led.LookFor(name, c.phase.String()), c.ring.Base())
	}
}

// restyle draws the turn's phase again, as entering it did.
func (c *conversation) restyle() {
	switch c.phase {
	case phaseListening:
		if effect := wakeword.Effect(c.slot); effect != "" {
			c.claim.Play(led.LookFor(effect, c.phase.String()), c.ring.Base())
		} else {
			c.claim.Clear()
		}
	case phaseThinking:
		c.showPhase(wakeword.ThinkingEffect(c.slot))
	case phaseReplying:
		c.showPhase(wakeword.ReplyingEffect(c.slot))
	}
}

// showPhase runs a phase's override, or the wake word's own animation reversed when there is none.
// None is an answer of its own: the ring stays out of that phase. A wake word with no animation
// leaves the ring clear, which also takes off an effect an automation put up for the step before
// (showEffect).
func (c *conversation) showPhase(override string) {
	switch override {
	case "":
		if effect := wakeword.Effect(c.slot); effect != "" {
			c.claim.PlayReversed(led.LookFor(effect, c.phase.String()), c.ring.Base())
		} else {
			c.claim.Clear()
		}
	case component.EffectNone:
		c.claim.Clear()
	default:
		c.claim.Play(led.LookFor(override, c.phase.String()), c.ring.Base())
	}
}

func (c *conversation) enter(p phase) {
	if p == phaseThinking && c.phase != p {
		c.thinkingAt.Store(c.now().UnixNano())
	}
	c.phase = p
	c.adapt()
	c.visible.Store(int32(p))
	if p != phaseIdle {
		c.questionID = 0
	}
	if p != phaseReplying {
		c.shown.Audio = false
	}
	c.shown.Phase = p.String()
	Changed.Emit(c.shown)
	// Said once, with the idle that ends the request: the state is told again for other reasons (a
	// sound canceled with no turn open), and that is not the request failing again.
	c.shown.Failed = ""
}

// fails notes why the open turn is about to end with nothing, for the idle that ends it to say. With
// no turn open there is no request to have failed: an error that arrives late is only logged.
func (c *conversation) fails(why string) {
	if c.phase != phaseIdle {
		c.shown.Failed = why
	}
}

// refuses says a turn somebody asked for could not open at all. Not one nobody asked for: a follow-up
// that cannot open leaves the answer before it on the screen.
func (c *conversation) refuses(n nextTurn, why string) {
	if n.followUp {
		return
	}
	c.questionID = 0
	c.shown = State{Phase: phaseIdle.String(), Failed: why}
	Changed.Emit(c.shown)
	c.shown.Failed = ""
}

// startPending opens the turn that was held back, if there is one.
func (c *conversation) startPending() {
	next := c.pending
	waiting := c.waitingLook
	c.waitingLook = false // kept over clearPending: the turn opening goes on from it
	c.clearPending()

	if next != nil && c.start(*next) {
		return
	}
	switch {
	case c.pending != nil:
		c.waitingLook = waiting // held back once more
	case waiting:
		c.claim.Clear()
	}
	if next != nil && c.pending == nil {
		// The turn put off could not open after all (muted by now, no pipeline): an announced question
		// waiting for it goes, as it does when a turn cannot open at once.
		c.dropQuestion()
	}
}

// showWaiting has the ring show slot's turn as listening while it is held back for the run it cut off to
// close. What is said meanwhile is kept and goes with the turn, so a ring gone dark for that long said the
// device had stopped listening when it had not (#1462).
func (c *conversation) showWaiting(slot int) {
	if effect := wakeword.Effect(slot); effect != "" {
		c.waitingLook = true
		c.claim.Play(led.LookFor(effect, phaseListening.String()), c.ring.Base())
	}
}

func (c *conversation) clearPending() {
	c.pending = nil
	c.draining = false
	if c.grace != nil {
		c.grace.Stop()
		c.grace = nil
	}
	if c.waitingLook {
		c.waitingLook = false
		if c.phase == phaseIdle {
			c.claim.Clear()
		}
	}

	// A turn that is not going to open cannot be what a track is waiting for.
	if c.phase == phaseIdle {
		c.hold(false)
	}
}

// adapt has the echo canceller learn except while a turn listens. Ducked music keeps playing under
// the whole turn, so while somebody is asking, the canceller has a live reference under their voice,
// which is the one thing an adaptive filter must not learn from: it stops learning then and goes on
// canceling with what it knows. It learned the whole turn through before, the reply included, and a
// device that had not played music since it started had learned nothing: its reply went out with no
// echo removed at all ("echo cancellation idle best_db=0"), and a "stop" said over it had the device's
// whole voice to be heard through (#901). The reply is the device talking, so it learns then, and a
// "stop" over it is a moment of an answer otherwise all echo.
//
// The wake sound itself is the exception, for a canceller that doesn't know the room yet (soundWake).
func (c *conversation) adapt() { setAdapting(!(c.holding && c.phase == phaseListening)) }

// setAdapting is the canceller's switch; a test stands in to watch it.
var setAdapting = func(on bool) { mic.Get().SetAdapting(on) }

// hold takes the speaker away from a track for as long as a turn needs it, and is what gives it
// back. A turn is several sounds with listening in between, so it holds it across all of them
// rather than one claim at a time.
func (c *conversation) hold(on bool) {
	if on == c.holding {
		return
	}
	c.holding = on

	c.adapt()

	// Every background, not just the track: a room playing along with the rest of the house is also
	// something a reply has to be heard over, and it is not the media player's to quieten.
	speaker.Sound().Backgrounds().Duck("turn", on)
}

// arm gives the current phase a limit; disarm removes it. Each phase sets its own, so a slow model
// does not eat the time the microphone was meant to have and a live microphone is not bounded by how
// long an answer may take.
func (c *conversation) arm(d time.Duration) {
	c.disarm()
	c.deadline = time.NewTimer(d)
}

func (c *conversation) disarm() {
	if c.deadline != nil {
		c.deadline.Stop()
		c.deadline = nil
	}
}

// holdWakeChime holds a local wake's sound until Home Assistant moves the run on to speech-to-text
// (evSTTStart) or wakeChimeFallback elapses (#954). The returned channel closes once the held sound
// has played (or been skipped because quiet hours began), so the audio pump times tone hold and
// end-of-speech from the sound rather than from when the turn opened.
func (c *conversation) holdWakeChime(slot int) <-chan struct{} {
	c.clearHeldChime()
	ch := make(chan struct{})
	c.chimeHeld = true
	c.chimeNotify = ch
	c.chimeTimer = time.NewTimer(wakeChimeFallback)
	slog.Info("wake sound held for home assistant check", "slot", slot+1)
	return ch
}

// playHeldChime plays a wake sound held for Voice Support once, logging why it played ("accepted"
// or "fallback"), and notifies the audio pump. Safe to call after the turn has left listening or
// after the sound has already played.
func (c *conversation) playHeldChime(why string) {
	if !c.chimeHeld || c.phase != phaseListening {
		return
	}
	notify := c.chimeNotify
	c.clearHeldChime()
	if wakeword.Tones(c.slot, c.followUp) {
		slog.Info("wake sound played", "slot", c.slot+1, "why", why)
		soundWake(c.slot, c.followUp)
	}
	if notify != nil {
		close(notify)
	}
}

// clearHeldChime disarms any held wake sound timer without playing or closing chimeNotify, so a
// rejected, canceled, or advancing turn never plays a stray sound later.
func (c *conversation) clearHeldChime() {
	if c.chimeTimer != nil {
		c.chimeTimer.Stop()
		c.chimeTimer = nil
	}
	c.chimeHeld = false
	c.chimeNotify = nil
}

// trouble says a request could not be served. It takes its own claim at a priority above the turn,
// so ending the turn that failed cannot take the indication away with it.
func (c *conversation) trouble() {
	c.quietAt = c.now()
	feedback.Failure()
}

// quietSince is the latest time this device finished (or was still playing) a reply, an announcement,
// or a failure tone, zero if none has sounded yet (#832).
func (c *conversation) quietSince() time.Time {
	if c.announcing.Load() > 0 || c.sound != nil && c.sound.Busy() {
		return c.now()
	}
	t := c.quietAt
	if ns := c.soundEnded.Load(); ns != 0 {
		t = later(t, time.Unix(0, ns))
	}
	return t
}

// replyOver notes that the reply holding the speaker, if there is one, is over. The end is stored
// before replyingID is cleared, so a reader off the loop (spokeSince) that no longer finds the reply
// speaking always finds its end, and never an older one.
func (c *conversation) replyOver() {
	if c.replyingID.Load() != 0 {
		c.replyEnded.Store(c.now().UnixNano())
	}
	c.replyingID.Store(0)
}

// spokeSince is when the room was last clear of this device's own speech, for a caller off the loop
// that wants to know whether the device has just asked something, and to take the microphones'
// history from there (a recorded announcement after a question, #970): now while it is speaking,
// afterwards when the room was clear of it (roomClearAt, a little after the speech ended, which can
// still be ahead of now), and zero if it has not spoken.
//
// Only speech counts, and speech is the two things the conversation itself puts on the speaker: a
// reply, from the moment it claims the speaker (replyingID) until the loop is done with it
// (replyOver), and an announcement from Home Assistant through the voice assistant (announcing,
// which ends at soundEnded). It is deliberately not quietSince, which goes by whatever holds the
// speaker (Driver.Busy) and by quietAt: a call ringing, a Drop In, a timer or alarm, a chime, the
// media player's own announce and the failure tone all hold the speaker or move quietAt, and none
// of them asked anybody anything. The claim's name would not do either: the media player's announce
// claims the speaker as "announce" too.
//
// It keeps nothing between calls, so a caller that gave up while the device was speaking leaves
// nothing behind for the next one, however much later, and it reads only atomics: replyEnded and
// soundEnded are each stored before the count or the id that says "speaking" is cleared, so there is
// no moment at which the speech is neither playing nor ended.
func (c *conversation) spokeSince() time.Time {
	if c.announcing.Load() > 0 || c.replyingID.Load() != 0 {
		return c.now()
	}
	ended := max(c.replyEnded.Load(), c.soundEnded.Load())
	if ended == 0 {
		return time.Time{}
	}
	return roomClearAt(time.Unix(0, ended), c.speakerLatency(), c.speakerSinking())
}

// roomClearAt is the place in the microphones' history from which the room no longer carries speech
// this device finished at ended, as the time whose newest history sample it is. It is the follow-up
// turn's rule (#960, followUpClearLag): the speaker's playback latency, output, with echo
// cancellation on; no less than HardwareTail without it; and followUpSinkLag on top when the sound
// goes to a sink (Bluetooth). The history's newest sample is captureLag behind the room, so that
// comes on top too, and whoever counts back from the history's end to this time lands after the
// speech and not in it.
func roomClearAt(ended time.Time, output time.Duration, sinking bool) time.Time {
	return ended.Add(followUpClearLag(output, sinking) + captureLag)
}

// wordID is the advertised wake word ID in slot, "" when none is set.
func (c *conversation) wordID(slot int) string {
	words := c.activeWords()
	if slot >= 0 && slot < len(words) {
		return words[slot]
	}
	return ""
}

// activeWords is the wake words advertised as listening, by slot: the snapshot set with them, safe to
// read off the conversation's goroutine.
func (c *conversation) activeWords() []string {
	if p := c.words.Load(); p != nil {
		return *p
	}
	return c.vs.ActiveWakeWords
}

// phraseFor is what Home Assistant expects a turn to report for one of its wake word slots: the
// spoken phrase, not the model's id. Which pipeline runs is resolved by comparing that phrase against
// each slot's select, so a turn from slot n has to report slot n's own phrase.
func (c *conversation) phraseFor(slot int) (string, bool) {
	words := c.activeWords()
	if slot < 0 || slot >= len(words) {
		return "", false
	}

	// Look up in AssistantModels so live add-on wake words report their registered phrase too.
	id := words[slot]
	if m, ok := wake.Find(wake.Lib().AssistantModels(), id); ok {
		return m.Phrase, true
	}
	return id, true
}

// pipeline turns what Home Assistant reports into events. It runs on the connection's read loop, so
// it does nothing but translate.
func (c *conversation) pipeline(e esphome.PipelineEvent) {
	switch e.Type {
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_START:
		c.post(event{kind: evSTTStart})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_END:
		c.post(event{kind: evHeard, text: e.Data["text"]})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_VAD_START:
		c.post(event{kind: evSpeaking})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_VAD_END:
		c.post(event{kind: evHeard})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_INTENT_PROGRESS:
		if e.Data["tts_start_streaming"] == "1" {
			slog.Info("early tts streaming offered", "slot", c.slot+1)
			c.post(event{kind: evEarlyReply})
		}

	case api.VoiceAssistantEvent_VOICE_ASSISTANT_INTENT_END:
		if e.Data["continue_conversation"] == "1" {
			c.post(event{kind: evContinue})
		}
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_START:
		c.post(event{kind: evReplyText, text: e.Data["text"]})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_END:
		if url := e.Data["url"]; url != "" {
			c.post(event{kind: evReplyURL, url: url})
		}

	// Home Assistant brackets the streamed audio with these, and calls the reply finished after the
	// end. They are the reliable signals: the per-message end flag is not.
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_STREAM_START:
		c.post(event{kind: evStreamStart})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_STREAM_END:
		c.post(event{kind: evStreamEnd})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_RUN_START:
		c.post(event{kind: evRunStart, url: e.Data["url"]})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_RUN_END:
		c.post(event{kind: evRunEnd})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_WAKE_WORD_START:
		c.post(event{kind: evWakeStart})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_WAKE_WORD_END:
		c.post(event{kind: evWakeEnd})
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_ERROR:
		c.post(event{kind: evError, code: e.Data["code"], msg: e.Data["message"]})
	case eventWakeWordRejected:
		c.post(event{kind: evWakeRejected})
	}
}

// eventWakeWordRejected is ESPHome's VOICE_ASSISTANT_WAKE_WORD_REJECTED (13), which the protocol
// library this is built on predates: Home Assistant sends it when its check of the wake word's audio
// says it was not the word.
const eventWakeWordRejected api.VoiceAssistantEvent = 13

// tts is reply audio streamed over the API, as 16 kHz mono.
func (c *conversation) tts(data []byte, end bool) {
	if len(data) > 0 {
		c.post(event{kind: evStreamAudio, audio: data})
	}
	// The per-message end flag is not depended on: TTS_STREAM_END is what Home Assistant sends when it
	// has finished, and it arrives whether or not this was ever set.
	_ = end
}

// LookHere says the answer being given put something on the screen, so the turn is not followed by
// listening again, which would cover it.
func (c *conversation) LookHere() { c.post(event{kind: evLookHere}) }

// Start asks for a turn on a slot's pipeline. Wake detection and the buttons both use it.
func (c *conversation) Start(slot int) { c.post(event{kind: evStart, slot: slot, at: time.Now()}) }

// Woke opens a turn for the wake word in slot.
func (c *conversation) Woke(slot int) {
	c.post(event{kind: evStart, slot: slot, woke: true, at: time.Now()})
}

// WokeAt is Woke for a wake word heard at at and acted on now.
func (c *conversation) WokeAt(slot int, at time.Time) { c.wokeAt(slot, at, wakeClarity{}, time.Time{}) }

// wokeAt is WokeAt with how clearly Nearest device heard the word, if it measured, and when its wake
// sound played if that was as it was heard (chimed, #727), zero if the turn is to play it.
func (c *conversation) wokeAt(slot int, at time.Time, heard wakeClarity, chimed time.Time) {
	c.postWoke(slot, at, heard, chimed, false)
}

// postWoke posts a wake word start event with its measured clarity, any early chime time, and whether
// the wake was won while a device in the contest had a turn running (#102).
func (c *conversation) postWoke(slot int, at time.Time, heard wakeClarity, chimed time.Time, overTurn bool) {
	c.postWokeToken(slot, at, heard, chimed, overTurn, 0)
}

// postWokeToken is postWoke with an add-on wake crossing token (zero for non-add-on wakes).
func (c *conversation) postWokeToken(slot int, at time.Time, heard wakeClarity, chimed time.Time, overTurn bool, wakeToken uint64) {
	c.post(event{kind: evStart, slot: slot, woke: true, at: at, waited: max(time.Since(at), 0), clarity: heard,
		chimed: chimed, overTurn: overTurn, wakeToken: wakeToken})
}

// wakeChime plays a turn's wake sound; a test stands in to count them.
var wakeChime = wakeword.Chime

// soundWake plays a turn's wake sound and tells the echo canceller when it is heard: one new to the room
// learns from it, though the turn it opens has learning off (adapt, mic.LearnChime).
func soundWake(slot int, followUp bool) {
	wakeChime(slot, followUp)
	if !wakeword.Tones(slot, followUp) {
		return
	}
	from := time.Now().Add(speaker.Get().Latency() + speaker.Get().WakeDelay())
	learnChime(from, from.Add(wakeword.ChimeLength(slot, followUp)+captureLag))
}

// learnChime is the canceller's side of it; a test stands in to watch it.
var learnChime = func(from, to time.Time) { mic.Get().LearnChime(from, to) }

// wakeClarity is how far a wake word stood out from the room here, in dB, as Nearest device measured it to
// weigh the wake against the other devices (#727). measured is false for a wake it did not weigh, Nearest
// device off among them: nothing measures then, and a zero would read as a quiet room.
type wakeClarity struct {
	dB       float64
	measured bool
}

// Cancel gives up on whatever is happening.
func (c *conversation) Cancel() { c.post(event{kind: evCancel}) }

// Busy reports whether there is anything to cancel.
func (c *conversation) Busy() bool { return c.Phase() != phaseIdle }

// audioSettings asks Home Assistant to condition the microphone audio before recognition: its audio
// enhancer runs auto gain on what it receives, at this level. The array's analog gain matches what the
// vendor's own recognizer ran with, and the vendor made up the rest of the level in its DSP; the
// device's leveler does some of that, and this is the rest, handled by the far end.
//
// Auto gain is a ceiling on how much the far end may apply, not a fixed boost, so it costs nothing
// when the talker is close and loud. It also sets the level a turn's leveled channel aims for
// (assist.go), so the two agree.
//
// No noise suppression is asked for (#1043). Home Assistant runs its enhancer on the whole run, the
// wake word check included, and Speex noise suppression reshapes the start of a word: on 2,111 of our
// own clips it took 21% of real "Hey Alfred" calls below the model's 0.5, and it made Whisper hear
// fewer of them and insert words, while auto gain alone helped both. Speaker prints moved too. The
// device does its own noise reduction where it is turned on, before this.
func audioSettings() *api.VoiceAssistantAudioSettings {
	return &api.VoiceAssistantAudioSettings{
		NoiseSuppressionLevel: 0,
		AutoGain:              31,
		VolumeMultiplier:      1,
	}
}

// listenHistory reads up to d of microphone history and subscribes to live frames atomically.
func (c *conversation) listenHistory(name string, d time.Duration) (<-chan []int16, []int16, func()) {
	if c.listen != nil {
		return c.listen(name, d)
	}
	return c.source.ListenCommandHistory(name, d)
}

// listenSample reads microphone history starting at monotonic sample position fromSample and
// subscribes to live frames atomically.
func (c *conversation) listenSample(name string, fromSample uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
	if c.listenFromSample != nil {
		return c.listenFromSample(name, fromSample)
	}
	return c.source.ListenCommandFromSample(name, fromSample)
}

// listenWake is listenHistory for a turn that sends its wake word along, which all but the last command
// of the history belongs to.
func (c *conversation) listenWake(name string, d, command time.Duration) (<-chan []int16, []int16, func()) {
	if c.listen != nil {
		return c.listen(name, d)
	}
	return c.source.ListenWakeHistory(name, d, command)
}

// listenWakeSample is listenSample for such a turn, the wake word ending at the sample wakeEnd.
func (c *conversation) listenWakeSample(name string, fromSample, wakeEnd uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
	if c.listenFromSample != nil {
		return c.listenFromSample(name, fromSample)
	}
	return c.source.ListenWakeFromSample(name, fromSample, wakeEnd)
}

// setBusyAt records the latest time the microphones were seen busy on both the loop's busyAt and
// the atomic snapshot read off-loop by willCheckWake.
func (c *conversation) setBusyAt(t time.Time) {
	c.busyAt = t
	if t.IsZero() {
		c.busyAtNS.Store(0)
	} else {
		c.busyAtNS.Store(t.UnixNano())
	}
}

// ringSamples returns how many mono samples are currently held in the microphone history ring, safe
// to call off the conversation goroutine.
func (c *conversation) ringSamples() int {
	if c.buffered != nil {
		return c.buffered()
	}
	if c.source == nil {
		return 0
	}
	return c.source.Buffered()
}

// startAudio begins sending microphone frames. The streamer only reads, so it needs no coordination
// beyond being told to stop. continued is a run that has had the audio up to now already; afterAsk is
// the tail of history since a confirmed candidate was asked about (#832), zero otherwise; replyHold
// is how long live frames must wait for a preceding reply or announcement to clear (#960). preAudio
// is non-nil when start already took history and subscribed to live frames ahead of the start request.
// wordEnd is how long ago the wake word ended, for a turn to be sent from the gap after it (afterTail).
func (c *conversation) startAudio(slot int, followUp, continued bool, history, wordEnd, afterAsk, replyHold time.Duration, chimed time.Time, preAudio *preOpenedAudio) {
	var (
		ctx    context.Context
		cancel context.CancelFunc
		done   chan struct{}
	)
	if preAudio != nil && preAudio.ctx != nil {
		ctx, cancel, done = preAudio.ctx, preAudio.cancel, preAudio.done
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	c.stopAudio = cancel

	// slot is captured rather than read from the loop's state, which the streamer does not own. So is
	// whether this is a follow-up: between them they say what the turn sounds like and so what has to
	// be kept out of the microphone.
	id := c.turn.ID()
	be := c.be
	// A call up meanwhile holds the far end back from the room for as long as this listens (phone's
	// playFarEnd), so the caller does not speak into the turn.
	listened := phone.Get().TurnListening()
	streams.Add(1)
	safe.Go("turn audio", func() {
		if done != nil {
			defer close(done)
		}
		defer streams.Done()
		defer listened()
		c.stream(ctx, be, slot, followUp, continued, id, history, wordEnd, afterAsk, replyHold, chimed, preAudio)
	})
}

// streams counts the turns' audio goroutines still running, so a test can wait for the last to stop
// before it changes the settings they read.
var streams sync.WaitGroup

// stopStreaming stops the microphone's audio. answered is whether what was heard is now to be answered.
func (c *conversation) stopStreaming(answered bool) {
	if c.stopAudio == nil {
		return
	}
	c.stopAudio()
	c.stopAudio = nil

	// Longer listening that ends unanswered has nothing to be answered: the end of speech would ask for it.
	if c.longer == nil || answered {
		c.send("end of audio", c.be.End)
	}
}

// hadAudio is whether the turn's run has had the audio up to now already, so its history is not sent
// again: a run Home Assistant's engine heard the word in. Not one it confirmed (#477): what was said while
// it was asked went to its wake word stage, not to speech-to-text, so the history is sent after all.
func hadAudio(n nextTurn) bool { return n.continued && !n.confirmed }

// stream sends microphone frames until it is told to stop. chimed is when the wake sound played, for a
// turn whose wake word chimed as it was heard (#727), zero for one that chimed as it opened.
func (c *conversation) stream(ctx context.Context, be backend, slot int, followUp, continued bool, id string, history, wordEnd, afterAsk, replyHold time.Duration, chimed time.Time, preAudio *preOpenedAudio) {
	var (
		frames      <-chan []int16
		pre         []int16
		unlisten    func()
		wakeSamples int
		lv          *agc.AGC
		hasLV       bool
		at          time.Time
		chimePlayed <-chan struct{}
	)
	if preAudio != nil {
		frames, pre, unlisten = preAudio.frames, preAudio.pre, preAudio.unlisten
		wakeSamples, lv, hasLV, at, chimePlayed = preAudio.wakeSamples, preAudio.lv, true, preAudio.at, preAudio.chimePlayed
	} else if wordEnd > 0 {
		// The room's own level, which a gap is told by, is from before the word.
		frames, pre, unlisten = c.listenHistory("turn", max(history, wordEnd+roomBefore))
		from, end := max(len(pre)-samplesIn(history), 0), max(len(pre)-samplesIn(wordEnd), 0)
		heard, gap := afterTail(ctx, pre, end, frames)
		if ctx.Err() != nil {
			unlisten()
			return
		}
		if gap > end {
			slog.Info("turn: the end of the wake word is left out", "ms", (gap-end)*1000/mic.Rate)
			from = gap
		}
		pre = heard[from:]
	} else {
		frames, pre, unlisten = c.listenHistory("turn", history)
	}
	defer unlisten()
	if preAudio != nil && ctx.Err() != nil {
		return
	}
	// How long before the end of the history the sound began places it in what is sent.
	ago := time.Duration(-1)
	if !chimed.IsZero() {
		queued := time.Since(chimed)
		if !at.IsZero() {
			queued = max(at.Sub(chimed), 0)
		}
		ago = chimedAgo(queued, speaker.Get().Latency())
		slog.Debug("turn: wake sound played at the word", "chimed_ms_ago", ago.Milliseconds(),
			"queued_ms_ago", queued.Milliseconds(), "output_ms", speaker.Get().Latency().Milliseconds())
	}
	hold := holdsForTone(slot, followUp)
	slog.Info("turn: wake sound", "tone", wakeword.Tones(slot, followUp), "held", hold, "history_ms", len(pre)*1000/mic.Rate)
	c.pumpAudioChime(ctx, be, slot, followUp, continued, hold, id, ago, afterAsk, replyHold, pre, wakeSamples, lv, hasLV, chimePlayed, frames)
}

// captureLag is how far behind the room the newest frame of the history is when it is handed out: up to
// a frame (mic.FrameSamples), the capture's own buffering and the beamformer's few samples aside.
const captureLag = time.Second * mic.FrameSamples / mic.Rate

// chimedAgo is how long before the end of the history a sound queued queued ago began to be heard,
// output being the speaker's latency then (speaker.Player.Latency): it sounded that much after it was
// queued, and the history ends captureLag before now. Both put the sound later in the history than
// the wall clock does, and an error the other way would send its start as the request, so both come
// off; never below zero.
func chimedAgo(queued, output time.Duration) time.Duration {
	return max(queued-output-captureLag, 0)
}

// samplesIn is how many microphone samples d holds, and durationOf the other way.
func samplesIn(d time.Duration) int        { return int(d * mic.Rate / time.Second) }
func durationOf(samples int) time.Duration { return time.Duration(samples) * time.Second / mic.Rate }

// speakerLatency is the speaker's current playback latency, or DefaultLatency when no speaker is set.
func (c *conversation) speakerLatency() time.Duration {
	if c.speaker != nil {
		return c.speaker.Latency()
	}
	return speaker.DefaultLatency
}

// speakerSinking reports whether replies are currently routed to an external sink (Bluetooth).
func (c *conversation) speakerSinking() bool {
	return c.speaker != nil && c.speaker.Sinking() != ""
}

// followUpSinkLag is the extra playback delay added when replies go to a sink (Bluetooth):
// Player.Latency counts only the codec ring, not bluez-alsa and the A2DP link, so HardwareTail plus
// this allowance keeps a Bluetooth speaker's question out of the follow-up's history (#960).
const followUpSinkLag = 250 * time.Millisecond

// followUpClearLag is how long after the last speech sample leaves the speaker's queue the room is
// still carrying it. With echo cancellation on, the speaker's playback latency (output) is enough;
// without it, HardwareTail floors output so room tail and driver margin stay out as well (#960).
// When replies go to a sink (Bluetooth), HardwareTail plus followUpSinkLag applies on top.
func followUpClearLag(output time.Duration, sinking bool) time.Duration {
	if sinking {
		return max(output, speaker.HardwareTail) + followUpSinkLag
	}
	if !config.Get().Microphone.Cancel {
		return max(output, speaker.HardwareTail)
	}
	return output
}

// followUpHold is how long live microphone frames must wait after a follow-up turn opens so no
// frame captured before replyEnd + followUpClearLag(output, sinking) is forwarded (#960). Live
// frames lag wall-clock time by captureLag, so live audio must start no earlier than
// replyEnd + followUpClearLag(output, sinking) + captureLag.
//
// With echo cancellation on and normal playback latency (65–86 ms), output + captureLag stays below
// HardwareTail (150 ms), so ClaimSpeech's HardwareTail wait has already cleared this point and this
// returns 0. Without echo cancellation on a streamed/early reply (tail == 0), on a Bluetooth sink,
// or on any output where clear lag + captureLag exceeds sinceEnd, it returns the remaining wait.
func followUpHold(sinceEnd, output time.Duration, sinking bool) time.Duration {
	return max(followUpClearLag(output, sinking)+captureLag-sinceEnd, 0)
}

// followUpHistory is how far back a turn opened right after a spoken reply or announcement reaches
// (#960). sinceEnd is how long ago the last speech sample left the speaker's queue (excluding any
// trailing silence tail), output is the speaker's playback latency (Player.Latency), and sinking is
// whether playback is routed to an external sink (Bluetooth).
//
// The last speech sample finished sounding output after sinceEnd and the newest microphone history
// sample ends captureLag before now, so clean is everything captured strictly after the question
// ended: reaching any further back would send the device's own speech as the user's answer. Without
// the echo canceller, HardwareTail floors output so room tail and driver margin stay out as well;
// with a sink active, HardwareTail plus followUpSinkLag covers the unmeasured Bluetooth delay.
//
// With no follow-up tone, all of clean is sent (up to mic.Held), capturing speech that starts right
// when the question ends. With a tone, the wake-sound rules hold: no history unless Microphone
// pre-roll with wake sound is on (with the canceller), and even then never back into the reply.
func followUpHistory(slot int, followUp bool, sinceEnd, output time.Duration, sinking bool) time.Duration {
	clean := min(chimedAgo(sinceEnd, followUpClearLag(output, sinking)), mic.Held)
	if wakeword.Tones(slot, followUp) {
		if prerollWithSound() {
			return min(mic.History, clean)
		}
		return 0
	}
	return clean
}

// historyFor is how far back a turn's history reaches. Without a wake sound people run straight on
// into the request, so it takes mic.History from before the word was heard, the compromise that
// costs a little of the word's tail. With a sound they wait for it, those 250 ms are the end of the
// wake word itself ("Google. What time is it?", #445), and it reaches back only to the moment the
// word was heard: what was said after it, while the sound played or while the wake was confirmed.
// heard is how long ago that was, for a wake word's turn; never more than the reach without a sound.
// A request said in one breath with the word can start before it was heard; prerollWithSound gives
// such a turn the reach without a sound.
//
// A wake Home Assistant confirmed is the exception (#477): the turn opens most of a second after the
// device's engine scored the word, and the request said straight after it went to Home Assistant's wake
// word stage, not to speech-to-text. With or without a sound it reaches back to the score (heard), and
// the usual 250 ms before it, as far as the microphones' history goes: mic.Held, since a confirmed wake
// can also wait for the devices in the house to decide which one answers it (#685), and a reach of
// only mic.Confirming lost the start of a request said straight after the word. Where the engine says
// the word ended before that, the turn starts at the end (endHistory): the 250 ms can be shorter than the
// engine takes to report the word, and the request's first word was lost (#1444).
func historyFor(slot int, followUp, confirmed bool, waited, heard time.Duration) time.Duration {
	if confirmed {
		return min(max(heard+mic.History, mic.History+waited), mic.Held)
	}
	if wakeword.Tones(slot, followUp) && !prerollWithSound() {
		return min(max(waited, heard), mic.History+waited)
	}
	return mic.History + waited
}

// overTurnHistory is how far back a wake word said over a turn asks to reach. Its turn opens only once the
// stopped run has closed (up to graceStart), and what was said meanwhile was said before any wake sound, so
// it goes to the word's end, sinceEnd ago, with a sound too. With no end known (zero) it goes to when the
// word was heard, and without a sound, or with the pre-roll on, the usual 250 ms before that. historyFor's
// own limit, for a turn that opens at once, lost the "stop" of "Alexa, stop" over a reply (#1462).
func overTurnHistory(slot int, followUp bool, heard, sinceEnd time.Duration) time.Duration {
	if sinceEnd > 0 {
		return endHistory(sinceEnd)
	}
	if !wakeword.Tones(slot, followUp) || prerollWithSound() {
		heard += mic.History
	}
	return min(heard, mic.Held)
}

// clearOfReply is how much of the microphones' history is free of the reply this device just cut off. The
// canceller takes the reply out, so with it on that is all of it; with it off, or with the reply on a
// Bluetooth speaker, which plays on after the codec went silent, it is what came after followUpClearLag.
func (c *conversation) clearOfReply() time.Duration {
	sinking := c.speakerSinking()
	if c.quietAt.IsZero() || config.Get().Microphone.Cancel && !sinking {
		return mic.Held
	}
	return min(chimedAgo(max(c.now().Sub(c.quietAt), 0), followUpClearLag(c.speakerLatency(), sinking)), mic.Held)
}

// wordEndMargin is how much of the audio before a word's reported end is kept: a frame, for one that was
// on its way when the engine reported it. The engine's end itself is early if anything: on a Dot 5, 32
// words with a request run straight on ended 0 to 295 ms after it (58 ms at the median), and none more
// than 5 ms before (2026-12-22).
const wordEndMargin = 20 * time.Millisecond

// endHistory is how far back a turn's history reaches when the engine said the word ended since ago: to
// that end, in place of the fixed mic.History. That was longer than the engine takes to report the word,
// so the end of a word said fast went to speech-to-text with the request ("so lights", #1155). It also
// covers a turn that opened late, however long it waited.
func endHistory(since time.Duration) time.Duration {
	return min(max(since, 0)+wordEndMargin, mic.Held)
}

// sinceChime is a turn's history, history, for a wake word whose sound played chimed ago, at the word
// (#727): it reaches back at least to the sound, as far as the microphones' history goes (mic.Held). A
// turn held back on its way to opening (a run still closing) opens later than the window it waited,
// and with the reach historyFor gives it the first words said after the sound would fall out.
func sinceChime(history, chimed time.Duration) time.Duration {
	return min(max(history, chimed), mic.Held)
}

// prerollWithSound is whether a turn with a wake sound keeps the 250 ms before the word anyway
// (Microphone pre-roll with wake sound): only with the canceller on, since with it off the turn waits
// the sound out and sends no history at all (holdsForTone).
func prerollWithSound() bool {
	c := config.Get().Microphone
	return c.PrerollWithSound && c.Cancel
}

// holdsForTone is whether a turn keeps the microphones from its wake sound, as it did before the
// echo canceller was trusted with it. The canceller removes the sound, so with it on the microphones
// stay open and the words that follow the wake word are sent. With it off nothing takes the sound out
// of the microphones, a speaker a few centimeters from them is loud, and the turn waits out the sound
// and sends no history, which holds the wake word and the sound rather than the request.
func holdsForTone(slot int, followUp bool) bool {
	return wakeword.Tones(slot, followUp) && !config.Get().Microphone.Cancel
}

// clock is the time the turn's wake sound is measured by; a test replaces it.
var clock = time.Now

// saidQuiet is how long nothing near the speaker's level has to be heard, after the wake sound, before
// a request heard inside the sound is taken as the whole of it, in windows: longer than the pause of
// someone who waited for the sound and then thought what to ask.
const saidQuiet = 30

// saidOff is how far below the loudest window inside the sound a window after it still counts as
// someone talking, for saidCheck: well under the detector's own Off, since that loudest window is
// often the end of the wake word or what the canceller left of the sound, and a request from across
// the room is far softer than either. A room's own noise is softer again.
const saidOff = 0.1

// saidCheck ends a turn whose request was said inside the wake sound (pump). Off is the level a window
// after the sound has to reach to count as someone talking, from what was heard inside it; zero when
// nothing was, and it never ends anything.
type saidCheck struct {
	off, peak float64

	sum   float64 // squares in the window being filled
	n     int
	quiet int // windows in a row below off
}

// watch takes what follows the sound and reports whether the request was already said.
func (s *saidCheck) watch(frame []int16) bool {
	if s.off == 0 {
		return false
	}
	for _, v := range frame {
		s.sum += float64(v) * float64(v)
		s.n++
		if s.n < endpoint.Window {
			continue
		}
		rms := math.Sqrt(s.sum / endpoint.Window)
		s.sum, s.n = 0, 0
		if rms >= s.off {
			s.quiet = 0
			continue
		}
		if s.quiet++; s.quiet >= saidQuiet {
			slog.Info("turn: request heard inside the wake sound", "peak", math.Round(s.peak))
			s.off = 0
			return true
		}
	}
	return false
}

// toneEnds is how long after a turn opens its wake sound is loud enough to matter to the microphones.
// A headphone jack asleep when the turn opens plays it that much later (#537).
func toneEnds(slot int, followUp bool) time.Duration {
	return wakeword.ChimeLength(slot, followUp) + speaker.HardwareTail + speaker.Get().WakeDelay()
}

// pump sends the history and then the frames to the backend until it is told to stop. hold is
// holdsForTone. chimed is how long before the end of the history the wake sound began, for a turn whose
// wake word chimed as it was heard (#727), and negative for one whose sound plays as it opens.
//
// Everything timed from the wake sound is timed from where it is in what is sent. A sound that plays as
// the turn opens comes after all of the history; one played at the word, while the devices decided
// which of them answers, is inside it, and what was said after it is history the turn would otherwise
// drop (without the canceller) or hear while it was still deaf to the sound (with it).
func (c *conversation) pump(ctx context.Context, be backend, slot int, followUp, continued, hold bool, id string, chimed, afterAsk time.Duration, pre []int16, frames <-chan []int16) {
	c.pumpAudio(ctx, be, slot, followUp, continued, hold, id, chimed, afterAsk, 0, pre, 0, nil, false, frames)
}

func (c *conversation) pumpWake(ctx context.Context, be backend, slot int, followUp, continued, hold bool, id string, chimed, afterAsk time.Duration, pre []int16, wakeSamples int, lv *agc.AGC, hasLV bool, frames <-chan []int16) {
	c.pumpAudio(ctx, be, slot, followUp, continued, hold, id, chimed, afterAsk, 0, pre, wakeSamples, lv, hasLV, frames)
}

func (c *conversation) pumpAudio(ctx context.Context, be backend, slot int, followUp, continued, hold bool, id string, chimed, afterAsk, replyHold time.Duration, pre []int16, wakeSamples int, lv *agc.AGC, hasLV bool, frames <-chan []int16) {
	c.pumpAudioChime(ctx, be, slot, followUp, continued, hold, id, chimed, afterAsk, replyHold, pre, wakeSamples, lv, hasLV, nil, frames)
}

func (c *conversation) pumpAudioChime(ctx context.Context, be backend, slot int, followUp, continued, hold bool, id string, chimed, afterAsk, replyHold time.Duration, pre []int16, wakeSamples int, lv *agc.AGC, hasLV bool, chimePlayed <-chan struct{}, frames <-chan []int16) {
	buf := make([]byte, 0, mic.FrameSamples*2)

	wakeSamples = min(max(wakeSamples, 0), len(pre))
	heldChime := chimePlayed != nil

	// early is a sound already played, and over where it stops mattering to the microphones, in
	// samples from the start of the history: past its end while it still sounds, before its start
	// once it had ended before the history began.
	early := chimed >= 0 && wakeword.Tones(slot, followUp)
	var over int
	if early {
		over = len(pre) - samplesIn(chimed) + samplesIn(toneEnds(slot, followUp))
	}
	// rest is how much of the early sound is still to come after the history.
	rest := over - len(pre)

	// What Home Assistant's speech-to-text gets leveled, beside what it gets as heard (assist.go), and
	// set from the history as it was heard, wake word and all, before any of it is held back.
	if !hasLV {
		lv = c.assistLeveler(be)
	}
	if lv != nil {
		lv.Prime(pre, mic.Rate)
		defer func() {
			s := lv.State()
			c.leveled.Store(&s)
		}()
	}
	var leveled []int16
	var lbuf []byte

	// Split the pre-detection wake word audio from what followed detection. Only the post-wake part
	// is held back for a tone, fed to end-of-speech detection, or kept in a turn recording; the wake
	// word itself happened before the tone and must stay intact to match wake_word_audio_bytes.
	wakePre := pre[:wakeSamples]
	cmdPre := pre[wakeSamples:]
	cmdIn := min(max(over-wakeSamples, 0), len(cmdPre))

	// Send what was already said before this turn began. The wake word can only be recognized after
	// it has been spoken, and people run straight on into the request, so the opening words exist only
	// in the microphone's history. History and subscription share one capture boundary.
	//
	// With a tone and no echo canceller it is not sent: whoever is talking waits for the tone, so the
	// history holds the wake word rather than the request, and the tone itself is louder at the array
	// than they are (holdsForTone). With the canceller the tone is taken out of what is sent, and the
	// history reaches back to where the wake word was heard (historyFor).
	//
	// A sound played at the word was waited for there: what was said after it is the request, and is
	// sent; the history up to the end of the sound is not, as before. When the sound is held for
	// Home Assistant's check (#954), it has not played yet, so post-wake history is clean and sent.
	if hold && !heldChime {
		if early {
			cmdPre = cmdPre[cmdIn:]
		} else {
			cmdPre = nil
		}
	}

	// End of speech as the device hears it, which ends the turn when the pipeline has not already.
	// It hears what is sent - the history too - since that is what it was measured on. See package
	// endpoint for why the pipeline's detector alone is not enough.
	//
	// Only after a wake word, though. The detector measures the speaker against the loudest thing it
	// has heard, and a wake word means someone close has just spoken; a follow-up opens on nothing,
	// where the loudest thing may be the television, and ending on that would send it the
	// television's words to act on. There it is logged only, and the follow-up's own limit ends it.
	// The same when the device has been told to leave it to Home Assistant.
	//
	// The direct pipeline and realtime voice have nobody else to decide (deviceEnds).
	acts := deviceEnds(be, followUp)
	ep := endpoint.New(endpointSettings())
	var sent int
	var endpointAt float64
	// A tone that is not held back plays into the stream, and its fade is what the canceller leaves.
	// The detector measures against the loudest thing it hears, so it would take that for the speaker
	// and end the turn on the quiet after it; and the wake word at the front of the history, with the
	// pause people leave for the tone, would do the same. It starts listening once the tone is done,
	// and what is sent before then is only for speech recognition.
	//
	// A request said in one breath fits inside that time, though, so the detector still watches until
	// then, counting speech but unable to end the turn. When the sound is over a fresh one takes over
	// either way: the end of the wake word and the sound alone count as speech, and keeping them would
	// end the turn in the pause of someone waiting for the sound. If the watching one heard speech, the
	// turn also ends once nothing near it has been heard for saidQuiet: a request said inside the
	// sound, or running just past it, that the fresh detector heard too little of to decide on.
	//
	// A sound played at the word (early) is over where it is in the history, not a sound's length after
	// the turn opens: the history is split there, and only what is left of the sound after the history,
	// if anything, is waited out on the clock.
	var deafUntil time.Time
	watching := false
	if tone := wakeword.Tones(slot, followUp); tone && (!hold || heldChime) {
		watching = true
		switch {
		case early:
			deafUntil = clock().Add(durationOf(rest))
		case heldChime:
			// The sound has not played yet (#954): keep watching until chimePlayed closes and arms
			// deafUntil, so a pause while waiting for the sound never ends the turn early — even
			// with echo cancellation off, where post-wake history and pre-verdict frames reach see().
		default:
			deafUntil = clock().Add(toneEnds(slot, followUp))
		}
		ep.Hold(true)
	}
	var said saidCheck
	heardOut := func() {
		watching = false
		// After a wake word only: a follow-up opens on the reply's own tail and its sound, which are
		// not a request.
		if peak, _, speech := ep.Heard(); speech >= ep.Settings().Speech && !followUp {
			said = saidCheck{off: saidOff * peak, peak: peak}
		}
		ep = endpoint.New(endpointSettings())
	}
	var feed func(frame []int16)
	see := func(frame []int16) {
		if watching && !deafUntil.IsZero() && !clock().Before(deafUntil) {
			heardOut()
		}
		feed(frame)
	}
	feed = func(frame []int16) {
		sent += len(frame)
		ended := ep.Feed(frame)
		if !watching && said.watch(frame) {
			ended = true
		}
		if endpointAt == 0 && ended {
			endpointAt = float64(sent) / float64(mic.Rate)
			// What the decision was made on, not just that it was made: the loudest window of the
			// turn (usually the wake word), the level a window had to fall below to count as quiet,
			// and how many windows counted as speech. A turn cut while someone was still talking
			// shows a peak set by the wake word and a request too soft to reach off of it.
			peak, off, speech := ep.Heard()
			slog.Info("end of speech heard here", "slot", slot+1, "acted", acts,
				"spoke_s", math.Round(float64(ep.EndedAt())/float64(mic.Rate)*10)/10,
				"at_s", math.Round(endpointAt*10)/10,
				"peak", math.Round(peak),
				"off", math.Round(off),
				"speech", speech,
				"quiet_needed", ep.Settings().Quiet)
			if acts {
				c.post(event{kind: evSpokeEnd, text: id})
			}
		}
	}
	if early && watching {
		feed(cmdPre[:cmdIn])
		if cmdIn < len(cmdPre) {
			heardOut()
		}
		feed(cmdPre[cmdIn:])
	} else if afterAsk > 0 && !watching {
		// The audio before the candidate was asked about (up to mic.ConfirmHistory, #832) holds the wake
		// word and any words spoken right after it, and can also hold a pause before the request: watch it
		// for peak and speech frames, then start counting quiet only from the ask onward.
		preAsk := max(len(cmdPre)-samplesIn(afterAsk), 0)
		if preAsk > 0 {
			ep.Hold(true)
			feed(cmdPre[:preAsk])
			ep.Hold(false)
		}
		see(cmdPre[preAsk:])
	} else {
		see(cmdPre)
	}

	// A run Home Assistant's engine heard the word in has had all of it, and is already listening to
	// what follows: without a tone the history is only the end-of-speech detector's, which measures the
	// speaker by the word.
	if continued {
		wakePre, cmdPre = nil, nil
	}

	// What went up before the frames, and what the queue dropped from here on, for the log below: the
	// seconds it gives are the frames' alone, which on a turn with history are fewer than were heard.
	historyS := float64(len(wakePre)+len(cmdPre)) / float64(mic.Rate)
	droppedAt := c.audioDropped.Load()

	if len(wakePre)+len(cmdPre) > 0 {
		if wakeSamples > 0 && ctx.Err() != nil {
			return
		}
		buf = encode(buf, wakePre)
		wakeBytes := len(buf)
		buf = encode(buf, cmdPre)
		if len(buf) > wakeBytes {
			recording.Get().Frame(buf[wakeBytes:])
		}

		var ok bool
		if lv != nil {
			leveled = append(leveled[:0], wakePre...)
			leveled = append(leveled, cmdPre...)
			lv.Process(leveled)
			lbuf = encode(lbuf[:0], leveled)
			ok = c.sendHistory2(ctx, be.(ha), lbuf, buf, wakeBytes)
		} else {
			ok = c.sendHistory(ctx, be, buf, wakeBytes)
		}
		if !ok {
			c.post(event{kind: evWakeDropped, text: id})
			return
		}
		if ctx.Err() != nil {
			return
		}
		slog.Debug("sent audio history", "ms", (len(wakePre)+len(cmdPre))*1000/mic.Rate)
	}

	// What the microphone actually sends is the input to speech recognition, and a quiet or clipped
	// stream explains a bad transcript better than anything downstream does.
	// Without the canceller the tone plays as the turn opens and is louder at the array than a talker
	// across the room, so nothing is sent while it is sounding. What the speaker still has queued says
	// when that is, and hardwareTail is what the driver holds after the queue runs out.
	// A sound played at the word is waited out for only what is left of it.
	// A follow-up turn whose preceding reply has not cleared output latency (+ HardwareTail without
	// the canceller) + captureLag yet waits out replyHold as well (#960).
	var sounding time.Time
	switch {
	case hold && !early && !heldChime:
		sounding = clock().Add(toneEnds(slot, followUp))
	case hold && rest > 0:
		sounding = clock().Add(durationOf(rest))
	}
	if replyHold > 0 {
		if clear := clock().Add(replyHold); sounding.IsZero() || clear.After(sounding) {
			sounding = clear
		}
	}
	// chimeNow runs when a wake sound held for Voice Support plays (#954), arming tone hold (without
	// the canceller) and the endpoint deaf window from when the sound actually began.
	chimeNow := func() {
		chimePlayed = nil
		if !wakeword.Tones(slot, followUp) {
			// Quiet hours started while waiting: nothing played, so release endpoint hold at once.
			if watching {
				heardOut()
			}
			return
		}
		end := clock().Add(toneEnds(slot, followUp))
		if hold {
			if sounding.IsZero() || end.After(sounding) {
				sounding = end
			}
		}
		if watching {
			deafUntil = end
		}
	}
	if chimePlayed != nil {
		select {
		case <-chimePlayed:
			chimeNow()
		default:
		}
	}
	var held int

	var peak, samples int
	var energy float64
	defer func() {
		if samples == 0 {
			return
		}
		rms := math.Sqrt(energy / float64(samples))
		slog.Info("sent audio",
			"slot", slot+1,
			// seconds and the levels are the live audio only; history_s went ahead of it, the words said
			// while Home Assistant was asked among them, and total_s is all that was sent (dot#90).
			"seconds", float64(samples)/float64(mic.Rate),
			"history_s", math.Round(historyS*100)/100,
			"total_s", math.Round((float64(samples)/float64(mic.Rate)+historyS)*100)/100,
			"dropped", c.audioDropped.Load()-droppedAt,
			"endpoint_s", math.Round(endpointAt*10)/10,
			"peak", peak,
			"peakdbfs", math.Round(20*math.Log10(max(float64(peak), 1)/32768)*10)/10,
			"rms", math.Round(rms),
			"rmsdbfs", math.Round(20*math.Log10(math.Max(rms, 1)/32768)*10)/10,
			"gaindb", math.Round(c.source.Gain()*10)/10,
			"clipped", c.source.Clipped())
		if lv != nil {
			// What channel 0 got on top, for a speech-to-text engine that asked for auto gain.
			slog.Info("sent audio leveled as well", "slot", slot+1, "assist_gain_db", math.Round(lv.GainDB()*10)/10)
		}
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-chimePlayed:
			chimeNow()
			continue
		case frame, ok := <-frames:
			if !ok {
				return
			}
			// If the held sound played at the same moment a frame arrived, arm sounding or deafUntil
			// before forwarding this frame so the tone does not leak into speech-to-text.
			if chimePlayed != nil {
				select {
				case <-chimePlayed:
					chimeNow()
				default:
				}
			}

			if !sounding.IsZero() {
				if clock().Before(sounding) {
					held += len(frame)
					continue
				}
				sounding = time.Time{}
				if hold {
					slog.Debug("held the tone back", "ms", held*1000/mic.Rate)
				} else {
					slog.Debug("held the reply tail back", "ms", held*1000/mic.Rate)
				}
			}

			buf = buf[:0]
			for _, s := range frame {
				buf = append(buf, byte(s), byte(s>>8))
				peak = max(peak, int(s), -int(s))
				energy += float64(s) * float64(s)
				samples++
			}
			recording.Get().Frame(buf)

			if lv != nil {
				leveled = append(leveled[:0], frame...)
				lv.Process(leveled)
				lbuf = encode(lbuf[:0], leveled)
				c.sendAudio2(be.(ha), lbuf, buf)
			} else {
				c.sendAudio(be, buf)
			}
			see(frame)
		}
	}
}

// reported logs how a streamed reply went, once the errand that played it has finished and its
// counters are nobody's to write. gap is silence the device had nothing to fill with.
func (c *conversation) reported(dry time.Time) {
	s := c.reply.stream
	if s == nil || s.bytes == 0 || s.playingAt.IsZero() {
		return
	}

	// At the rate each piece came at (the voice rate over the API, the card's from a url), not the
	// microphone's: a 48 kHz reply counted at 16 kHz reads three times its length and hides any gap.
	seconds := s.speech.Seconds()
	took := dry.Sub(s.playingAt).Seconds()

	slog.Info("reply played",
		"via", wakeword.Delivery(c.slot),
		"bytes", s.bytes,
		"seconds", math.Round(seconds*100)/100,
		"took", math.Round(took*100)/100,
		"gap", math.Round(max(took-seconds, 0)*100)/100,
		"peak", s.peak,
		"seams", c.speaker.Splices()-s.splicesAt,
		"underruns", c.speaker.Underruns()-s.underrunsAt,
		"clipped", c.speaker.Clipped(),
		"dropped", c.source.Dropped())
}

// SavedWakeWords is the selection the user last made, of what models has (activeWakeWords): what the
// device should be listening for.
func SavedWakeWords(models []wake.Model) []string { return activeWakeWords(models, wakeword.Slots) }

func savedSlotIsAddon(s config.WakeWord) bool {
	return s.Addon != "" || strings.HasPrefix(s.ID, wake.AddonPrefix)
}

// activeWakeWords is the per-slot selection the user last made, filtered to the words the device has.
// Home Assistant takes it as authoritative, so claiming a model that is not here would leave a slot
// looking armed and deaf. A word that is not set up is still in it: the load leaves it out and says why.
//
// When slot 0's saved add-on word is currently offline, slot 0 falls back to a built-in model so the
// device keeps hearing wakes while slot 1 stays in slot 1. Slot 1 being offline leaves slot 1 off.
// When no add-on word is saved in slot 0, the fallback only runs if no saved slot matched at all.
func activeWakeWords(models []wake.Model, slots int) []string {
	saved := config.Get().Wake
	slotIDs := make([]string, slots)
	activeCount := 0
	for i := range slots {
		sw := saved.Slot(i)
		if sw.ID == "" {
			continue
		}
		m, ok := wake.Find(models, sw.ID)
		if !ok {
			continue
		}
		if m.Kind == wake.KindAddon {
			if sw.Addon == "" || m.Addon != sw.Addon {
				continue
			}
		} else if sw.Addon != "" {
			continue
		}
		slotIDs[i] = m.ID
		activeCount++
	}

	fallbackNeeded := false
	if slots > 0 && slotIDs[0] == "" && !saved.NoneChosen {
		if savedSlotIsAddon(saved.Slot(0)) || activeCount == 0 {
			fallbackNeeded = true
		}
	}

	if fallbackNeeded {
		used := func(id string) bool {
			for i := 1; i < slots; i++ {
				if slotIDs[i] == id {
					return true
				}
			}
			return false
		}
		if m, ok := wake.Fallback(models, used); ok {
			slotIDs[0] = m.ID
		}
	}

	var active []string
	for _, id := range slotIDs {
		if id != "" {
			active = append(active, id)
		}
	}
	return active
}

// pageAsked is whether what was heard puts something on the screen that the answer should be left on
// rather than covered by listening again: the clock asked back ("go home"), a camera, or - where the
// screen opens the forecast on the words, which it does for Home Assistant's answers - the weather.
func pageAsked(heard string) bool {
	lang := config.Get().Screen.Language
	if triggers.AboutGoingHome(heard, lang) || triggers.AboutCamera(heard, lang) {
		return true
	}
	return !config.Get().Brain.Direct() && (triggers.AboutWeather(heard, lang) || triggers.AboutRadar(heard, lang))
}
