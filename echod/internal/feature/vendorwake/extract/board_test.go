package extract

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckBoardValid(t *testing.T) {
	cases := []struct {
		board  string
		device string
	}{
		// Shows and Spot (provisional).
		{"rook", "rook"},
		{"athena", "athena"},
		{"cronos", "cronos"},
		{"checkers", "checkers"},
		{"crown", "crown"},

		// Dots (provisional; _puffin accepted where listed).
		{"biscuit", "biscuit"},
		{"biscuit", "biscuit_puffin"},
		{"biscuit_puffin", "biscuit_puffin"},
		{"donut", "donut"},
		{"donut", "donut_puffin"},
		{"donut_puffin", "donut_puffin"},
		{"radar", "radar"},
		{"radar", "radar_puffin"}, // as an Echo 2nd gen's own Fire OS says it
		{"cupcake", "cupcake"},
		{"crumpet", "crumpet"},
		{"doebrite", "doebrite"},
		{"cannoli", "cannoli"},
		{"brownie", "brownie"},
		{"laser", "laser"},
		{"churro", "churro"},
	}

	for _, tc := range cases {
		t.Run(tc.board+"/"+tc.device, func(t *testing.T) {
			info := SourceInfo{Device: tc.device}
			if err := CheckBoard(info, tc.board); err != nil {
				t.Fatalf("CheckBoard(%q, %q) unexpected error: %v", tc.device, tc.board, err)
			}
		})
	}
}

func TestCheckBoardSuffixOnlyWhereListed(t *testing.T) {
	cases := []struct {
		board  string
		device string
	}{
		{"athena", "athena_puffin"},
		{"cronos", "cronos_puffin"},
		{"rook", "rook_puffin"},
		{"checkers", "checkers_puffin"},
		{"crown", "crown_puffin"},
		{"radar", "radar_other"},
		{"cupcake", "cupcake_puffin"},
		{"cannoli", "cannoli_puffin"},
		{"brownie", "brownie_puffin"},
		{"churro", "churro_puffin"},
		{"churro", "cannoli"},
		{"biscuit", "biscuit_other"},
		{"biscuit_puffin", "biscuit"},
		{"donut", "donut_other"},
		{"donut_puffin", "donut"},
		{"athena", "ATHENA"},
	}

	for _, tc := range cases {
		t.Run(tc.board+"/"+tc.device, func(t *testing.T) {
			err := CheckBoard(SourceInfo{Device: tc.device}, tc.board)
			if !errors.Is(err, ErrWrongBoard) {
				t.Fatalf("CheckBoard(%q, %q) err = %v, want ErrWrongBoard", tc.device, tc.board, err)
			}
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("CheckBoard(%q, %q) err = %v, want ErrUnsupported", tc.device, tc.board, err)
			}
		})
	}
}

