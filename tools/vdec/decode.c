/* techo5-vdec: decode machinery shared by main.c (command line) and server.c (see decode.h). */
#define _GNU_SOURCE
#include <stdio.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include "decode.h"

static void *need(struct vd_loader *ld, const char *n)
{
	void *p = vd_sym(ld, n);
	if (!p)
		vd_die("libvcodecdrv.so does not export %s", n);
	return p;
}
void get_api(struct vd_loader *ld, struct api *a)
{
	a->query = need(ld, "eVDecDrvQueryCapability");
	a->create = need(ld, "eVDecDrvCreate");
	a->init = need(ld, "eVDecDrvInit");
	a->decodeex = need(ld, "eVDecDrvDecodeEx");
	a->getp = need(ld, "eVDecDrvGetParam");
	a->setp = need(ld, "eVDecDrvSetParam");
	a->deinit = need(ld, "eVDecDrvDeInit");
	a->release = need(ld, "eVDecDrvRelease");
}

struct frame g_fr[MAXFR];
int g_nfr;
uint32_t g_bufw, g_bufh, g_ysize, g_fsize;
int g_starved; /* callback found no free pool frame */

/* bufw/bufh: the decoder's buffer size, which sets the MM21 layout (UV at y_size). min_bytes: the allocation
 * is at least this big, so a library that reports a smaller buffer than the aligned picture cannot overrun it. */
int pool_alloc(uint32_t bufw, uint32_t bufh, uint32_t min_bytes, int n)
{
	memset(g_fr, 0, sizeof(g_fr));
	g_nfr = g_starved = 0;
	g_bufw = bufw;
	g_bufh = bufh;
	g_ysize = ALIGN(bufw * bufh, 512);
	g_fsize = g_ysize + bufw * bufh / 2;
	for (int i = 0; i < n && i < MAXFR; i++) {
		struct frame *f = &g_fr[i];
		f->b.size = ALIGN(g_fsize > min_bytes ? g_fsize : min_bytes, 4096) + 4096; /* plus one page of margin */
		f->b.va = vd_dma_alloc_ro(f->b.size, &f->b.iova, &f->b.cached);
		if (!f->b.va) {
			fprintf(stderr, "techo5-vdec: output frame %d allocation failed\n", i);
			return -1;
		}
		memset(f->fb, 0, sizeof(f->fb));
		uint32_t *w = (uint32_t *)f->fb;
		w[0] = (uint32_t)(uintptr_t)f->b.va; /* u4VA */
		w[2] = f->b.iova;                    /* u4PA */
		w[4] = g_fsize;                      /* u4Size */
		w[0xa0 / 4] = (uint32_t)(uintptr_t)f; /* caller private pointer */
		g_nfr++;
	}
	return 0;
}

void frame_sync(struct frame *f)
{
	if (f->b.cached)
		vd_dma_sync_cpu(f->b.iova, g_fsize);
}

void pool_free(void)
{
	for (int i = 0; i < g_nfr; i++)
		if (g_fr[i].b.va)
			vd_dma_free(g_fr[i].b.va, g_fr[i].b.size, g_fr[i].b.iova);
	g_nfr = 0;
}

/* The library calls this (through DrvGetOutputBufferCB, 0xfb2c) for each picture it starts, then registers the
 * returned frame in its own 37-slot table (FindFreeFrameBuffer 0x10e68, return value ignored). A frame must
 * therefore not be handed out again until GetParam(3) has taken it out of that table: out stays 1 until then. */
int cb_get_output(uintptr_t user, void **ppframe, uint32_t flag, char new_if, void *param)
{
	(void)user; (void)param;
	for (int i = 0; i < g_nfr; i++)
		if (!g_fr[i].out) {
			g_fr[i].out = 1;
			*ppframe = g_fr[i].fb;
			VLOG(2, "callback: output frame %d (flag %u, new %d)", i, flag, new_if);
			return 0;
		}
	g_starved++;
	VLOG(1, "callback: no free output frame");
	return -1;
}

struct frame *frame_of(void *fb)
{
	for (int i = 0; i < g_nfr; i++)
		if (g_fr[i].fb == fb)
			return &g_fr[i];
	return NULL;
}

