package sendspin

import "github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"

const (
	// blockLen is the samples in one block of a queue: half a second.
	blockLen = speaker.Rate / 2 * speaker.Channels

	// spareBlocks is how many empty blocks a queue keeps for reuse. Playing empties one block every half
	// second and writing fills one, so two go round and a playing stream makes none.
	spareBlocks = 2
)

// queue is the audio an out holds, oldest first, in blocks that never move. As one slice it was copied
// whole each time it outgrew its array, and each time a correction put a frame in front: several
// megabytes with 30 seconds queued, under the lock the audio thread waits for (#1362).
//
// Every position and length is in samples, whole frames only. The zero value is an empty queue. The
// caller locks it.
type queue struct {
	blocks [][]int16
	head   int // where the first sample is in blocks[0], under blockLen
	n      int // samples held
	spare  [][]int16
}

func (q *queue) len() int { return q.n }

// at is where sample i is.
func (q *queue) at(i int) *int16 {
	i += q.head
	return &q.blocks[i/blockLen][i%blockLen]
}

// wants is how many blocks to give before n samples are written: enough for them, and one for a
// correction to put frames in front with, so that neither makes a block under the lock.
func (q *queue) wants(n int) int {
	return max(0, (n+blockLen-1)/blockLen+1-len(q.spare))
}

func (q *queue) give(blocks [][]int16) { q.spare = append(q.spare, blocks...) }

// trim lets go of the spare blocks past spareBlocks.
func (q *queue) trim() {
	for len(q.spare) > spareBlocks {
		q.spare[len(q.spare)-1] = nil
		q.spare = q.spare[:len(q.spare)-1]
	}
}

// block is an empty block, whatever a used one last held still in it.
func (q *queue) block() []int16 {
	if last := len(q.spare) - 1; last >= 0 {
		b := q.spare[last]
		q.spare[last] = nil
		q.spare = q.spare[:last]
		return b
	}
	return make([]int16, blockLen)
}

// span calls f with each stretch of the n samples from off, in order.
func (q *queue) span(off, n int, f func([]int16)) {
	for n > 0 {
		i := q.head + off
		b := q.blocks[i/blockLen][i%blockLen:]
		b = b[:min(len(b), n)]
		f(b)
		off += len(b)
		n -= len(b)
	}
}

// write puts samples at off, over what is there. What is past the end is added, with silence up to off.
func (q *queue) write(off int, samples []int16) {
	if len(samples) == 0 {
		return
	}
	if end := off + len(samples); end > q.n {
		for q.head+end > len(q.blocks)*blockLen {
			q.blocks = append(q.blocks, q.block())
		}
		was := q.n
		q.n = end
		if off > was {
			q.span(was, off-was, func(b []int16) { clear(b) })
		}
	}
	q.span(off, len(samples), func(b []int16) { samples = samples[copy(b, samples):] })
}

// silence puts n samples of silence in front.
func (q *queue) silence(n int) {
	if n <= 0 {
		return
	}
	for q.head < n {
		q.blocks = append(q.blocks, nil)
		copy(q.blocks[1:], q.blocks)
		q.blocks[0] = q.block()
		q.head += blockLen
	}
	q.head -= n
	q.n += n
	q.span(0, n, func(b []int16) { clear(b) })
}

// repeat puts the first frame in front once more.
func (q *queue) repeat() {
	if q.n < speaker.Channels {
		return
	}
	var frame [speaker.Channels]int16
	for c := range frame {
		frame[c] = *q.at(c)
	}
	q.silence(speaker.Channels)
	for c, v := range frame {
		*q.at(c) = v
	}
}

// drop takes n samples off the front, or all there are.
func (q *queue) drop(n int) {
	if n >= q.n {
		q.clear()
		return
	}
	if n <= 0 {
		return
	}
	q.head += n
	q.n -= n
	gone := q.head / blockLen
	if gone == 0 {
		return
	}
	q.head %= blockLen
	q.reuse(gone)
}

// clear drops everything, and keeps the spare blocks.
func (q *queue) clear() {
	q.head, q.n = 0, 0
	q.reuse(len(q.blocks))
}

// reuse takes the first n blocks out of the queue, to be spare ones.
func (q *queue) reuse(n int) {
	for _, b := range q.blocks[:n] {
		if len(q.spare) < spareBlocks {
			q.spare = append(q.spare, b)
		}
	}
	left := copy(q.blocks, q.blocks[n:])
	clear(q.blocks[left:])
	q.blocks = q.blocks[:left]
}

// free lets go of the memory too.
func (q *queue) free() { *q = queue{} }
