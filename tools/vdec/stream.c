/* techo5-vdec: Annex-B access-unit splitter, SPS crop reader, MM21 de-tiler and MD5 (see stream.h). */
#include <stdlib.h>
#include <string.h>
#include "stream.h"
#ifdef __ARM_NEON
#include <arm_neon.h>
#endif

/* ------------------------------------------------------------------ NAL walk */
/* Next start code at or after pos. Returns the offset of the 00 00 01 and sets *hdr to the NAL header byte. */
static int next_nal(const uint8_t *d, size_t n, size_t pos, size_t *sc, size_t *hdr)
{
	for (size_t i = pos; i + 3 < n; i++)
		if (d[i + 2] > 1)
			i += 2;
		else if (d[i] == 0 && d[i + 1] == 0 && d[i + 2] == 1) {
			*sc = i;
			*hdr = i + 3;
			return 1;
		}
	return 0;
}

enum { K_TAIL, K_VCL, K_VCL_FIRST, K_AUSTART };

static int classify(const uint8_t *d, size_t n, size_t hdr, int hevc, unsigned *type)
{
	if (hdr >= n)
		return K_TAIL;
	if (!hevc) {
		unsigned t = d[hdr] & 0x1f;
		*type = t;
		if (t >= 1 && t <= 5)
			return hdr + 1 < n && (d[hdr + 1] & 0x80) ? K_VCL_FIRST : K_VCL; /* first_mb_in_slice == 0 */
		if (t == 6 || (t >= 7 && t <= 9) || (t >= 14 && t <= 18))
			return K_AUSTART;
		return K_TAIL;
	}
	unsigned t = (d[hdr] >> 1) & 0x3f;
	*type = t;
	if (t <= 31)
		return hdr + 2 < n && (d[hdr + 2] & 0x80) ? K_VCL_FIRST : K_VCL; /* first_slice_segment_in_pic_flag */
	if ((t >= 32 && t <= 35) || t == 39 || (t >= 41 && t <= 44) || (t >= 48 && t <= 55))
		return K_AUSTART;
	return K_TAIL;
}

long stream_first_vcl(const uint8_t *d, size_t n, int hevc)
{
	size_t sc, hdr, pos = 0;
	unsigned t;
	while (next_nal(d, n, pos, &sc, &hdr)) {
		int k = classify(d, n, hdr, hevc, &t);
		if (k == K_VCL || k == K_VCL_FIRST)
			return (long)(sc > 0 && d[sc - 1] == 0 ? sc - 1 : sc);
		pos = hdr;
	}
	return -1;
}

size_t stream_split(const uint8_t *d, size_t n, int hevc, struct au *out, size_t max)
{
	size_t sc, hdr, pos = 0, cnt = 0, cur_start = 0;
	int have_au = 0, cur_vcl = 0;
	unsigned t, nvcl = 0;
	while (next_nal(d, n, pos, &sc, &hdr)) {
		size_t start = sc > 0 && d[sc - 1] == 0 ? sc - 1 : sc;
		int k = classify(d, n, hdr, hevc, &t);
		int begins = (k == K_AUSTART || k == K_VCL_FIRST) && cur_vcl;
		if (!have_au) {
			have_au = 1;
			cur_start = start;
		} else if (begins) {
			if (out && cnt < max) {
				out[cnt].off = cur_start;
				out[cnt].len = start - cur_start;
				out[cnt].nvcl = nvcl;
			}
			cnt++;
			cur_start = start;
			cur_vcl = 0;
			nvcl = 0;
		}
		if (k == K_VCL || k == K_VCL_FIRST) {
			cur_vcl = 1;
			nvcl++;
		}
		pos = hdr;
	}
	if (have_au && cur_vcl) {
		if (out && cnt < max) {
			out[cnt].off = cur_start;
			out[cnt].len = n - cur_start;
			out[cnt].nvcl = nvcl;
		}
		cnt++;
	}
	return cnt;
}

/* ------------------------------------------------------------------ SPS */
struct br { const uint8_t *p; size_t nbits, pos; int err; }; /* err: read past the end or a bad code */

