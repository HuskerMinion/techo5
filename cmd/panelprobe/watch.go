//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// watchRegs are the standard DCS status registers watch reads, in order. 0x05 is the panel's count of
// errors on its DSI link (bits 0-6, bit 7 set when it overflowed), which the read itself clears, so a
// nonzero value is the errors since the last read; the others hold state that should not change while
// the screen is on: power mode, address mode (a flip there mirrors the picture), display mode, signal
// mode and the self-diagnostic bits. Every read stops the video stream for a moment and shows on the
// screen as a flash (seen on a checkers Show), so only the first and last rounds read them all; the
// rounds between read the error count alone, which keeps counting between reads.
var watchRegs = []struct {
	reg  byte
	name string
}{
	{0x05, "DSI errors"},
	{0x0A, "power mode"},
	{0x0B, "address mode"},
	{0x0D, "display mode"},
	{0x0E, "signal mode"},
	{0x0F, "self-diagnostic"},
}

// Bounds of watch's arguments: each round flashes the screen, so rounds are kept at least a second
// apart, five by default.
const (
	watchDefaultSecs = 60
	watchMaxSecs     = 600
	watchDefaultMS   = 5000
	watchMinMS       = 1000
	watchMaxMS       = 60000
)

// parseWatch reads watch's optional SECONDS and INTERVAL_MS.
func parseWatch(args []string) (secs, ms int, err error) {
	secs, ms = watchDefaultSecs, watchDefaultMS
	if len(args) > 2 {
		return 0, 0, errors.New("watch takes at most SECONDS and INTERVAL_MS")
	}
	if len(args) >= 1 {
		if secs, err = strconv.Atoi(args[0]); err != nil || secs < 1 || secs > watchMaxSecs {
			return 0, 0, fmt.Errorf("watch: SECONDS must be 1 to %d", watchMaxSecs)
		}
	}
	if len(args) == 2 {
		if ms, err = strconv.Atoi(args[1]); err != nil || ms < watchMinMS || ms > watchMaxMS {
			return 0, 0, fmt.Errorf("watch: INTERVAL_MS must be %d to %d", watchMinMS, watchMaxMS)
		}
	}
	return secs, ms, nil
}

// sample is one round of watch's reads: each register's value, or the error reading it.
type sample struct {
	vals []byte
	errs []error
}

// readSample reads every register, or with prev given only the error count, keeping prev's other
// values so they show no change.
func readSample(fd uintptr, prev *sample) sample {
	if prev != nil {
		s := sample{vals: append([]byte{}, prev.vals...), errs: append([]error{}, prev.errs...)}
		v, e := readRegs(fd, []byte{watchRegs[0].reg})
		s.vals[0], s.errs[0] = v[0], e[0]
		return s
	}
	regs := make([]byte, len(watchRegs))
	for i, r := range watchRegs {
		regs[i] = r.reg
	}
	v, e := readRegs(fd, regs)
	return sample{vals: v, errs: e}
}

// changes says what in s is worth a line against the previous round: DSI errors whenever there are
// any, any other register whose value or readability changed. The first round reports everything.
func changes(prev *sample, s sample) []string {
	var out []string
	for i, r := range watchRegs {
		cur := fmt.Sprintf("0x%02X", s.vals[i])
		if s.errs[i] != nil {
			cur = "no answer"
		}
		switch {
		case prev == nil:
			out = append(out, fmt.Sprintf("%s (0x%02X) %s", r.name, r.reg, cur))
		case i == 0 && s.errs[i] == nil && s.vals[i] != 0:
			n := fmt.Sprint(s.vals[i] & 0x7F)
			if s.vals[i]&0x80 != 0 {
				n = "over 127"
			}
			out = append(out, fmt.Sprintf("%s (0x%02X) %s since the last read", r.name, r.reg, n))
		case i != 0 && ((s.errs[i] == nil) != (prev.errs[i] == nil) || s.errs[i] == nil && s.vals[i] != prev.vals[i]):
			was := fmt.Sprintf("0x%02X", prev.vals[i])
			if prev.errs[i] != nil {
				was = "no answer"
			}
			out = append(out, fmt.Sprintf("%s (0x%02X) %s -> %s", r.name, r.reg, was, cur))
		}
	}
	return out
}

// watch reads the panel's status registers at the start, its DSI error count every ms milliseconds
// for secs seconds, and all the registers again at the end, printing a line, stamped with the time
// since the start, whenever something is worth one. It writes nothing. Ctrl-C ends it early, after a
// last full round and the summary.
func watch(fd uintptr, secs, ms int) error {
	pm, err := readReg(fd, powerMode)
	if err != nil {
		return fmt.Errorf("the panel does not answer reads on this unit (%v), so there is nothing to watch", err)
	}
	if pm == 0 {
		return errors.New("the screen is off (power mode reads 0x00); turn it on and run watch again")
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stop)
	fmt.Printf("reading the panel's DSI error count every %d ms for %d s, and %d status registers at the start and end; each read stops the video stream for a moment, so expect a short flash on the screen with each one\n", ms, secs, len(watchRegs))
	start := time.Now()
	tick := time.NewTicker(time.Duration(ms) * time.Millisecond)
	defer tick.Stop()
	var prev *sample
	rounds, errRounds, errTotal := 0, 0, 0
	overflow := false
	var slowest time.Duration
	last := false
	for {
		t0 := time.Now()
		var s sample
		if last {
			s = readSample(fd, nil)
		} else {
			s = readSample(fd, prev)
		}
		if d := time.Since(t0); d > slowest {
			slowest = d
		}
		rounds++
		if prev != nil && s.errs[0] == nil && s.vals[0] != 0 {
			errRounds++
			errTotal += int(s.vals[0] & 0x7F)
			if s.vals[0]&0x80 != 0 {
				overflow = true
			}
		}
		if lines := changes(prev, s); len(lines) > 0 {
			fmt.Printf("%7.3f s  %s\n", t0.Sub(start).Seconds(), strings.Join(lines, "; "))
		}
		prev = &s
		if last {
			break
		}
		if time.Since(start) >= time.Duration(secs)*time.Second {
			last = true
			continue
		}
		select {
		case <-tick.C:
		case <-stop:
			fmt.Println("stopped")
			last = true
		}
	}
	more := ""
	if overflow {
		more = " (at least: a count overflowed)"
	}
	fmt.Printf("%d rounds in %.1f s, slowest round %d ms; DSI errors after the first read: %d in %d rounds%s\n",
		rounds, time.Since(start).Seconds(), slowest.Milliseconds(), errTotal, errRounds, more)
	return nil
}
