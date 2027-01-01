package speaker

// cardFormat is what the playback device is opened at: the card's rate, the width of the samples it is
// sent (32 is S24_LE, see widenS16), and the routes it needs on before it will open. Most boards have one
// for every output (formatFor); the Echo Dot 3rd gen has two, and the player opens the device again when
// the output moves between them (Run).
//
// channels is how many the card is opened with, zero for Channels: the Echo 4th gen's is four, a slot per
// driver (boardSplit).
type cardFormat struct {
	rate, bits int
	channels   int
	open       []kctl
}

// chans is how many channels the card is opened with.
func (f cardFormat) chans() int {
	if f.channels == 0 {
		return Channels
	}
	return f.channels
}

// same is whether g opens the device as f does, so that a change of output needs no new stream.
func (f cardFormat) same(g cardFormat) bool {
	return f.rate == g.rate && f.bits == g.bits && f.chans() == g.chans()
}

// jackStream describes a separate PCM playback stream that feeds the 3.5 mm jack in OutputBoth
// while the main stream drives the internal speaker (for example, MT8512 DL3 at 48 kHz alongside
// DL2 at 96 kHz). The writer expects Rate (48 kHz) S16_LE stereo periods matching fill().
type jackStream struct {
	device int
	rate   int
	bits   int
	open   []kctl
	close  []kctl
}

// same reports whether j and k describe the same secondary jack stream.
func (j *jackStream) same(k *jackStream) bool {
	if j == nil || k == nil {
		return j == k
	}
	return j.device == k.device && j.rate == k.rate && j.bits == k.bits
}
