//go:build arm && !noasm

#include "textflag.h"

// func dotARM(x, w *int32, n int) int32
//
// Sum of x[i]*w[i] for i in 0..n-1, wrapping modulo 2^32.
// Four independent accumulators and four elements per iteration cover the
// multiply-accumulate latency on in-order ARM cores (Cortex-A9/A35/A53).
// Fixed offsets in the main loop avoid post-indexed base-register hazards on dual-issue pipelines;
// baseline ARMv5+ instructions only, no R10 (g), R11 (REGTMP), or R14 (LR).
TEXT ·dotARM(SB), NOSPLIT, $0-16
	MOVW	x+0(FP), R0
	MOVW	w+4(FP), R1
	MOVW	n+8(FP), R2

	MOVW	$0, R4		// a0
	MOVW	$0, R5		// a1
	MOVW	$0, R6		// a2
	MOVW	$0, R7		// a3

four:
	CMP	$4, R2
	BLT	one

	MOVW	0(R0), R3
	MOVW	0(R1), R8
	MOVW	4(R0), R9
	MOVW	4(R1), R12
	MULA	R3, R8, R4, R4
	MULA	R9, R12, R5, R5

	MOVW	8(R0), R3
	MOVW	8(R1), R8
	MOVW	12(R0), R9
	MOVW	12(R1), R12
	MULA	R3, R8, R6, R6
	MULA	R9, R12, R7, R7

	ADD	$16, R0
	ADD	$16, R1
	SUB	$4, R2
	B	four

one:
	CMP	$0, R2
	BLE	fold

	MOVW.P	4(R0), R3
	MOVW.P	4(R1), R8
	MULA	R3, R8, R4, R4
	SUB	$1, R2
	B	one

fold:
	ADD	R5, R4
	ADD	R6, R4
	ADD	R7, R4
	MOVW	R4, ret+12(FP)
	RET