static unsigned getbit(struct br *b)
{
	if (b->pos >= b->nbits) {
		b->err = 1;
		return 0;
	}
	unsigned v = (b->p[b->pos >> 3] >> (7 - (b->pos & 7))) & 1;
	b->pos++;
	return v;
}
static unsigned getbits(struct br *b, int n)
{
	unsigned v = 0;
	while (n-- > 0)
		v = (v << 1) | getbit(b);
	return v;
}
static unsigned ue(struct br *b)
{
	int z = 0;
	while (!getbit(b)) {
		if (b->err || ++z > 31) { /* more than 31 leading zeros is not a valid 32-bit code */
			b->err = 1;
			return 0;
		}
	}
	return z ? ((1u << z) - 1) + getbits(b, z) : 0;
}
static int se(struct br *b)
{
	unsigned v = ue(b);
	return v & 1 ? (int)((v + 1) >> 1) : -(int)(v >> 1);
}

/* Copies the NAL payload without emulation-prevention bytes; returns its length in bytes. */
static size_t unescape(const uint8_t *s, size_t n, uint8_t *o, size_t omax)
{
	size_t k = 0;
	int zeros = 0;
	for (size_t i = 0; i < n && k < omax; i++) {
		if (zeros >= 2 && s[i] == 3) {
			zeros = 0;
			continue;
		}
		zeros = s[i] == 0 ? zeros + 1 : 0;
		o[k++] = s[i];
	}
	return k;
}

static void skip_scaling_list(struct br *b, int size)
{
	int last = 8, next = 8;
	for (int j = 0; j < size; j++) {
		if (next) {
			next = (last + se(b) + 256) % 256;
		}
		last = next ? next : last;
	}
}

/* Crop in 64-bit; every crop value, and their sum, must stay below the coded size. Sizes are limited to 16384. */
static int set_crop(struct br *b, struct spsinfo *s, uint64_t cw, uint64_t ch, uint64_t cl, uint64_t cr, uint64_t ct,
		    uint64_t cb, uint64_t ux, uint64_t uy)
{
	if (b->err || !cw || !ch || cw > 16384 || ch > 16384)
		return 0;
	if (cl * ux >= cw || cr * ux >= cw || ct * uy >= ch || cb * uy >= ch || (cl + cr) * ux >= cw || (ct + cb) * uy >= ch)
		return 0;
	s->coded_w = (unsigned)cw;
	s->coded_h = (unsigned)ch;
	s->x0 = (unsigned)(cl * ux);
	s->y0 = (unsigned)(ct * uy);
	s->w = (unsigned)(cw - (cl + cr) * ux);
	s->h = (unsigned)(ch - (ct + cb) * uy);
	return 1;
}

static int sps_h264(struct br *b, struct spsinfo *s)
{
	unsigned profile = getbits(b, 8);
	getbits(b, 16); /* constraint flags + level */
	ue(b);
	unsigned chroma = 1, sep = 0;
	s->bit_depth = 8;
	if (profile == 100 || profile == 110 || profile == 122 || profile == 244 || profile == 44 || profile == 83 ||
	    profile == 86 || profile == 118 || profile == 128 || profile == 138 || profile == 139 || profile == 134 ||
	    profile == 135) {
		chroma = ue(b);
		if (chroma == 3)
			sep = getbit(b);
		s->bit_depth = ue(b) + 8;
		ue(b);
		getbit(b);
		if (getbit(b))
			for (int i = 0; i < (chroma != 3 ? 8 : 12); i++)
				if (getbit(b))
					skip_scaling_list(b, i < 6 ? 16 : 64);
	}
	ue(b); /* log2_max_frame_num_minus4 */
	unsigned poc = ue(b);
	if (poc == 0)
		ue(b);
	else if (poc == 1) {
		getbit(b);
		se(b);
		se(b);
		unsigned num = ue(b);
		for (unsigned i = 0; i < num && i < 256; i++)
			se(b);
	}
	ue(b); /* max_num_ref_frames */
	getbit(b);
	uint64_t wmb = (uint64_t)ue(b) + 1, hmu = (uint64_t)ue(b) + 1;
	unsigned frame_mbs_only = getbit(b);
	if (!frame_mbs_only)
		getbit(b);
	getbit(b);
	uint64_t cl = 0, cr = 0, ct = 0, cb = 0;
	if (getbit(b)) {
		cl = ue(b);
		cr = ue(b);
		ct = ue(b);
		cb = ue(b);
	}
	s->chroma = chroma;
	uint64_t fm = 2 - frame_mbs_only, cux = 1, cuy = fm;
	if (sep == 0 && chroma == 1)
		cux = 2, cuy = 2 * fm;
	else if (sep == 0 && chroma == 2)
		cux = 2, cuy = fm;
	return set_crop(b, s, wmb * 16, hmu * 16 * fm, cl, cr, ct, cb, cux, cuy);
}

