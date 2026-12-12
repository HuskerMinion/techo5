package serve

import (
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Add-on wake word detection ("wake1", docs/addon-wake-plan.md): lets an add-on granted both
// mic.listen and wake.detect register wake words and report detections stamped with the mic.sock
// frame sequence number where the wake word ended.
//
// All validation of capabilities, arguments, rate limits, and sequence-number freshness happens
// here so both the real daemon (feature/addonhost) and the fake daemon (cmd/techo5-addon-fake)
// enforce the exact same wire contract.

// WakeReport is one validated wake word detection from an add-on, with its mic.sock frame
// sequence numbers resolved to exact monotonic history sample positions and capture times.
type WakeReport struct {
	LocalID     string
	Seq         uint64
	Offset      int       // 0..MicFrameSamples within frame Seq
	EndSample   uint64    // frame SamplePos + uint64(Offset)
	EndAt       time.Time // frame capture time adjusted for Offset
	HasStart    bool
	StartSample uint64
	Score       float64
	Cutoff      float64
	ReportedAt  time.Time
	// Stop is a "stop" heard right after a wake of this word (addonapi.WakeReport.Stop).
	Stop bool
}

// Wake is the device's side of add-on wake words (Server.SetWake). Methods are called outside the
// server's lock. Register, Unregister, and Drop are serialized by wakeMu so a closing connection
// cannot drop words registered by a replacement connection.
type Wake interface {
	Register(addonID string, req addonapi.WakeRegister) (addonapi.WakeRegisterResult, error)
	Unregister(addonID, localID string) error
	Status(addonID string) addonapi.WakeStatus
	Report(addonID string, r WakeReport) (addonapi.WakeReportResult, error)
	Drop(addonID string)
}

// SetWake gives the server the device's side of add-on wake words; nil refuses wake ops with
// unavailable.
func (s *Server) SetWake(w Wake) {
	s.mu.Lock()
	s.wake = w
	s.mu.Unlock()
}

func (s *Server) wakeSink() Wake {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wake
}

// WakeActive tells an add-on granted wake.detect which of its registered wake words are currently
// selected in Wake word 1 or 2.
func (s *Server) WakeActive(addonID string, words []addonapi.WakeActiveWord) {
	s.mu.Lock()
	a := s.addons[addonID]
	ok := a != nil && a.grant.Has(addonapi.CapWakeDetect)
	s.mu.Unlock()
	if !ok {
		return
	}
	if words == nil {
		words = []addonapi.WakeActiveWord{}
	}
	s.Emit(addonID, addonapi.EventWakeActive, addonapi.WakeActive{Words: words})
}

func (s *Server) wakeOp(c *conn, req addonapi.Request) (any, error) {
	g := c.a.grant
	// wake.detect always depends on mic.listen; refuse even if a grant was constructed by hand
	// without mic.listen.
	if !g.Has(addonapi.CapMicListen) {
		return nil, addonapi.Errorf(addonapi.CodeDenied, "%s needs the %s capability, which this add-on was not granted", req.Op, addonapi.CapMicListen)
	}
	if s.micSink() == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no microphone for an add-on")
	}
	sink := s.wakeSink()
	if sink == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no wake word support for an add-on")
	}

	switch req.Op {
	case addonapi.OpWakeRegister:
		return s.wakeRegisterOp(c, req)
	case addonapi.OpWakeUnregister:
		return s.wakeUnregisterOp(c, req)
	case addonapi.OpWakeStatus:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return sink.Status(g.ID), nil
	case addonapi.OpWakeReport:
		return s.wakeReportOp(c, req, sink)
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q", req.Op)
}

