package addonapi

import (
	"context"
	"encoding/json"
	"time"
)

// Wake words from add-ons ("wake1", docs/addon-wake-plan.md): an add-on granted wake.detect (which
// always requires mic.listen) registers up to MaxWakeWordsPerAddon wake words in memory and reports
// detections anchored to the mic.sock frame sequence numbers it received. Reported wakes take the
// same path as TECHO5's own wake word engine: chime, ducking, nearest-device arbitration by exact
// wake word id, activity log, Home Assistant wake word audio, and voice turn.
//
// Add-on wake words live only in memory while the add-on is connected: nothing is written to flash
// when an add-on registers, unregisters, or reports a wake.

// LevelWake1 is the catalog requires level for add-on wake words (wake.detect).
const LevelWake1 = "wake1"

// CapWakeDetect lets an add-on register wake words and report detections to start voice turns when
// the owner selects one of its words. It always requires CapMicListen and its consent line is drawn
// in bold.
const CapWakeDetect = "wake.detect"

// Ops, with wake.detect (and mic.listen).
const (
	OpWakeRegister   = "wake.register"
	OpWakeUnregister = "wake.unregister"
	OpWakeStatus     = "wake.status"
	OpWakeReport     = "wake.report"
)

// EventWakeActive tells an add-on which of its registered wake words are currently selected in the
// device's wake word slots (WakeActive).
const EventWakeActive = "wake.active"

// WakePrefix is the reserved prefix for all add-on wake word global IDs:
// addon_<addon_id>:<local_id>.
const WakePrefix = "addon_"

// Limits and rate budgets for wake1.
const (
	// MaxWakeWordsPerAddon is how many wake words one add-on may register at once.
	MaxWakeWordsPerAddon = 8
	// MaxWakeWordsTotal is how many add-on wake words all add-ons together may hold at once.
	MaxWakeWordsTotal = 16
	// MaxWakePhrase is the longest phrase an add-on may give a wake word, in Unicode runes.
	MaxWakePhrase = 40
	// MaxWakeLanguages is the most BCP-47 language tags one wake word may list.
	MaxWakeLanguages = 20

	// WakeRegisterBurst and WakeRegisterEvery bound wake.register and wake.unregister together per
	// add-on: up to 8 at once (a full startup registration), then 1 every 5 seconds.
	WakeRegisterBurst = 8
	WakeRegisterEvery = 5 * time.Second

	// WakeReportBurst and WakeReportEvery bound wake.report per add-on: up to 2 at once, then 1
	// every 2 seconds.
	WakeReportBurst = 2
	WakeReportEvery = 2 * time.Second

	// WakeStopBurst and WakeStopEvery bound wake.report with stop per add-on, apart from the wakes:
	// up to 2 at once, then 1 every 2 seconds. A stop never uses or is refused by the wake budget,
	// and one refused for this one is not counted toward a ban, since only one stop per accepted wake
	// is ever taken.
	WakeStopBurst = 2
	WakeStopEvery = 2 * time.Second

	// WakeFreshness is the oldest mic.sock frame a wake.report may anchor to, relative to the
	// latest frame sent to the add-on (4 s = 200 frames at 20 ms).
	WakeFreshness = 4 * time.Second
	// WakeFreshnessFrames is WakeFreshness in 20 ms frames.
	WakeFreshnessFrames = int(WakeFreshness / (20 * time.Millisecond))
	// WakeMaxWordDuration is the longest span a wake.report's optional start_seq/start_offset may
	// sit before its end seq/offset.
	WakeMaxWordDuration = 2 * time.Second
	// WakeStopWindow is how long after the end of an accepted wake a wake.report with stop may end.
	WakeStopWindow = 2 * time.Second
	// WakeSeqRingFrames is how many recent mic.sock frames the server remembers per add-on to map
	// sequence numbers back to microphone sample positions (~10.2 s at 20 ms/frame).
	WakeSeqRingFrames = 512
)

// WakeRegister is wake.register's arguments: one wake word offered by the add-on.
type WakeRegister struct {
	ID        string   `json:"id"`
	Phrase    string   `json:"phrase"`
	Languages []string `json:"languages,omitempty"`
	// Tail asks TECHO5 to wait up to 300 ms after the reported end sample for the trailing syllables
	// of the word when Home Assistant requests wake word audio (for detectors that fire early, before
	// the word finishes). False (the default) slices wake word audio ending at the reported sample
	// with zero added wait.
	Tail bool `json:"tail,omitempty"`
}

// WakeRegisterResult is wake.register's answer: the local ID, global wake word ID, advertised
// display phrase ("<phrase> (<Add-on Name>)"), and whether a wake word slot already selected it.
type WakeRegisterResult struct {
	ID         string `json:"id"`
	WakeWordID string `json:"wake_word_id"`
	Phrase     string `json:"phrase"`
	Active     bool   `json:"active"`
	Slot       int    `json:"slot,omitempty"`
}

