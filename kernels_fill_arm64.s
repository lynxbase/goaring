// SPDX-License-Identifier: Apache-2.0

//go:build !goaring_portable

#include "textflag.h"

// These write values of 32 bits for a Cursor.

DATA upTo8<>+0(SB)/8, $0x0000000100000000
DATA upTo8<>+8(SB)/8, $0x0000000300000002
DATA upTo8<>+16(SB)/8, $0x0000000500000004
DATA upTo8<>+24(SB)/8, $0x0000000700000006
GLOBL upTo8<>(SB), RODATA|NOPTR, $32

// func widenNEON(dst *uint32, a *uint16, blocks int, base uint32)
//
// The lower half of base is zero, so its upper half can go in between the values.
TEXT ·widenNEON(SB), NOSPLIT, $0-28
	MOVD  dst+0(FP), R0
	MOVD  a+8(FP), R1
	MOVD  blocks+16(FP), R2
	MOVWU base+24(FP), R3
	LSR   $16, R3, R3
	VDUP  R3, V6.H8

loop:
	VLD1.P 32(R1), [V4.H8, V5.H8]
	VZIP1  V6.H8, V4.H8, V0.H8
	VZIP2  V6.H8, V4.H8, V1.H8
	VZIP1  V6.H8, V5.H8, V2.H8
	VZIP2  V6.H8, V5.H8, V3.H8
	VST1.P [V0.H8, V1.H8, V2.H8, V3.H8], 64(R0)
	SUBS   $1, R2, R2
	BNE    loop
	RET

// func countUpNEON(dst *uint32, blocks int, v uint32)
TEXT ·countUpNEON(SB), NOSPLIT, $0-20
	MOVD  dst+0(FP), R0
	MOVD  blocks+8(FP), R2
	MOVWU v+16(FP), R3
	MOVD  $upTo8<>(SB), R4
	VLD1  (R4), [V0.S4, V1.S4]
	VDUP  R3, V4.S4
	VADD  V4.S4, V0.S4, V0.S4
	VADD  V4.S4, V1.S4, V1.S4
	VMOVI $8, V4.B16
	VUSHR $24, V4.S4, V4.S4
	VADD  V4.S4, V0.S4, V2.S4
	VADD  V4.S4, V1.S4, V3.S4
	VADD  V4.S4, V4.S4, V4.S4

loop:
	VST1.P [V0.S4, V1.S4, V2.S4, V3.S4], 64(R0)
	VADD   V4.S4, V0.S4, V0.S4
	VADD   V4.S4, V1.S4, V1.S4
	VADD   V4.S4, V2.S4, V2.S4
	VADD   V4.S4, V3.S4, V3.S4
	SUBS   $1, R2, R2
	BNE    loop
	RET

// func fillRunsNEON(dst *uint32, room int, rs *run, n int, base uint32) (k, i int)
//
// Eight values are written at a time, and the next run goes over what was too much.
// It stops when there might not be room for that.
TEXT ·fillRunsNEON(SB), NOSPLIT, $0-56
	MOVD  dst+0(FP), R0
	MOVD  room+8(FP), R1
	MOVD  rs+16(FP), R2
	MOVD  n+24(FP), R3
	CMP   $8, R1
	BLO   done
	MOVWU base+32(FP), R4
	ADD   R1<<2, R0, R1
	SUB   $32, R1, R1     // where a run may end at most
	ADD   R3<<2, R2, R3
	MOVD  $upTo8<>(SB), R5
	VLD1  (R5), [V4.S4, V5.S4]
	VMOVI $8, V6.B16
	VUSHR $24, V6.S4, V6.S4

loop:
	CMP   R3, R2
	BEQ   done
	MOVHU 2(R2), R6
	MOVHU (R2), R7
	ADD   $1, R6, R6
	ADD   R6<<2, R0, R6   // the end of this run in dst
	CMP   R1, R6
	BHI   done
	ORR   R4, R7, R7
	ADD   $4, R2, R2
	VDUP  R7, V1.S4
	VADD  V1.S4, V4.S4, V0.S4
	VADD  V1.S4, V5.S4, V1.S4

run:
	VST1.P [V0.S4, V1.S4], 32(R0)
	VADD   V6.S4, V0.S4, V0.S4
	VADD   V6.S4, V1.S4, V1.S4
	CMP    R6, R0
	BLO    run
	MOVD   R6, R0
	B      loop

done:
	MOVD dst+0(FP), R1
	SUB  R1, R0, R0
	LSR  $2, R0, R0
	MOVD R0, k+40(FP)
	MOVD rs+16(FP), R1
	SUB  R1, R2, R2
	LSR  $2, R2, R2
	MOVD R2, i+48(FP)
	RET

