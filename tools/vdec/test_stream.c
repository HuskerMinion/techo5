/* Host unit tests for stream.c: MD5 vectors, MM21 de-tile round trip, AU splitting on synthetic streams, and
 * (when given file names) AU count and SPS geometry of real streams.
 *   cc -O1 -Wall -o /tmp/test_stream tools/vdec/test_stream.c tools/vdec/stream.c && /tmp/test_stream [file...]
 * Prints "file: aus=N w=W h=H" for each file so a script can compare with ffprobe. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "stream.h"

static int fails;
#define CHECK(c) do { if (!(c)) { printf("FAIL %s:%d: %s\n", __FILE__, __LINE__, #c); fails++; } } while (0)

static void t_md5(void)
{
	struct md5 m;
	char h[33];
	md5_init(&m);
	md5_hex(&m, h);
	CHECK(!strcmp(h, "d41d8cd98f00b204e9800998ecf8427e"));
	md5_init(&m);
	md5_update(&m, "abc", 3);
	md5_hex(&m, h);
	CHECK(!strcmp(h, "900150983cd24fb0d6963f7d28e17f72"));
	uint8_t big[1000];
	for (int i = 0; i < 1000; i++)
		big[i] = (uint8_t)i;
	md5_init(&m);
	md5_update(&m, big, 1000);
	md5_hex(&m, h);
	char h2[33];
	md5_init(&m);
	for (int i = 0; i < 1000; i += 37)
		md5_update(&m, big + i, i + 37 > 1000 ? 1000 - i : 37);
	md5_hex(&m, h2);
	CHECK(!strcmp(h, h2)); /* chunking does not matter */
}

static void t_detile(void)
{
	enum { BW = 64, BH = 64, W = 40, H = 30, X0 = 4, Y0 = 2 };
	uint32_t ysize = BW * BH;
	uint8_t *til = calloc(1, ysize * 3 / 2), *ref = malloc(BW * BH * 3 / 2), *out = malloc(W * H * 3 / 2);
	/* linear NV12 reference with a pattern, then tile it by hand */
	for (int i = 0; i < BW * BH * 3 / 2; i++)
		ref[i] = (uint8_t)(i * 7 + i / 61);
	for (int y = 0; y < BH; y++)
		for (int x = 0; x < BW; x++)
			til[(y / 32) * (BW / 16) * 512 + (x / 16) * 512 + (y % 32) * 16 + x % 16] = ref[y * BW + x];
	for (int y = 0; y < BH / 2; y++)
		for (int x = 0; x < BW; x++)
			til[ysize + (y / 16) * (BW / 16) * 256 + (x / 16) * 256 + (y % 16) * 16 + x % 16] = ref[ysize + y * BW + x];
	mm21_to_nv12(til, BW, ysize, X0, Y0, W, H, out);
	int ok = 1;
	for (int y = 0; y < H; y++)
		for (int x = 0; x < W; x++)
			ok &= out[y * W + x] == ref[(Y0 + y) * BW + X0 + x];
	for (int y = 0; y < H / 2; y++)
		for (int x = 0; x < W; x++)
			ok &= out[W * H + y * W + x] == ref[ysize + (Y0 / 2 + y) * BW + X0 + x];
	CHECK(ok);
	/* the fast path agrees with it, for crops at and off a tile edge */
	{
		static const uint32_t c[][4] = { { 0, 0, 64, 64 }, { 16, 2, 40, 30 }, { 0, 6, 50, 40 }, { 32, 0, 32, 64 },
						 { 0, 31, 16, 2 }, { 16, 33, 48, 30 }, { 4, 2, 40, 30 } };
		uint8_t *a = malloc(BW * BH * 3 / 2), *b = malloc(BW * BH * 3 / 2);
		for (unsigned k = 0; k < sizeof(c) / sizeof(c[0]); k++) {
			size_t n = (size_t)c[k][2] * c[k][3] * 3 / 2;
			memset(a, 0xAA, n), memset(b, 0x55, n);
			mm21_to_nv12(til, BW, ysize, c[k][0], c[k][1], c[k][2], c[k][3], a);
			mm21_to_nv12_fast(til, BW, ysize, c[k][0], c[k][1], c[k][2], c[k][3], b);
			CHECK(!memcmp(a, b, n));
		}
		free(a), free(b);
	}
	/* the half-size frame: 2x2 box averages of the linear reference, by hand */
	{
		static const uint32_t c[][4] = { { 0, 0, 64, 64 }, { 16, 2, 40, 30 }, { 0, 6, 50, 38 }, { 32, 0, 32, 64 },
						 { 16, 32, 48, 30 }, { 4, 2, 40, 30 }, { 0, 0, 62, 62 }, { 16, 8, 33, 31 } };
		uint8_t *got = malloc(BW * BH * 3 / 2), *want = malloc(BW * BH * 3 / 2);
		for (unsigned k = 0; k < sizeof(c) / sizeof(c[0]); k++) {
			uint32_t x0 = c[k][0] & ~1u, y0 = c[k][1] & ~1u, w = c[k][2] & ~1u, h = c[k][3] & ~1u, ow, oh;
			mm21_half_size(w, h, &ow, &oh);
			CHECK(ow == w / 4 * 2 && oh == h / 4 * 2);
			memset(got, 0xAA, ow * oh * 3 / 2), memset(want, 0x55, ow * oh * 3 / 2);
			CHECK(mm21_to_nv12_half(til, BW, ysize, x0, y0, w, h, got) == 0);
			for (uint32_t j = 0; j < oh; j++)
				for (uint32_t i = 0; i < ow; i++) {
					const uint8_t *p = ref + (y0 + 2 * j) * BW + x0 + 2 * i;
					want[j * ow + i] = (p[0] + p[1] + p[BW] + p[BW + 1] + 2) >> 2;
				}
			for (uint32_t j = 0; j < oh / 2; j++)
				for (uint32_t i = 0; i < ow / 2; i++)
					for (int ch = 0; ch < 2; ch++) {
						const uint8_t *p = ref + ysize + (y0 / 2 + 2 * j) * BW + x0 + 4 * i + ch;
						want[ow * oh + j * ow + 2 * i + ch] = (p[0] + p[2] + p[BW] + p[BW + 2] + 2) >> 2;
					}
			if (memcmp(got, want, ow * oh * 3 / 2)) printf("half crop %u differs\n", k);
			CHECK(!memcmp(got, want, ow * oh * 3 / 2));
		}
		free(got), free(want);
	}
	CHECK(mm21_should_halve(1920, 1080, 960, 540) && mm21_should_halve(1920, 1080, 853, 480) &&
	      !mm21_should_halve(1920, 1080, 961, 480) && !mm21_should_halve(1920, 1080, 800, 541) &&
	      !mm21_should_halve(1280, 720, 960, 480) && !mm21_should_halve(1920, 1080, 0, 0) &&
	      !mm21_should_halve(2, 2, 1, 1) && !mm21_should_halve(1366, 770, 683, 385) && mm21_should_halve(1366, 770, 682, 384) &&
	      !mm21_should_halve(0xffffffffu, 0xffffffffu, 0xffffffffu, 1));
	free(til);
	free(ref);
	free(out);
}