func (s *Server) wakeRegisterOp(c *conn, req addonapi.Request) (any, error) {
	var r addonapi.WakeRegister
	if err := args(req, &r); err != nil {
		return nil, err
	}
	s.mu.Lock()
	allowed := c.a.wakeReg.take(s.Now())
	s.mu.Unlock()
	if !allowed {
		s.strike(c.a)
		s.warn(c.a.grant.ID, "wake.register rate", "addonapi: wake.register rate-limited")
		return nil, addonapi.Errorf(addonapi.CodeRateLimited, "wake.register %d at once, then once every %v",
			addonapi.WakeRegisterBurst, addonapi.WakeRegisterEvery)
	}
	if !addonapi.ValidName(r.ID) {
		return nil, bad("a wake word id is lowercase letters, digits and underscores, starting with a letter")
	}
	phrase := strings.TrimSpace(r.Phrase)
	switch {
	case phrase == "":
		return nil, bad("a wake word needs a phrase")
	case !utf8.ValidString(phrase) || utf8.RuneCountInString(phrase) > addonapi.MaxWakePhrase:
		return nil, bad("a wake word phrase is at most %d characters", addonapi.MaxWakePhrase)
	case strings.IndexFunc(phrase, control) >= 0:
		return nil, bad("a wake word phrase cannot hold a control character")
	case addonapi.HasHidden(phrase):
		return nil, bad("a wake word phrase cannot hold a text-direction or invisible character")
	}
	r.Phrase = phrase

	if len(r.Languages) == 0 {
		r.Languages = []string{"en"}
	} else {
		if len(r.Languages) > addonapi.MaxWakeLanguages {
			return nil, bad("a wake word lists at most %d languages", addonapi.MaxWakeLanguages)
		}
		for _, tag := range r.Languages {
			if !addonapi.ValidWakeLanguageTag(tag) {
				return nil, bad("%q is not a language tag", tag)
			}
		}
	}

	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	s.mu.Lock()
	select {
	case <-c.gone:
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
	default:
	}
	if s.addons[c.a.grant.ID] != c.a || c.a.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on has stopped")
	}
	sink := s.wake
	s.mu.Unlock()
	if sink == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no wake word support for an add-on")
	}
	return sink.Register(c.a.grant.ID, r)
}

func (s *Server) wakeUnregisterOp(c *conn, req addonapi.Request) (any, error) {
	var u addonapi.WakeUnregister
	if err := args(req, &u); err != nil {
		return nil, err
	}
	s.mu.Lock()
	allowed := c.a.wakeReg.take(s.Now())
	s.mu.Unlock()
	if !allowed {
		s.strike(c.a)
		s.warn(c.a.grant.ID, "wake.unregister rate", "addonapi: wake.unregister rate-limited")
		return nil, addonapi.Errorf(addonapi.CodeRateLimited, "wake.unregister %d at once, then once every %v",
			addonapi.WakeRegisterBurst, addonapi.WakeRegisterEvery)
	}
	if !addonapi.ValidName(u.ID) {
		return nil, bad("a wake word id is lowercase letters, digits and underscores, starting with a letter")
	}
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	s.mu.Lock()
	select {
	case <-c.gone:
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
	default:
	}
	if s.addons[c.a.grant.ID] != c.a || c.a.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on has stopped")
	}
	sink := s.wake
	s.mu.Unlock()
	if sink == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no wake word support for an add-on")
	}
	if err := sink.Unregister(c.a.grant.ID, u.ID); err != nil {
		return nil, err
	}
	return nil, nil
}

