/* techo5-vdec: Annex-B access-unit splitter, SPS crop reader, MM21 de-tiler and MD5. Pure C, no vendor code,
 * so it builds on the host too (test_stream.c). */
#ifndef STREAM_H
#define STREAM_H
#include <stddef.h>
#include <stdint.h>

struct au {
	size_t off; /* offset of the first start code of the AU (its leading zero byte included) */
	size_t len;
	unsigned nvcl; /* slice NAL units in the AU */
};

/* Offset of the first slice NAL's start code, or -1. */
long stream_first_vcl(const uint8_t *d, size_t n, int hevc);

/* Split an Annex-B stream into access units. An AU starts at an AUD, at SPS/PPS/VPS/SEI/prefix NALs that
 * follow a slice, or at a slice with first_mb_in_slice == 0 (H.264) / first_slice_segment_in_pic_flag (HEVC)
 * that follows a slice. EOS/EOB/filler/suffix SEI stay with the AU they follow. Fills at most max entries
 * and returns the total number of AUs found (call with out == NULL, max == 0 to count). */
size_t stream_split(const uint8_t *d, size_t n, int hevc, struct au *out, size_t max);

/* Picture geometry from the first SPS: coded size and the cropping rectangle in luma samples. */
struct spsinfo {
	int found;                 /* an SPS NAL unit was present */
	int ok;                    /* ... and parsed completely with sane numbers */
	unsigned bit_depth, chroma; /* luma bit depth, chroma_format_idc */
	unsigned coded_w, coded_h; /* before cropping */
	unsigned x0, y0, w, h;     /* cropped picture rectangle (4:2:0 crop units applied) */
};
int stream_sps(const uint8_t *d, size_t n, int hevc, struct spsinfo *s);

/* De-tile an MM21 frame (16x32 luma tiles, then at uv_off 16x16 interleaved-UV tiles, bufw bytes per tile
 * row of the buffer) into packed NV12 of the rectangle x0,y0,w,h (all even). dst gets w*h luma bytes, then
 * w*(h/2) UV bytes. */
void mm21_to_nv12(const uint8_t *src, uint32_t bufw, uint32_t uv_off, uint32_t x0, uint32_t y0, uint32_t w,
		  uint32_t h, uint8_t *dst);

/* The same result, faster (tile by tile, 16-byte copies); for an x0 that is not a multiple of 16 it is the
 * function above. */
void mm21_to_nv12_fast(const uint8_t *src, uint32_t bufw, uint32_t uv_off, uint32_t x0, uint32_t y0, uint32_t w,
		       uint32_t h, uint8_t *dst);

/* The same frame at half size (a player showing it at half its size or less): luma by 2x2 box average, (a + b + c +
 * d + 2) >> 2, and each of Cb and Cr likewise over 2x2 of its own samples, so the output is NV12 of ow x oh with
 * chroma of ow/2 x oh/2, (ow, oh) = mm21_half_size(w, h): half, rounded down to even (an odd edge of the crop is
 * dropped). dst gets ow*oh luma bytes, then ow*(oh/2) UV bytes. x0 and y0 even (the fast case: x0 a multiple of 16,
 * y0 a multiple of 4). */
void mm21_half_size(uint32_t w, uint32_t h, uint32_t *ow, uint32_t *oh);
int mm21_to_nv12_half(const uint8_t *src, uint32_t bufw, uint32_t uv_off, uint32_t x0, uint32_t y0, uint32_t w,
		      uint32_t h, uint8_t *dst); /* 0, or -1 when the unaligned fallback cannot get its staging memory (dst unwritten) */
/* The rule for halving: a picture of cw x ch shown in a destination of dw x dh is halved when its half (mm21_half_size,
 * not zero) is at least the destination in both directions: the halved frame is only ever scaled down. Once halved it is not
 * halved again. echod's video session, which knows the destination, decides per stream. */
int mm21_should_halve(uint32_t cw, uint32_t ch, uint32_t dw, uint32_t dh);

struct md5 { uint32_t a, b, c, d; uint64_t n; uint8_t buf[64]; };
void md5_init(struct md5 *m);
void md5_update(struct md5 *m, const void *p, size_t len);
void md5_hex(struct md5 *m, char out[33]);

#endif
