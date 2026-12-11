package echod

import (
	"context"
	"fmt"
	"io"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/feature/detect"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// variant is one way of turning seven microphones into the single channel the model wants.
type variant struct {
	name string
	gain float64

	// sum says whether to average all seven microphones instead of taking the center one.
	sum bool

	det  *detect.Detector
	best float64
	hits crossings
}

// compareMixes scores several channel mixes on the same audio, which is the only fair way to
// compare them: detection varies enough between utterances that testing one mix at a time proves
// nothing.
func compareMixes(ctx context.Context, out io.Writer, source *mic.Source, m wake.Model, cutoff float64, frames int) error {
	variants := []*variant{
		{name: "center", gain: 1},
		{name: "center x4", gain: 4},
		{name: "mean of 7", gain: 1, sum: true},
		{name: "mean of 7 x4", gain: 4, sum: true},
	}
	for _, v := range variants {
		det, err := detect.NewDetector(m, cutoff)
		if err != nil {
			return err
		}
		v.det, v.hits.cutoff = det, cutoff
	}

	raw, unlisten := source.ListenRaw()
	defer unlisten()

	fmt.Fprintf(out, "scoring %d mixes on the same audio, cutoff %.2f — say the wake word a few times\n\n",
		len(variants), cutoff)

	for range frames {
		select {
		case <-ctx.Done():
			return nil
		case frame, ok := <-raw:
			if !ok {
				return nil
			}
			chans := mic.Decode(frame)

			for _, v := range variants {
				samples := chans[mic.CenterMic]
				if v.sum {
					samples = meanOf(chans)
				}
				if v.gain != 1 {
					samples = amplify(samples, v.gain)
				}

				hit := v.det.ProcessAudio(samples)
				s := v.det.SlidingAverage()
				v.hits.add(hit, s)
				if s > v.best {
					v.best = s
				}
			}
		}
	}

	fmt.Fprintf(out, "%-14s %8s %6s\n", "mix", "best", "hits")
	for _, v := range variants {
		fmt.Fprintf(out, "%-14s %8.3f %6d\n", v.name, v.best, v.hits.n)
	}
	return nil
}

// meanOf averages the microphones. Arrival delays across the array are under two samples at
// 16 kHz, so speech stays largely in phase while uncorrelated noise averages down.
func meanOf(chans [][]int16) []int16 {
	out := make([]int16, len(chans[0]))
	for i := range out {
		var sum int
		for c := range chans {
			sum += int(chans[c][i])
		}
		out[i] = int16(math.Round(float64(sum) / float64(len(chans))))
	}
	return out
}