func (s *Server) wakeReportOp(c *conn, req addonapi.Request, sink Wake) (any, error) {
	var r addonapi.WakeReport
	if err := args(req, &r); err != nil {
		return nil, err
	}
	now := s.Now()
	// A stop has its own small allowance: it neither uses nor is refused by the wake budget, and a
	// refused one adds no strike, since at most one stop per accepted wake is ever taken.
	if r.Stop {
		s.mu.Lock()
		allowed := c.a.wakeStop.take(now)
		s.mu.Unlock()
		if !allowed {
			s.warn(c.a.grant.ID, "wake.report stop rate", "addonapi: wake.report stop rate-limited")
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "wake.report with stop %d at once, then once every %v",
				addonapi.WakeStopBurst, addonapi.WakeStopEvery)
		}
	} else {
		s.mu.Lock()
		allowed := c.a.wakeRep.take(now)
		s.mu.Unlock()
		if !allowed {
			s.strike(c.a)
			s.warn(c.a.grant.ID, "wake.report rate", "addonapi: wake.report rate-limited")
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "wake.report %d at once, then once every %v",
				addonapi.WakeReportBurst, addonapi.WakeReportEvery)
		}
	}

	badReport := func(why string, format string, a ...any) (any, error) {
		s.warn(c.a.grant.ID, "wake.report "+why, "addonapi: invalid wake.report refused", "why", why, "seq", r.Seq, "word", r.ID)
		return nil, bad(format, a...)
	}

	if !addonapi.ValidName(r.ID) {
		return badReport("id", "a wake word id is lowercase letters, digits and underscores, starting with a letter")
	}
	offset := addonapi.MicFrameSamples
	if r.Offset != nil {
		offset = *r.Offset
	}
	if offset < 0 || offset > addonapi.MicFrameSamples {
		return badReport("offset", "offset %d must be between 0 and %d", offset, addonapi.MicFrameSamples)
	}
	if math.IsNaN(r.Score) || math.IsInf(r.Score, 0) || r.Score <= 0 || r.Score > 1 {
		return badReport("score", "score must be greater than 0 and at most 1")
	}
	if math.IsNaN(r.Cutoff) || math.IsInf(r.Cutoff, 0) || r.Cutoff < 0 || r.Cutoff > 1 {
		return badReport("cutoff", "cutoff must be between 0 and 1")
	}
	if r.StartSeq == 0 && r.StartOffset != nil {
		return badReport("start_offset", "start_offset requires start_seq")
	}
	startOffset := 0
	if r.StartOffset != nil {
		startOffset = *r.StartOffset
		if startOffset < 0 || startOffset > addonapi.MicFrameSamples {
			return badReport("start_offset", "start_offset %d must be between 0 and %d", startOffset, addonapi.MicFrameSamples)
		}
	}
	if r.Seq == 0 {
		return badReport("seq", "seq must be a mic.sock frame sequence number")
	}

	s.mu.Lock()
	entry, ok := c.a.mic.seqRing.lookup(r.Seq)
	latestSeq := c.a.mic.seqRing.latestSeq
	var startEntry micSeqEntry
	var startOK bool
	if r.StartSeq != 0 {
		startEntry, startOK = c.a.mic.seqRing.lookup(r.StartSeq)
	}
	s.mu.Unlock()

	if !ok {
		return badReport("seq_unknown", "seq %d is not a recent frame sent on mic.sock", r.Seq)
	}
	if r.Seq > latestSeq || latestSeq-r.Seq > uint64(addonapi.WakeFreshnessFrames) {
		return badReport("seq_stale", "seq %d is older than %d frames", r.Seq, addonapi.WakeFreshnessFrames)
	}
	if now.Sub(entry.at) > addonapi.WakeFreshness {
		return badReport("seq_expired", "seq %d is older than %v", r.Seq, addonapi.WakeFreshness)
	}

	rep := WakeReport{
		LocalID:    r.ID,
		Seq:        r.Seq,
		Offset:     offset,
		EndSample:  entry.samplePos + uint64(offset),
		EndAt:      entry.at.Add(-time.Duration(addonapi.MicFrameSamples-offset) * time.Second / addonapi.MicSampleRate),
		Score:      r.Score,
		Cutoff:     r.Cutoff,
		ReportedAt: now,
		Stop:       r.Stop,
	}

	if r.StartSeq != 0 {
		if !startOK {
			return badReport("start_seq_unknown", "start_seq %d is not a recent frame sent on mic.sock", r.StartSeq)
		}
		if r.StartSeq > r.Seq || (r.StartSeq == r.Seq && startOffset >= offset) {
			return badReport("start_order", "start_seq must be strictly before seq and offset")
		}
		delta := int64(r.Seq-r.StartSeq)*addonapi.MicFrameSamples + int64(offset-startOffset)
		maxSamples := int64(addonapi.WakeMaxWordDuration/time.Millisecond) * addonapi.MicSampleRate / 1000
		if delta <= 0 || delta > maxSamples {
			return badReport("start_range", "start_seq must be within %v before seq", addonapi.WakeMaxWordDuration)
		}
		rep.HasStart = true
		rep.StartSample = startEntry.samplePos + uint64(startOffset)
	}

	res, err := sink.Report(c.a.grant.ID, rep)
	if err != nil {
		code := addonapi.CodeOf(err)
		if code == addonapi.CodeNotFound || code == addonapi.CodeBusy {
			s.warn(c.a.grant.ID, "wake.report "+code, "addonapi: wake.report refused", "code", code, "word", r.ID, "err", err)
		}
		return nil, err
	}
	return res, nil
}

// wakeDropID drops every wake word registered under id. Open calls it after closing the old grant and
// before the new one is installed, so nothing of the new grant can have registered yet: an earlier
// grant's words never outlive it, whether the add-on's new version registers other words or none, and
// an update without wake.detect cannot leave a word loaded that nothing can report or unregister.
func (s *Server) wakeDropID(id string) {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	s.mu.Lock()
	sink := s.wake
	s.mu.Unlock()
	if sink != nil {
		sink.Drop(id)
	}
}

// wakeDrop drops every wake word registered by an add-on when its last API connection closes or
// when its grant is closed. Under s.wakeMu and s.mu it ignores stale grants so a delayed disconnect
// or Close from an older grant can never wipe words registered by a replacement grant.
func (s *Server) wakeDrop(a *addon, force bool) {
	if !a.grant.Has(addonapi.CapWakeDetect) {
		return
	}
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	s.mu.Lock()
	cur := s.addons[a.grant.ID]
	if force {
		if cur != nil && cur != a {
			s.mu.Unlock()
			return
		}
	} else if cur != a || len(a.conns) > 0 {
		s.mu.Unlock()
		return
	}
	sink := s.wake
	s.mu.Unlock()
	if sink != nil {
		sink.Drop(a.grant.ID)
	}
}