static int sps_hevc(struct br *b, struct spsinfo *s)
{
	getbits(b, 4);
	unsigned maxsub = getbits(b, 3);
	getbit(b);
	/* profile_tier_level(1, maxsub) */
	getbits(b, 8);
	getbits(b, 32);
	getbits(b, 16);
	getbits(b, 32);
	getbits(b, 8); /* general_level_idc: 88 bits of profile data in total, then 8 of level */
	unsigned pp[8] = { 0 }, lp[8] = { 0 };
	for (unsigned i = 0; i < maxsub; i++) {
		pp[i] = getbit(b);
		lp[i] = getbit(b);
	}
	if (maxsub > 0)
		for (unsigned i = maxsub; i < 8; i++)
			getbits(b, 2);
	for (unsigned i = 0; i < maxsub; i++) {
		if (pp[i]) {
			getbits(b, 32);
			getbits(b, 32);
			getbits(b, 24);
		}
		if (lp[i])
			getbits(b, 8);
	}
	ue(b); /* sps id */
	unsigned chroma = ue(b);
	if (chroma == 3)
		getbit(b);
	uint64_t cw = ue(b), ch = ue(b);
	uint64_t cl = 0, cr = 0, ct = 0, cb = 0;
	if (getbit(b)) {
		cl = ue(b);
		cr = ue(b);
		ct = ue(b);
		cb = ue(b);
	}
	s->chroma = chroma;
	s->bit_depth = ue(b) + 8;
	ue(b);
	uint64_t sw = chroma == 1 || chroma == 2 ? 2 : 1, sh = chroma == 1 ? 2 : 1;
	return set_crop(b, s, cw, ch, cl, cr, ct, cb, sw, sh);
}

int stream_sps(const uint8_t *d, size_t n, int hevc, struct spsinfo *s)
{
	size_t sc, hdr, pos = 0;
	memset(s, 0, sizeof(*s));
	while (next_nal(d, n, pos, &sc, &hdr)) {
		pos = hdr;
		if (hdr >= n)
			break;
		unsigned t = hevc ? (d[hdr] >> 1) & 0x3f : d[hdr] & 0x1f;
		if (t != (hevc ? 33u : 7u))
			continue;
		size_t nxt, nh, end = n;
		if (next_nal(d, n, hdr, &nxt, &nh))
			end = nxt;
		uint8_t rbsp[1024];
		size_t skip = hevc ? 2 : 1;
		if (end <= hdr + skip) {
			s->found = 1;
			return 0;
		}
		size_t len = unescape(d + hdr + skip, end - hdr - skip, rbsp, sizeof(rbsp));
		struct br b = { rbsp, len * 8, 0, 0 };
		s->found = 1;
		s->ok = hevc ? sps_hevc(&b, s) : sps_h264(&b, s);
		if (b.err)
			s->ok = 0; /* read past the end of the SPS: never trust the numbers */
		return s->ok;
	}
	return 0;
}

/* ------------------------------------------------------------------ MM21 */
void mm21_to_nv12(const uint8_t *src, uint32_t bufw, uint32_t uv_off, uint32_t x0, uint32_t y0, uint32_t w,
		  uint32_t h, uint8_t *dst)
{
	uint32_t tiles_x = bufw / 16;
	for (uint32_t y = 0; y < h; y++) {
		uint32_t sy = y0 + y;
		const uint8_t *row = src + (size_t)(sy / 32) * tiles_x * 512 + (sy % 32) * 16;
		for (uint32_t x = 0; x < w;) {
			uint32_t sx = x0 + x, n = 16 - sx % 16;
			if (n > w - x)
				n = w - x;
			memcpy(dst, row + (size_t)(sx / 16) * 512 + sx % 16, n);
			dst += n;
			x += n;
		}
	}
	for (uint32_t y = 0; y < h / 2; y++) {
		uint32_t sy = y0 / 2 + y;
		const uint8_t *row = src + uv_off + (size_t)(sy / 16) * tiles_x * 256 + (sy % 16) * 16;
		for (uint32_t x = 0; x < w;) {
			uint32_t sx = x0 + x, n = 16 - sx % 16;
			if (n > w - x)
				n = w - x;
			memcpy(dst, row + (size_t)(sx / 16) * 256 + sx % 16, n);
			dst += n;
			x += n;
		}
	}
}