// WakeUnregister is wake.unregister's arguments: the local ID to remove.
type WakeUnregister struct {
	ID string `json:"id"`
}

// WakeWordStatus is one registered wake word in wake.status's answer.
type WakeWordStatus struct {
	ID         string `json:"id"`
	WakeWordID string `json:"wake_word_id"`
	Phrase     string `json:"phrase"`
	Active     bool   `json:"active"`
	Slot       int    `json:"slot,omitempty"`
}

// WakeStatus is wake.status's answer: every wake word registered by this add-on, sorted by local ID.
type WakeStatus struct {
	Words []WakeWordStatus `json:"words"`
}

// WakeReport is wake.report's arguments: a wake detection anchored to a mic.sock frame sequence
// number. Offset is the sample offset within that 320-sample frame (0..320); nil defaults to 320
// (the end of the frame).
//
// Stop reports instead that the add-on's engine heard "stop" right after a wake of this word ("Alexa,
// stop"), ending at seq and offset: TECHO5 handles it as its own stop word would. It is taken only
// within WakeStopWindow after the end of a wake of the same word that this add-on reported and TECHO5
// accepted, once per wake, and only while something sounds; start_seq and start_offset are ignored.
type WakeReport struct {
	ID          string  `json:"id"`
	Seq         uint64  `json:"seq"`
	Offset      *int    `json:"offset,omitempty"`
	Score       float64 `json:"score"`
	Cutoff      float64 `json:"cutoff,omitempty"`
	StartSeq    uint64  `json:"start_seq,omitempty"`
	StartOffset *int    `json:"start_offset,omitempty"`
	Stop        bool    `json:"stop,omitempty"`
}

// WakeReportResult is wake.report's answer when the detection was accepted and entered TECHO5's
// wake path.
type WakeReportResult struct {
	Accepted bool `json:"accepted"`
	Slot     int  `json:"slot"`
}

// WakeActiveWord is one wake word currently selected in a device slot, inside a wake.active event.
type WakeActiveWord struct {
	ID   string `json:"id"`
	Slot int    `json:"slot"`
}

// WakeActive is what a wake.active event carries: the add-on's registered words currently selected in
// slots 1 and 2 (empty slice when none are selected).
type WakeActive struct {
	Words []WakeActiveWord `json:"words"`
}

// WakeWordID builds the global wake word ID for an add-on's local word ID:
// addon_<addon_id>:<local_id>. Because neither add-on IDs (lowercase letters, digits, hyphens) nor
// local wake word IDs (lowercase letters, digits, underscores) can contain ':', the mapping is
// injective across all (addonID, localID) pairs.
func WakeWordID(addonID, localID string) string {
	return WakePrefix + addonID + ":" + localID
}

// WakeOffset returns a pointer to n for WakeReport.Offset.
func WakeOffset(n int) *int { return &n }

// ValidWakeLanguageTag reports whether s is a plausible BCP-47 language tag (1 to 16 ASCII letters,
// digits, and hyphens), matching the check TECHO5 uses for uploaded wake words.
func ValidWakeLanguageTag(s string) bool {
	if s == "" || len(s) > 16 {
		return false
	}
	for _, r := range s {
		if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// WakeActiveOf returns an event's WakeActive payload when it is a wake.active event.
func WakeActiveOf(e Event) (WakeActive, bool) {
	if e.Event != EventWakeActive {
		return WakeActive{}, false
	}
	var wa WakeActive
	if err := json.Unmarshal(e.Data, &wa); err != nil {
		return WakeActive{}, false
	}
	return wa, true
}

// WakeRegister registers (or updates in place) one wake word offered by this add-on (wake.detect,
// wake1).
func (c *Client) WakeRegister(ctx context.Context, w WakeRegister) (WakeRegisterResult, error) {
	var res WakeRegisterResult
	err := c.Call(ctx, OpWakeRegister, w, &res)
	return res, err
}

// WakeUnregister removes a previously registered wake word (wake.detect, wake1).
func (c *Client) WakeUnregister(ctx context.Context, localID string) error {
	return c.Call(ctx, OpWakeUnregister, WakeUnregister{ID: localID}, nil)
}

// WakeStatus returns every wake word currently registered by this add-on and whether each is active
// in a device slot (wake.detect, wake1).
func (c *Client) WakeStatus(ctx context.Context) (WakeStatus, error) {
	var st WakeStatus
	err := c.Call(ctx, OpWakeStatus, None{}, &st)
	return st, err
}

// WakeReport reports a wake word detection anchored to a mic.sock sequence number (wake.detect,
// wake1).
func (c *Client) WakeReport(ctx context.Context, r WakeReport) (WakeReportResult, error) {
	var res WakeReportResult
	err := c.Call(ctx, OpWakeReport, r, &res)
	return res, err
}
