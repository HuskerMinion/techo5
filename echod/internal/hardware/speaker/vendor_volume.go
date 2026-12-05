package speaker

import (
	"log/slog"

	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// The Echo 2nd gen's and the Echo Dot 5th gen's volume follows the unit's VolumeCurves.xml (lib/asp
// volumecurves.go): each step plays at its level's mixer gain (asp.MixerDB) in front of the tuning, and
// the tuning's FIR is chosen by that level rather than by the step. A unit without the file keeps
// firstCurves.

// vendorVolumeSets are the tuning sets whose volume plays this way. The Dot 5th gen's mixer has the
// Echo 2nd gen's level-to-gain table.
var vendorVolumeSets = map[string]bool{"radar": true, "cannoli": true}

// vendorVolumeFiles are where the unit's VolumeCurves.xml is looked for: the store the boot script
// adopts it into, then the system partition's own path.
var vendorVolumeFiles = []string{"/store/techo5/VolumeCurves.xml", "/system/etc/VolumeCurves.xml"}

// builtinMusicRows are the speaker music rows of the units' own VolumeCurves.xml, for a unit without
// the file: the tuning still chooses its filters by these levels, while the volume in front of it
// falls back to firstCurves.
var builtinMusicRows = map[string][VolumeSteps + 1]int{
	"cannoli": {0, 5, 8, 15, 20, 26, 32, 40, 45, 51, 56, 60, 65, 68, 70, 73, 78, 82, 87, 89, 90, 91, 92,
		93, 94, 95, 96, 97, 98, 99, 100},
}

// builtinLevel is each step's level as a fraction of full from set's built-in row, where it has one.
func builtinLevel(set string) (level [VolumeSteps + 1]float64, ok bool) {
	row, ok := builtinMusicRows[set]
	for s, v := range row {
		level[s] = float64(v) / 100
	}
	return level, ok
}

// vendorVolume is the curve in front of the tuning, in dB per step (mute where the mixer is silent),
// and each step's level as a fraction of full, for the tuning to choose its filter by.
func vendorVolume(set string) (curve, level [VolumeSteps + 1]float64, ok bool) {
	if !vendorVolumeSets[set] {
		return curve, level, false
	}
	for _, path := range vendorVolumeFiles {
		vc, err := asp.ReadVolumeCurves(path)
		if err != nil {
			continue
		}
		row := vc.SpeakerMusic()
		if len(row) != VolumeSteps+1 {
			slog.Warn("the unit's volume curves do not have this many steps", "file", path,
				"steps", len(row), "want", VolumeSteps+1)
			continue
		}
		for s, v := range row {
			db, silent := asp.MixerDB(v)
			if silent {
				db = mute
			}
			curve[s], level[s] = db, float64(v)/100
		}
		return curve, level, true
	}
	return curve, level, false
}