/* The same, a tile at a time: each tile's rows are one run of memory read in order, a row of it a 16-byte copy
 * (a vector load and store), and the destination written down the tile's column. For x0 a multiple of 16 (the
 * crop usually is: 0); other x0 take mm21_to_nv12's per-row path. */
static void detile_plane(const uint8_t *src, uint32_t tiles_x, uint32_t th, uint32_t x0, uint32_t y0, uint32_t w,
			 uint32_t h, uint8_t *dst)
{
	uint32_t tile_bytes = 16 * th;
	for (uint32_t ty = y0 / th; ty * th < y0 + h; ty++) {
		uint32_t r0 = ty * th < y0 ? y0 - ty * th : 0;
		uint32_t r1 = (ty + 1) * th > y0 + h ? y0 + h - ty * th : th;
		const uint8_t *trow = src + (size_t)ty * tiles_x * tile_bytes;
		uint8_t *drow = dst + (size_t)(ty * th + r0 - y0) * w;
		for (uint32_t tx = x0 / 16; tx * 16 < x0 + w; tx++) {
			const uint8_t *t = trow + (size_t)tx * tile_bytes + r0 * 16;
			uint8_t *d = drow + (tx * 16 - x0);
			uint32_t n = x0 + w - tx * 16;
			if (n >= 16) {
				for (uint32_t r = r0; r < r1; r++, t += 16, d += w)
					memcpy(d, t, 16);
			} else {
				for (uint32_t r = r0; r < r1; r++, t += 16, d += w)
					memcpy(d, t, n);
			}
		}
	}
}

void mm21_to_nv12_fast(const uint8_t *src, uint32_t bufw, uint32_t uv_off, uint32_t x0, uint32_t y0, uint32_t w,
		       uint32_t h, uint8_t *dst)
{
	if (x0 % 16) {
		mm21_to_nv12(src, bufw, uv_off, x0, y0, w, h, dst);
		return;
	}
	detile_plane(src, bufw / 16, 32, x0, y0, w, h, dst);
	detile_plane(src + uv_off, bufw / 16, 16, x0, y0 / 2, w, h / 2, dst + (size_t)w * h);
}

/* ------------------------------------------------------------------ 2:1 downscale while de-tiling */
void mm21_half_size(uint32_t w, uint32_t h, uint32_t *ow, uint32_t *oh)
{
	*ow = w / 4 * 2; /* half of w, rounded down to even: NV12 wants an even size */
	*oh = h / 4 * 2;
}

int mm21_should_halve(uint32_t cw, uint32_t ch, uint32_t dw, uint32_t dh)
{
	uint32_t ow, oh;
	mm21_half_size(cw, ch, &ow, &oh);
	return dw && dh && ow && oh && (uint64_t)ow >= dw && (uint64_t)oh >= dh;
}

/* One plane, halved. The plane is tiles of 16 bytes by th rows; x0 (bytes) is a multiple of 16, y0 even. Every
 * output row of ow bytes averages two source rows y0 + 2j and +1, and `unit` bytes (1 for luma, 2 for an
 * interleaved Cb Cr pair) against the `unit` bytes after them: out = (a + b + c + d + 2) >> 2, the sums in 16
 * bits, so the compiler's vector code is a widening add, a pairwise add and a narrowing shift. */
