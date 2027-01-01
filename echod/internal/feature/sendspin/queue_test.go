package sendspin

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

func (q *queue) all() []int16 {
	out := make([]int16, 0, q.n)
	q.span(0, q.n, func(b []int16) { out = append(out, b...) })
	return out
}

// The queue holds what one slice, moved and copied whole, would: whatever is written, put in front and
// dropped, across blocks and with used blocks coming round again.
func TestTheQueueHoldsWhatOneSliceWould(t *testing.T) {
	const ch = speaker.Channels
	for seed := range uint64(12) {
		r := rand.New(rand.NewPCG(seed, 1362))
		var q queue
		var want []int16
		next := int16(1)
		for step := range 150 {
			n := r.IntN(blockLen/ch) * ch
			if r.IntN(3) == 0 {
				n = r.IntN(3*blockLen/ch) * ch
			}
			op := r.IntN(8)
			switch op {
			case 0, 1, 2: // on the end, over some of it, or past it with a gap
				off := len(want)
				switch r.IntN(4) {
				case 0:
					off = r.IntN(len(want)/ch+1) * ch
				case 1:
					off += r.IntN(blockLen) * ch
				}
				s := make([]int16, n)
				for i := range s {
					s[i] = next
					next++
				}
				q.write(off, s)
				if n == 0 {
					break
				}
				if end := off + n; end > len(want) {
					want = append(want, make([]int16, end-len(want))...)
				}
				copy(want[off:], s)
			case 3:
				n = min(n, blockLen)
				q.silence(n)
				want = append(make([]int16, n), want...)
			case 4:
				q.repeat()
				if len(want) >= ch {
					want = append(slices.Clone(want[:ch]), want...)
				}
			case 5, 6:
				q.drop(n)
				want = want[min(n, len(want)):]
			case 7:
				if r.IntN(8) == 0 {
					q.clear()
					want = nil
				}
			}
			if q.len() != len(want) || !slices.Equal(q.all(), want) {
				t.Fatalf("seed %d, step %d: after op %d the queue of %d is not the slice of %d", seed, step, op, q.len(), len(want))
			}
			if len(want) > 0 {
				if i := r.IntN(len(want)); *q.at(i) != want[i] {
					t.Fatalf("seed %d, step %d: sample %d is %d, want %d", seed, step, i, *q.at(i), want[i])
				}
			}
			if len(q.spare) > spareBlocks || (len(q.blocks)-1)*blockLen >= q.head+q.n+blockLen {
				t.Fatalf("seed %d, step %d: %d blocks and %d spare for %d samples", seed, step, len(q.blocks), len(q.spare), q.n)
			}
		}
	}
}

// With 30 seconds queued, playing on makes no memory, nor does the audio thread putting a frame in front,
// which moved the whole queue (#1362).
func TestALongQueueIsNotMovedOrMadeAgain(t *testing.T) {
	o := anchored(t)
	const chunk = speaker.Rate / 50
	at, from := int64(0), uint64(1000)
	for range 30 * 50 {
		o.write(microsFor(at), tone(chunk, 7))
		at += chunk
	}
	in, buf := tone(chunk, 7), frames(chunk)
	step := func() {
		o.write(microsFor(at), in)
		at += chunk
		o.Render(from, buf)
		from += chunk
		if buf[0] != 7 || buf[len(buf)-1] != 7 {
			t.Fatalf("a hole at frame %d", from)
		}
	}
	if a := testing.AllocsPerRun(500, step); a != 0 {
		t.Errorf("a chunk in and a period out made %v allocations", a)
	}

	first := &o.pcm.blocks[len(o.pcm.blocks)-1][0]
	// Past a block's start, so that one is taken for it.
	if a := testing.AllocsPerRun(1, func() {
		for range 100 {
			o.pcm.repeat()
		}
	}); a != 0 {
		t.Errorf("repeating the first frame made %v allocations", a)
	}
	if &o.pcm.blocks[len(o.pcm.blocks)-1][0] != first {
		t.Error("the queue's end moved")
	}
	if held := (len(o.pcm.blocks) + len(o.pcm.spare)) * blockLen; held > 33*speaker.Rate*speaker.Channels {
		t.Errorf("%d samples of memory for 30 seconds", held)
	}
}

// A stream that ends gives its memory back.
func TestAClosedOutputHoldsNoMemory(t *testing.T) {
	o := newOut(speaker.New())
	o.ready, o.anchored, o.frame, o.played = true, true, 1000, 1000
	o.write(microsFor(0), tone(speaker.Rate, 7))
	o.close()
	if len(o.pcm.blocks)+len(o.pcm.spare) != 0 || o.pcm.len() != 0 {
		t.Errorf("%d blocks and %d spare left", len(o.pcm.blocks), len(o.pcm.spare))
	}
}