/* tiny bit writer for crafted SPS tests */
struct bw { uint8_t b[128]; size_t n; };
static void wbit(struct bw *w, int v) { if (!(w->n & 7)) w->b[w->n >> 3] = 0; if (v) w->b[w->n >> 3] |= 0x80 >> (w->n & 7); w->n++; }
static void wbits(struct bw *w, unsigned v, int n) { while (n--) wbit(w, (v >> n) & 1); }
static void wue(struct bw *w, uint32_t v) { uint64_t x = (uint64_t)v + 1; int l = 0; while ((x >> (l + 1)) != 0) l++; wbits(w, 0, l); for (int i = l; i >= 0; i--) wbit(w, (x >> i) & 1); }

/* baseline H.264 SPS NAL with start code; zeros: write this many leading zero bits (then a 1) for pic_width instead of ue */
static size_t mk_sps(uint8_t *out, unsigned wmb, unsigned hmu, int crop, uint32_t cl, int zeros, int cut)
{
	struct bw w = { { 0 }, 0 };
	wbits(&w, 66, 8); wbits(&w, 0, 8); wbits(&w, 30, 8);
	wue(&w, 0); wue(&w, 0); wue(&w, 0); wue(&w, 0); wue(&w, 1); wbit(&w, 0);
	if (zeros) { for (int i = 0; i < zeros; i++) wbit(&w, 0); wbit(&w, 1); wbits(&w, 0, 8); } else wue(&w, wmb - 1);
	wue(&w, hmu - 1); wbit(&w, 1); wbit(&w, 1);
	wbit(&w, crop);
	if (crop) { wue(&w, cl); wue(&w, 0); wue(&w, 0); wue(&w, 0); }
	wbit(&w, 0); wbit(&w, 1);
	size_t nb = (w.n + 7) / 8;
	memcpy(out, "\0\0\0\1\x67", 5);
	memcpy(out + 5, w.b, nb);
	return 5 + nb - (size_t)cut;
}