static void half_plane(const uint8_t *src, uint32_t tiles_x, uint32_t th, uint32_t x0, uint32_t y0, uint32_t ow,
		       uint32_t oh, int unit, uint8_t *dst)
{
	uint32_t tile_bytes = 16 * th, sw = ow * 2; /* source bytes across */
	for (uint32_t ty = y0 / th; ty * th < y0 + oh * 2; ty++) {
		uint32_t r0 = ty * th < y0 ? y0 - ty * th : 0;
		uint32_t r1 = (ty + 1) * th > y0 + oh * 2 ? y0 + oh * 2 - ty * th : th;
		const uint8_t *trow = src + (size_t)ty * tiles_x * tile_bytes;
		uint8_t *drow = dst + (size_t)((ty * th + r0 - y0) / 2) * ow;
		for (uint32_t tx = x0 / 16; tx * 16 < x0 + sw; tx++) {
			const uint8_t *t = trow + (size_t)tx * tile_bytes + r0 * 16;
			uint8_t *d = drow + (tx * 16 - x0) / 2;
			uint32_t n = (x0 + sw - tx * 16 > 16 ? 16 : x0 + sw - tx * 16) / 2; /* output bytes of this tile */
			for (uint32_t r = r0; r < r1; r += 2, t += 32, d += ow) {
				uint8_t o[8];
#ifdef __ARM_NEON
				/* two 16-byte rows; widen and add the pairs, add the rows, shift with rounding: (sum + 2) >> 2.
				 * For Cb Cr a pair is a 32-bit lane [Cb, Cr] of 16-bit sums (each at most 1020, so the lanes
				 * add without a carry between the halves): pairwise-add the lanes, the same shift. */
				uint8x16_t ra = vld1q_u8(t), rb = vld1q_u8(t + 16);
				uint8x8_t res;
				if (unit == 1) {
					res = vrshrn_n_u16(vaddq_u16(vpaddlq_u8(ra), vpaddlq_u8(rb)), 2);
				} else {
					uint16x8_t lo = vaddl_u8(vget_low_u8(ra), vget_low_u8(rb));
					uint16x8_t hi = vaddl_u8(vget_high_u8(ra), vget_high_u8(rb));
					uint32x2_t pl = vpadd_u32(vget_low_u32(vreinterpretq_u32_u16(lo)), vget_high_u32(vreinterpretq_u32_u16(lo)));
					uint32x2_t ph = vpadd_u32(vget_low_u32(vreinterpretq_u32_u16(hi)), vget_high_u32(vreinterpretq_u32_u16(hi)));
					res = vrshrn_n_u16(vreinterpretq_u16_u32(vcombine_u32(pl, ph)), 2);
				}
				if (n == 8) {
					vst1_u8(d, res);
					continue;
				}
				vst1_u8(o, res);
#else
				if (unit == 1) {
					for (int k = 0; k < 8; k++)
						o[k] = (uint8_t)(((uint16_t)t[2 * k] + t[2 * k + 1] + t[16 + 2 * k] + t[16 + 2 * k + 1] + 2) >> 2);
				} else {
					for (int k = 0; k < 4; k++)
						for (int c = 0; c < 2; c++)
							o[2 * k + c] = (uint8_t)(((uint16_t)t[4 * k + c] + t[4 * k + 2 + c] + t[16 + 4 * k + c] +
										  t[16 + 4 * k + 2 + c] + 2) >> 2);
				}
#endif
				memcpy(d, o, n);
			}
		}
	}
}

int mm21_to_nv12_half(const uint8_t *src, uint32_t bufw, uint32_t uv_off, uint32_t x0, uint32_t y0, uint32_t w,
		      uint32_t h, uint8_t *dst)
{
	uint32_t ow, oh;
	mm21_half_size(w, h, &ow, &oh);
	if (x0 % 16 || y0 % 4) { /* not tile-aligned (y0 % 4: chroma row pairs must not cross a 16-row tile): de-tile whole, then average */
		uint8_t *t = malloc((size_t)w * h * 3 / 2);
		if (!t)
			return -1;
		mm21_to_nv12(src, bufw, uv_off, x0, y0, w, h, t);
		for (uint32_t j = 0; j < oh; j++)
			for (uint32_t i = 0; i < ow; i++) {
				const uint8_t *p = t + (size_t)2 * j * w + 2 * i;
				dst[(size_t)j * ow + i] = (p[0] + p[1] + p[w] + p[w + 1] + 2) >> 2;
			}
		for (uint32_t j = 0; j < oh / 2; j++)
			for (uint32_t i = 0; i < ow / 2; i++)
				for (int c = 0; c < 2; c++) {
					const uint8_t *p = t + (size_t)w * h + (size_t)2 * j * w + 4 * i + c;
					dst[(size_t)ow * oh + (size_t)j * ow + 2 * i + c] = (p[0] + p[2] + p[w] + p[w + 2] + 2) >> 2;
				}
		free(t);
		return 0;
	}
	half_plane(src, bufw / 16, 32, x0, y0, ow, oh, 1, dst);
	half_plane(src + uv_off, bufw / 16, 16, x0, y0 / 2, ow, oh / 2, 2, dst + (size_t)ow * oh);
	return 0;
}

