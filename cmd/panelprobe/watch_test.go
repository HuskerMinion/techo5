//go:build linux

package main

import (
	"errors"
	"strings"
	"testing"
)

func TestParseWatch(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		secs, ms int
		ok       bool
	}{
		{nil, 60, 5000, true},
		{[]string{"30"}, 30, 5000, true},
		{[]string{"30", "1000"}, 30, 1000, true},
		{[]string{"600", "60000"}, 600, 60000, true},
		{[]string{"0"}, 0, 0, false},
		{[]string{"601"}, 0, 0, false},
		{[]string{"30", "999"}, 0, 0, false},
		{[]string{"30", "60001"}, 0, 0, false},
		{[]string{"x"}, 0, 0, false},
		{[]string{"30", "500", "1"}, 0, 0, false},
	} {
		secs, ms, err := parseWatch(tc.args)
		if (err == nil) != tc.ok || tc.ok && (secs != tc.secs || ms != tc.ms) {
			t.Errorf("parseWatch(%v) = %d, %d, %v", tc.args, secs, ms, err)
		}
	}
}

func mk(vals ...byte) sample {
	return sample{vals: vals, errs: make([]error, len(vals))}
}

func TestChanges(t *testing.T) {
	first := mk(0x02, 0x9C, 0x00, 0x00, 0x00, 0xC0)
	if got := changes(nil, first); len(got) != len(watchRegs) {
		t.Fatalf("first round: %d lines, want %d: %v", len(got), len(watchRegs), got)
	}
	same := mk(0x00, 0x9C, 0x00, 0x00, 0x00, 0xC0)
	if got := changes(&first, same); len(got) != 0 {
		t.Errorf("nothing changed and no DSI errors: got %v", got)
	}
	errs := mk(0x01, 0x9C, 0x00, 0x00, 0x00, 0xC0)
	if got := changes(&same, errs); len(got) != 1 || !strings.Contains(got[0], "DSI errors (0x05) 1 since") {
		t.Errorf("DSI error round: got %v", got)
	}
	// A steady nonzero error count is reported every round: the read clears it.
	if got := changes(&errs, errs); len(got) != 1 {
		t.Errorf("repeated DSI errors: got %v", got)
	}
	flip := mk(0x00, 0x9C, 0x40, 0x00, 0x00, 0xC0)
	if got := changes(&same, flip); len(got) != 1 || !strings.Contains(got[0], "address mode (0x0B) 0x00 -> 0x40") {
		t.Errorf("address mode flip: got %v", got)
	}
	lost := mk(0x00, 0x9C, 0x00, 0x00, 0x00, 0xC0)
	lost.errs[3] = errors.New("EFAULT")
	if got := changes(&same, lost); len(got) != 1 || !strings.Contains(got[0], "display mode (0x0D) 0x00 -> no answer") {
		t.Errorf("unreadable register: got %v", got)
	}
	if got := changes(&lost, same); len(got) != 1 || !strings.Contains(got[0], "no answer -> 0x00") {
		t.Errorf("register readable again: got %v", got)
	}
	// An unreadable error count is not reported as errors.
	noErr := mk(0x00, 0x9C, 0x00, 0x00, 0x00, 0xC0)
	noErr.errs[0] = errors.New("EFAULT")
	noErr.vals[0] = 0x05
	if got := changes(&same, noErr); len(got) != 0 {
		t.Errorf("unreadable 0x05: got %v", got)
	}
}

func TestChangesOverflow(t *testing.T) {
	prev := mk(0x00, 0x9C, 0x00, 0x00, 0x00, 0xC0)
	s := mk(0x85, 0x9C, 0x00, 0x00, 0x00, 0xC0)
	if got := changes(&prev, s); len(got) != 1 || !strings.Contains(got[0], "over 127 since") {
		t.Errorf("got %v", got)
	}
}