// PUT writes the value of the first bit in R6, whose bits are in reverse, and shifts
// that bit out. R7 is one less than the value of what is then the first.
#define PUT(OFFSET) \
	CLZ  R6, R8        \
	ADD  $1, R8, R8    \
	LSL  R8, R6, R6    \
	ADD  R8, R7, R7    \
	MOVW R7, OFFSET(R0)

// BYTE writes the values of the bits that byte I of R6 has set. LOW is the lower
// half of the value of its first bit, eight times, and is moved to the next word.
#define BYTE(I, LOW) \
	UBFX  $(8*I), R6, $8, R7     \
	FMOVD (R10)(R7<<3), F0       \
	MOVBU (R11)(R7), R7          \
	VUADDW V0.B8, LOW.H8, V0.H8  \
	VZIP1 V25.H8, V0.H8, V1.H8   \
	VZIP2 V25.H8, V0.H8, V2.H8   \
	VST1  [V1.H8, V2.H8], (R0)   \
	ADD   R7, R0, R0             \
	VADD  V24.H8, LOW.H8, LOW.H8

// func fillWordsNEON(dst *uint32, room int, w *words, from int, base uint32) (k, to int)
//
// A word with up to eight bits has them listed one by one, always as if there were
// eight. In a fuller one, each byte is looked up in byteBits.
TEXT ·fillWordsNEON(SB), NOSPLIT, $0-56
	MOVD  dst+0(FP), R0
	MOVD  room+8(FP), R1
	MOVD  w+16(FP), R2
	MOVD  from+24(FP), R4
	MOVWU base+32(FP), R5
	ADD   $8192, R2, R3
	ADD   R4<<3, R2, R2
	CMP   $8, R1
	BLO   done
	ADD   R1<<2, R0, R1
	SUB   $32, R1, R1         // eight values can be written from here at most
	ADD   R4<<6, R5, R5       // the value of the first bit of the word
	MOVD  $·byteBits(SB), R10
	MOVD  $·byteBitsLen(SB), R11
	LSR   $16, R5, R6
	VDUP  R6, V25.H8
	VDUP  R5, V16.H8
	VMOVI $8, V0.B16
	VUSHR $8, V0.H8, V0.H8
	VADD  V0.H8, V16.H8, V17.H8
	VADD  V0.H8, V17.H8, V18.H8
	VADD  V0.H8, V18.H8, V19.H8
	VADD  V0.H8, V19.H8, V20.H8
	VADD  V0.H8, V20.H8, V21.H8
	VADD  V0.H8, V21.H8, V22.H8
	VADD  V0.H8, V22.H8, V23.H8
	VSHL  $3, V0.H8, V24.H8

loop:
	CMP     R3, R2
	BEQ     done
	MOVD    (R2), R6
	FMOVD   R6, F0
	VCNT    V0.B8, V0.B8
	VUADDLV V0.B8, V0
	FMOVD   F0, R9
	ADD     R9<<2, R0, R12    // the end of this word in dst
	CMP     R1, R12
	BHI     done
	ADD     $8, R2, R2
	CMP     $8, R9
	BHI     full
	CBZ     R6, next
	RBIT    R6, R6
	SUB     $1, R5, R7
	PUT(0)
	PUT(4)
	PUT(8)
	PUT(12)
	PUT(16)
	PUT(20)
	PUT(24)
	PUT(28)
	MOVD    R12, R0

next:
	ADD  $64, R5, R5
	VADD V24.H8, V16.H8, V16.H8
	VADD V24.H8, V17.H8, V17.H8
	VADD V24.H8, V18.H8, V18.H8
	VADD V24.H8, V19.H8, V19.H8
	VADD V24.H8, V20.H8, V20.H8
	VADD V24.H8, V21.H8, V21.H8
	VADD V24.H8, V22.H8, V22.H8
	VADD V24.H8, V23.H8, V23.H8
	B    loop

full:
	BYTE(0, V16)
	BYTE(1, V17)
	BYTE(2, V18)
	BYTE(3, V19)
	BYTE(4, V20)
	BYTE(5, V21)
	BYTE(6, V22)
	BYTE(7, V23)
	ADD  $64, R5, R5
	B    loop

done:
	MOVD dst+0(FP), R1
	SUB  R1, R0, R0
	LSR  $2, R0, R0
	MOVD R0, k+40(FP)
	MOVD w+16(FP), R1
	SUB  R1, R2, R2
	LSR  $3, R2, R2
	MOVD R2, to+48(FP)
	RET