/* ------------------------------------------------------------------ MD5 (RFC 1321) */
static const uint32_t K[64] = {
	0xd76aa478, 0xe8c7b756, 0x242070db, 0xc1bdceee, 0xf57c0faf, 0x4787c62a, 0xa8304613, 0xfd469501,
	0x698098d8, 0x8b44f7af, 0xffff5bb1, 0x895cd7be, 0x6b901122, 0xfd987193, 0xa679438e, 0x49b40821,
	0xf61e2562, 0xc040b340, 0x265e5a51, 0xe9b6c7aa, 0xd62f105d, 0x02441453, 0xd8a1e681, 0xe7d3fbc8,
	0x21e1cde6, 0xc33707d6, 0xf4d50d87, 0x455a14ed, 0xa9e3e905, 0xfcefa3f8, 0x676f02d9, 0x8d2a4c8a,
	0xfffa3942, 0x8771f681, 0x6d9d6122, 0xfde5380c, 0xa4beea44, 0x4bdecfa9, 0xf6bb4b60, 0xbebfbc70,
	0x289b7ec6, 0xeaa127fa, 0xd4ef3085, 0x04881d05, 0xd9d4d039, 0xe6db99e5, 0x1fa27cf8, 0xc4ac5665,
	0xf4292244, 0x432aff97, 0xab9423a7, 0xfc93a039, 0x655b59c3, 0x8f0ccc92, 0xffeff47d, 0x85845dd1,
	0x6fa87e4f, 0xfe2ce6e0, 0xa3014314, 0x4e0811a1, 0xf7537e82, 0xbd3af235, 0x2ad7d2bb, 0xeb86d391 };
static const uint8_t S[64] = { 7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22, 7, 12, 17, 22, 5, 9, 14, 20, 5, 9, 14, 20, 5, 9,
	14, 20, 5, 9, 14, 20, 4, 11, 16, 23, 4, 11, 16, 23, 4, 11, 16, 23, 4, 11, 16, 23, 6, 10, 15, 21, 6, 10, 15,
	21, 6, 10, 15, 21, 6, 10, 15, 21 };

static void md5_block(struct md5 *m, const uint8_t *p)
{
	uint32_t M[16], a = m->a, b = m->b, c = m->c, d = m->d;
	for (int i = 0; i < 16; i++)
		M[i] = p[i * 4] | p[i * 4 + 1] << 8 | p[i * 4 + 2] << 16 | (uint32_t)p[i * 4 + 3] << 24;
	for (int i = 0; i < 64; i++) {
		uint32_t f;
		int g;
		if (i < 16) f = (b & c) | (~b & d), g = i;
		else if (i < 32) f = (d & b) | (~d & c), g = (5 * i + 1) & 15;
		else if (i < 48) f = b ^ c ^ d, g = (3 * i + 5) & 15;
		else f = c ^ (b | ~d), g = (7 * i) & 15;
		f += a + K[i] + M[g];
		a = d;
		d = c;
		c = b;
		b += (f << S[i]) | (f >> (32 - S[i]));
	}
	m->a += a;
	m->b += b;
	m->c += c;
	m->d += d;
}

void md5_init(struct md5 *m)
{
	m->a = 0x67452301;
	m->b = 0xefcdab89;
	m->c = 0x98badcfe;
	m->d = 0x10325476;
	m->n = 0;
}

void md5_update(struct md5 *m, const void *vp, size_t len)
{
	const uint8_t *p = vp;
	size_t fill = m->n & 63;
	m->n += len;
	if (fill) {
		size_t k = 64 - fill < len ? 64 - fill : len;
		memcpy(m->buf + fill, p, k);
		p += k;
		len -= k;
		if (fill + k < 64)
			return;
		md5_block(m, m->buf);
	}
	for (; len >= 64; p += 64, len -= 64)
		md5_block(m, p);
	memcpy(m->buf, p, len);
}

void md5_hex(struct md5 *m, char out[33])
{
	uint64_t bits = m->n * 8;
	uint8_t pad[72] = { 0x80 };
	size_t fill = m->n & 63, padlen = fill < 56 ? 56 - fill : 120 - fill;
	for (int i = 0; i < 8; i++)
		pad[padlen + i] = (uint8_t)(bits >> (8 * i));
	md5_update(m, pad, padlen + 8);
	uint32_t v[4] = { m->a, m->b, m->c, m->d };
	for (int i = 0; i < 16; i++)
		out[2 * i] = "0123456789abcdef"[(v[i / 4] >> (8 * (i % 4) + 4)) & 15],
			     out[2 * i + 1] = "0123456789abcdef"[(v[i / 4] >> (8 * (i % 4))) & 15];
	out[32] = 0;
}