func TestCheckBoardWrongBoardAndErrors(t *testing.T) {
	t.Run("wrong board message", func(t *testing.T) {
		err := CheckBoard(SourceInfo{Device: "cronos"}, "athena")
		if !errors.Is(err, ErrWrongBoard) || !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrWrongBoard wrapping ErrUnsupported", err)
		}
		if !strings.Contains(err.Error(), "this file is for cronos; this is a athena") {
			t.Fatalf("unexpected mismatch message: %v", err)
		}
	})

	t.Run("unknown board", func(t *testing.T) {
		err := CheckBoard(SourceInfo{Device: "athena"}, "unknown_board")
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
		if errors.Is(err, ErrWrongBoard) {
			t.Fatalf("unknown board should not wrap ErrWrongBoard: %v", err)
		}
	})

	t.Run("empty board", func(t *testing.T) {
		err := CheckBoard(SourceInfo{Device: "athena"}, "")
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("missing device", func(t *testing.T) {
		err := CheckBoard(SourceInfo{}, "athena")
		if !errors.Is(err, ErrFormat) {
			t.Fatalf("err = %v, want ErrFormat", err)
		}
	})

	t.Run("hostile device string sanitized", func(t *testing.T) {
		bad := "evil\n\x1b[31m" + strings.Repeat("x", 200)
		err := CheckBoard(SourceInfo{Device: bad}, "athena")
		if !errors.Is(err, ErrWrongBoard) {
			t.Fatalf("err = %v, want ErrWrongBoard", err)
		}
		if strings.Contains(err.Error(), "\n") || strings.Contains(err.Error(), "\x1b") {
			t.Fatalf("error message leaked raw control characters: %q", err.Error())
		}
	})
}

// An update file names its target in its own metadata (pre-device) as well as in /system's
// build.prop. Both must be this board's (#866: an owner's update file for the unit's own model).
func TestCheckBoardUpdateTargetMustMatchToo(t *testing.T) {
	t.Run("both name this board", func(t *testing.T) {
		if err := CheckBoard(SourceInfo{Device: "cronos", OTADevice: "cronos"}, "cronos"); err != nil {
			t.Fatalf("CheckBoard: %v", err)
		}
	})

	t.Run("listed aliases on both sides", func(t *testing.T) {
		if err := CheckBoard(SourceInfo{Device: "biscuit", OTADevice: "biscuit_puffin"}, "biscuit"); err != nil {
			t.Fatalf("CheckBoard: %v", err)
		}
	})

	t.Run("update made for another model", func(t *testing.T) {
		err := CheckBoard(SourceInfo{Device: "cronos", OTADevice: "athena"}, "cronos")
		if !errors.Is(err, ErrWrongBoard) || !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrWrongBoard", err)
		}
		var bm *BoardMismatchError
		if !errors.As(err, &bm) || bm.Got != "athena" || bm.Want != "cronos" {
			t.Fatalf("err = %#v, want BoardMismatchError{Got: athena, Want: cronos}", err)
		}
		if !strings.Contains(err.Error(), "this file is for athena; this is a cronos") {
			t.Fatalf("unexpected message: %v", err)
		}
	})

	t.Run("system made for another model", func(t *testing.T) {
		err := CheckBoard(SourceInfo{Device: "athena", OTADevice: "cronos"}, "cronos")
		var bm *BoardMismatchError
		if !errors.As(err, &bm) || bm.Got != "athena" {
			t.Fatalf("err = %v, want BoardMismatchError{Got: athena}", err)
		}
	})

	t.Run("update target alone, no build.prop device", func(t *testing.T) {
		// OpenSystem falls back to pre-device for Device when /system has no device name.
		if err := CheckBoard(SourceInfo{Device: "cronos", OTADevice: "cronos"}, "athena"); !errors.Is(err, ErrWrongBoard) {
			t.Fatalf("err = %v, want ErrWrongBoard", err)
		}
	})
}

// An update file that names no target device is refused, however its build.prop reads.
func TestCheckBoardUpdateFileNeedsItsTarget(t *testing.T) {
	for _, kind := range []SourceKind{SourcePayloadZip, SourceBlockOTA, SourceFileZip} {
		info := SourceInfo{Kind: kind, Device: "cronos"}
		if err := CheckBoard(info, "cronos"); err == nil {
			t.Errorf("%s with no pre-device passed", kind)
		}
		info.OTADevice = "cronos"
		if err := CheckBoard(info, "cronos"); err != nil {
			t.Errorf("%s naming cronos: %v", kind, err)
		}
	}
}

// A backup carries no update metadata, so its build.prop alone decides; a missing build.prop
// device is refused either way.
func TestCheckBoardBackupsUseBuildPropAlone(t *testing.T) {
	if err := CheckBoard(SourceInfo{Kind: SourceRawExt4, Device: "cronos"}, "cronos"); err != nil {
		t.Errorf("backup image naming cronos: %v", err)
	}
	if err := CheckBoard(SourceInfo{Kind: SourceBlockOTA, OTADevice: "cronos"}, "cronos"); err == nil {
		t.Error("an update naming cronos with no build.prop device passed")
	}
}
