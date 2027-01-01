package upload

import "fmt"

// Admit starts a copy that stages up to stageBytes under StagingRoot without the extractor child (the
// setup page's copy of what the owner's computer read): it holds the same one-job slot and job lock as
// Run, so it never runs beside an upload or another such copy, and it starts only with stageBytes plus
// the usual headroom free in memory and in the staging filesystem. release ends it.
func Admit(stageBytes int64) (release func(), err error) {
	if stageBytes < 0 {
		return nil, fmt.Errorf("%w: negative stage size", ErrLowResources)
	}
	if !activeJob.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	unlock, err := acquireJobLock()
	if err != nil {
		activeJob.Store(false)
		return nil, err
	}
	done := func() {
		unlock()
		activeJob.Store(false)
	}
	sweepStaleStaging()
	need := stageBytes + resourceHeadroomBytes
	if err := CheckResources(StagingRoot, MemoryBudget{MinFreeBytes: need, MinStagingFreeBytes: need}); err != nil {
		done()
		return nil, err
	}
	return done, nil
}