static void t_sps(void)
{
	uint8_t b[256];
	struct spsinfo s;
	size_t n = mk_sps(b, 80, 45, 0, 0, 0, 0);
	CHECK(stream_sps(b, n, 0, &s) && s.w == 1280 && s.h == 720 && s.found);
	n = mk_sps(b, 80, 45, 1, 4, 0, 0); /* crop 4 units left = 8 pixels */
	CHECK(stream_sps(b, n, 0, &s) && s.x0 == 8 && s.w == 1272);
	n = mk_sps(b, 80, 45, 1, 100000, 0, 0); /* crop larger than the picture */
	CHECK(!stream_sps(b, n, 0, &s) && s.found);
	n = mk_sps(b, 80, 45, 1, 0xfffffffeu, 0, 0); /* wraps in 32-bit math */
	CHECK(!stream_sps(b, n, 0, &s));
	n = mk_sps(b, 80, 45, 0, 0, 0, 3); /* truncated */
	CHECK(!stream_sps(b, n, 0, &s) && s.found);
	n = mk_sps(b, 80, 45, 0, 0, 33, 0); /* 33 leading zeros */
	CHECK(!stream_sps(b, n, 0, &s));
	n = mk_sps(b, 80, 45, 0, 0, 31, 0); /* 31 zeros is a valid code (huge size), rejected as too big */
	CHECK(!stream_sps(b, n, 0, &s));
	n = mk_sps(b, 0x7fffffff, 45, 0, 0, 0, 0); /* 32-bit overflow of wmb * 16 */
	CHECK(!stream_sps(b, n, 0, &s));
}

static size_t put(uint8_t *b, size_t n, const char *hex)
{
	for (; hex[0] && hex[1]; hex += 2, n++) {
		char t[3] = { hex[0], hex[1], 0 };
		b[n] = (uint8_t)strtoul(t, NULL, 16);
	}
	return n;
}

static void t_split(void)
{
	uint8_t b[512];
	size_t n = 0;
	struct au au[8];
	/* H.264: AUD SPS PPS IDR(first) | AUD slice(first mb 0) slice(mb != 0) | SEI slice | slice | EOS */
	n = put(b, n, "0000000109f0" "00000001" "6742c01e" "0000000168ce" "00000165" "88aabb");
	n = put(b, n, "0000000109f0" "000001" "41" "9a1111" "000001" "41" "4c2222");
	n = put(b, n, "000001" "06" "0580" "000001" "41" "9a3333" "00000141" "9a4444" "000001" "0a");
	CHECK(stream_split(b, n, 0, NULL, 0) == 4);
	CHECK(stream_split(b, n, 0, au, 8) == 4);
	CHECK(au[0].off == 0 && au[0].nvcl == 1);
	CHECK(au[1].nvcl == 2); /* two slices, one picture */
	CHECK(au[2].nvcl == 1 && au[3].nvcl == 1);
	CHECK(au[0].off + au[0].len == au[1].off && au[3].off + au[3].len == n);
	CHECK(stream_first_vcl(b, n, 0) == 20); /* AUD 6 + SPS 8 + PPS 6 bytes before the IDR start code */
	/* HEVC: VPS SPS PPS IDR(first) | slice(first) slice(not first) | prefix SEI slice suffix SEI */
	n = 0;
	n = put(b, n, "00000001" "4001" "0c01" "00000001" "4201" "0101" "00000001" "4401" "c1" "00000001" "2601" "af11");
	n = put(b, n, "00000001" "0201" "8122" "00000001" "0201" "0133");
	n = put(b, n, "00000001" "4e01" "0580" "00000001" "0201" "8144" "00000001" "5001" "0580");
	CHECK(stream_split(b, n, 1, au, 8) == 3);
	CHECK(au[1].nvcl == 2 && au[2].nvcl == 1);
	CHECK(au[2].off + au[2].len == n);
}

int main(int argc, char **argv)
{
	t_md5();
	t_detile();
	t_split();
	t_sps();
	for (int i = 1; i < argc; i++) {
		FILE *f = fopen(argv[i], "rb");
		if (!f) {
			printf("cannot open %s\n", argv[i]);
			fails++;
			continue;
		}
		fseek(f, 0, SEEK_END);
		long len = ftell(f);
		fseek(f, 0, SEEK_SET);
		uint8_t *d = malloc(len);
		if (fread(d, 1, len, f) != (size_t)len)
			fails++;
		fclose(f);
		int hevc = strstr(argv[i], "265") != NULL;
		struct spsinfo s;
		stream_sps(d, len, hevc, &s);
		printf("%s: aus=%zu sps_ok=%d coded=%ux%u crop=%u,%u pic=%ux%u\n", argv[i], stream_split(d, len, hevc, NULL, 0),
		       s.ok, s.coded_w, s.coded_h, s.x0, s.y0, s.w, s.h);
		free(d);
	}
	puts(fails ? "FAIL" : "PASS");
	return fails != 0;
}