void fill_bs(uint8_t *bs, const struct bufinfo *b, const uint8_t *src, size_t len, int hevc)
{
	memcpy(b->va, src, len);
	memset((uint8_t *)b->va + len, 0, 1024); /* the VLD prefetches past the end */
	memset(bs, 0, 128);
	uint32_t *w = (uint32_t *)bs;
	w[0] = (uint32_t)(uintptr_t)b->va; /* rBase.u4VA, 64-byte aligned */
	w[2] = b->iova;                    /* rBase.u4PA */
	w[4] = (uint32_t)b->size;          /* rBase.u4Size */
	w[6] = w[0];                       /* u4Read at +0x18 */
	w[8] = w[0] + (uint32_t)len;       /* u4Write at +0x20: Vdec_Drv_H265_decodeEx computes the length as [0x20]-[0x18]
	                                    * (0x337f6-0x337fc) and writes a start-code terminator there; H.264 ignores both */
	if (!hevc)
		w[7] = w[8];               /* word kept as in M0 for H.264 (it is padding in the 8-byte-stride layout) */
	__sync_synchronize();
}
double now_ms(void)
{
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec * 1e3 + t.tv_nsec / 1e6;
}

int dec_drain(const struct api *a, void *h, void (*on_display)(void *ctx, struct frame *f), void *ctx, int *bad)
{
	int got = 0;
	for (int k = 0; k < MAXFR + 4; k++) {
		void *fb = NULL;
		a->getp(h, 2, NULL, &fb);
		if (!fb)
			break;
		struct frame *f = frame_of(fb);
		if (!f) {
			fprintf(stderr, "techo5-vdec: ERROR: GetParam(2) returned a frame %p that is not in the pool\n", fb);
			(*bad)++;
			break;
		}
		if (!f->out) {
			fprintf(stderr, "techo5-vdec: ERROR: GetParam(2) returned pool frame that was not handed out\n");
			(*bad)++;
		}
		on_display(ctx, f);
		got++;
	}
	for (int k = 0; k < MAXFR + 4; k++) {
		void *fb = NULL;
		a->getp(h, 3, NULL, &fb);
		if (!fb)
			break;
		struct frame *f = frame_of(fb);
		if (!f) {
			fprintf(stderr, "techo5-vdec: ERROR: GetParam(3) returned a frame %p that is not in the pool\n", fb);
			(*bad)++;
			break;
		}
		if (!f->out) {
			fprintf(stderr, "techo5-vdec: ERROR: GetParam(3) returned a frame twice\n");
			(*bad)++;
		}
		if (f->queued)
			f->free_pending = 1;
		else
			f->out = 0;
		got++;
	}
	return got;
}

int dec_feed(const struct api *a, void *h, uint8_t *ring, const struct bufinfo *bs, const uint8_t *au, size_t len,
	     int hevc, void (*on_busy)(void *ctx), void *ctx, int *retries, int *partial, double *ms)
{
	int ret = -1;
	for (int tries = 0; tries <= MAX_RETRY; tries++) {
		fill_bs(ring, bs, au, len, hevc);
		double t0 = now_ms();
		ret = a->decodeex(h, ring, 0, NULL);
		*ms += now_ms() - t0;
		if (ret == 4) {
			/* eVDecDrvDecodeEx maps inner 3 to 4 (log: VDDRV_MRESULT_NEED_MORE_OUTPUT_BUFFER, 0x34562 returns 3 after
			 * 0x3453a added the consumed byte count to ctx+0x330c). Vdec_Drv_H265_decodeEx resumes at base+ctx[0x330c]
			 * (0x337dc-0x337e2), so the same AU must be passed again, unchanged: the call consumed the parameter sets in
			 * front of the slices and made no picture yet. */
			(*partial)++;
			continue;
		}
		if (ret != 3)
			break;
		(*retries)++;
		on_busy(ctx); /* 3 = retry/busy: hand back what the library wants returned, then try again */
		usleep(2000);
	}
	return ret;
}

void dec_flush(const struct api *a, void *h, int (*on_pass)(void *ctx), void *ctx, double *ms)
{
	int idle = 0;
	for (int pass = 0; pass < g_nfr + 8 && idle < 2; pass++) {
		double t0 = now_ms();
		int r = a->decodeex(h, NULL, 0, NULL);
		*ms += now_ms() - t0;
		VLOG(1, "DecodeEx(flush) ret=%d", r);
		idle = on_pass(ctx) ? 0 : idle + 1;
	}
}
