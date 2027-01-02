//go:build arm && !noasm

#include "textflag.h"

// Go's 32-bit ARM assembler knows no NEON, so the vector instructions are words, each with what it is
// beside it. To check them, let a disassembler say what they are:
//
//	go test -c ./internal/lib/vec    # GOARCH=arm GOARM=7
//	llvm-objdump -d --triple=armv7a --mattr=+neon --disassemble-symbols=<package path>.dotNEON.abi0 vec.test
//
// The target is a Cortex-A53, which does not reorder: four independent sums, so that no
// multiply-accumulate waits for the one before it.

// func dotNEON(a, b *float32, n int) float32
//
// n is a multiple of 16 and at least 16.
TEXT ·dotNEON(SB), NOSPLIT, $0-16
	MOVW	a+0(FP), R0
	MOVW	b+4(FP), R1
	MOVW	n+8(FP), R2

	WORD	$0xf2800050 // vmov.i32 q0, #0
	WORD	$0xf2802050 // vmov.i32 q1, #0
	WORD	$0xf2804050 // vmov.i32 q2, #0
	WORD	$0xf2806050 // vmov.i32 q3, #0

sixteen:
	WORD	$0xf460028d // vld1.32 {d16-d19}, [r0]!
	WORD	$0xf461428d // vld1.32 {d20-d23}, [r1]!
	WORD	$0xf2000df4 // vmla.f32 q0, q8, q10
	WORD	$0xf2022df6 // vmla.f32 q1, q9, q11
	WORD	$0xf460828d // vld1.32 {d24-d27}, [r0]!
	WORD	$0xf461c28d // vld1.32 {d28-d31}, [r1]!
	WORD	$0xf2084dfc // vmla.f32 q2, q12, q14
	WORD	$0xf20a6dfe // vmla.f32 q3, q13, q15
	SUB.S	$16, R2
	BNE	sixteen

	WORD	$0xf2000d42 // vadd.f32 q0, q0, q1
	WORD	$0xf2044d46 // vadd.f32 q2, q2, q3
	WORD	$0xf2000d44 // vadd.f32 q0, q0, q2
	WORD	$0xf2000d01 // vadd.f32 d0, d0, d1
	WORD	$0xf3000d00 // vpadd.f32 d0, d0, d0
	MOVF	F0, ret+12(FP)
	RET

// func axpyNEON(dst, x *float32, n int, gain float32)
//
// n is a multiple of 8 and at least 8.
TEXT ·axpyNEON(SB), NOSPLIT, $0-16
	MOVW	dst+0(FP), R0
	MOVW	x+4(FP), R1
	MOVW	n+8(FP), R2
	MOVF	gain+12(FP), F0
	WORD	$0xf3b40c40 // vdup.32 q0, d0[0]

eight:
	WORD	$0xf460028f // vld1.32 {d16-d19}, [r0]
	WORD	$0xf461428d // vld1.32 {d20-d23}, [r1]!
	WORD	$0xf2440dd0 // vmla.f32 q8, q10, q0
	WORD	$0xf2462dd0 // vmla.f32 q9, q11, q0
	WORD	$0xf440028d // vst1.32 {d16-d19}, [r0]!
	SUB.S	$8, R2
	BNE	eight
	RET
