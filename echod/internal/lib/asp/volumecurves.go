package asp

import (
	"encoding/xml"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// The Echo 2nd gen's volume as its stock image plays it: the step, 0 to 30, is a level v from 0 to
// 100 by the unit's VolumeCurves.xml (one row per output and stream), and the mixer turns the music
// down by v in front of the speaker chain, which also picks its FIR equalizer by v.

// VolumeCurves is a unit's VolumeCurves.xml: for each output and stream, the level v of every step.
type VolumeCurves map[string]map[string][]int

// ReadVolumeCurves reads the unit's VolumeCurves.xml. Every row must have the same number of steps.
func ReadVolumeCurves(path string) (VolumeCurves, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Outputs []struct {
			XMLName xml.Name
			Streams []struct {
				XMLName xml.Name
				Curve   string `xml:"curve,attr"`
			} `xml:",any"`
		} `xml:",any"`
	}
	if err := xml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	vc, steps := VolumeCurves{}, 0
	for _, o := range doc.Outputs {
		for _, s := range o.Streams {
			var row []int
			for f := range strings.SplitSeq(s.Curve, ",") {
				v, err := strconv.Atoi(strings.TrimSpace(f))
				if err != nil || v < 0 || v > 100 {
					return nil, fmt.Errorf("%s: %s %s: %q is not a level", path, o.XMLName.Local, s.XMLName.Local, f)
				}
				row = append(row, v)
			}
			if steps == 0 {
				steps = len(row)
			}
			if len(row) < 2 || len(row) != steps {
				return nil, fmt.Errorf("%s: %s %s has %d steps", path, o.XMLName.Local, s.XMLName.Local, len(row))
			}
			if vc[o.XMLName.Local] == nil {
				vc[o.XMLName.Local] = map[string][]int{}
			}
			vc[o.XMLName.Local][s.XMLName.Local] = row
		}
	}
	if len(vc) == 0 {
		return nil, fmt.Errorf("%s: no curves", path)
	}
	return vc, nil
}

// SpeakerMusic is the music row for the internal speaker, nil where the file has none.
func (vc VolumeCurves) SpeakerMusic() []int { return vc["speaker"]["music"] }

// MixerDB is the gain the stock mixer plays level v at, in dB; mute for level 0.
//
// From level 12 up it is half a decibel a level, unity at 100: (v - 100) / 2. Below 12 the mixer
// falls away faster, to about -62 dB at level 1. This is a model, not the mixer's table: a
// logarithmic bend that meets the straight part at 12 without a step, within about 1.7 dB of the
// mixer, below -44 dB only.
func MixerDB(v int) (db float64, mute bool) {
	v = max(0, min(v, 100))
	if v == 0 {
		return 0, true
	}
	db = float64(v-100) / 2
	if v < mixerKnee {
		db += mixerBend * math.Log(float64(v)/mixerKnee)
	}
	return db, false
}

const (
	mixerKnee = 12  // the level below which the mixer falls away faster than half a decibel a level
	mixerBend = 5.7 // how much faster, in dB per natural log of the level's share of the knee
)
