/* techo5-vdec: the decode machinery shared by the command line (main.c) and the server (server.c): the
 * libvcodecdrv.so entry points, the output frame pool, the output callback, the access-unit feed and the
 * display/free drains. */
#ifndef DECODE_H
#define DECODE_H
#include <stddef.h>
#include <stdint.h>
#include "vdec.h"

typedef int (*fn_query)(uint32_t type, void *in, void *out);
typedef int (*fn_create)(void **h, uint32_t fmt);
typedef int (*fn_init)(void *h, void *bs, void *seq);
typedef int (*fn_decodeex)(void *h, void *bs, uint32_t flag, void *param);
typedef int (*fn_param)(void *h, uint32_t type, void *in, void *out);
typedef int (*fn_h)(void *h);

#define FMT_H264 0x100u
#define FMT_HEVC 0x200u

struct api {
	fn_query query;
	fn_create create;
	fn_init init;
	fn_decodeex decodeex;
	fn_param getp, setp;
	fn_h deinit, release;
};
void get_api(struct vd_loader *ld, struct api *a);

#define ALIGN(x, a) (((x) + (a) - 1) / (a) * (a))
#define MAXFR 36 /* the library's own frame registry has 37 slots (libvcodecdrv.so 0x10e68) */
#define DEF_FRAMES 20
#define MAX_W 4096 /* limits for what the library or the command line may ask for */
#define MAX_H 2304
#define POOL_CAP_BYTES (200ull << 20)
#define MAX_RETRY 32 /* DecodeEx returning 3 (busy) this many times in a row fails the run */

struct bufinfo { void *va; uint32_t iova; size_t size; int cached; };
struct frame {
	uint8_t fb[192]; /* VDEC_DRV_FRAMEBUF_T: rBaseAddr (va, pad, pa, pad, size, pad) first, 176 bytes in OMX */
	struct bufinfo b;
	int out;          /* the library holds it: handed out by the callback, not yet returned by GetParam(3) */
	int queued;       /* displayed by the library, but the caller has not read it yet: GetParam(3) must not free it */
	int free_pending; /* GetParam(3) returned it while queued: free it once the caller has read it */
};
extern struct frame g_fr[MAXFR];
extern int g_nfr, g_starved;
extern uint32_t g_bufw, g_bufh, g_ysize, g_fsize;

int pool_alloc(uint32_t bufw, uint32_t bufh, uint32_t min_bytes, int n);
void pool_free(void);
void frame_sync(struct frame *f); /* before the CPU reads a decoded frame (invalidates it when it is cached) */
int cb_get_output(uintptr_t user, void **ppframe, uint32_t flag, char new_if, void *param);
struct frame *frame_of(void *fb);
void fill_bs(uint8_t *bs, const struct bufinfo *b, const uint8_t *src, size_t len, int hevc);
double now_ms(void);

/* GetParam(2) for every displayable frame in display order, calling on_display for each, then GetParam(3) for
 * every frame the library no longer references (a frame still marked queued is only marked free_pending).
 * Returns frames displayed plus frames handed back; *bad counts bookkeeping errors. */
int dec_drain(const struct api *a, void *h, void (*on_display)(void *ctx, struct frame *f), void *ctx, int *bad);

/* Feed one access unit: DecodeEx with the ret 4 (HEVC: parameter sets consumed, same AU again) and ret 3 (busy:
 * drain through on_busy, retry) rules. Returns the final DecodeEx return (0 = accepted); *retries and *partial
 * count the repeats, *ms accumulates DecodeEx wall time. */
int dec_feed(const struct api *a, void *h, uint8_t *ring, const struct bufinfo *bs, const uint8_t *au, size_t len,
	     int hevc, void (*on_busy)(void *ctx), void *ctx, int *retries, int *partial, double *ms);

/* Flush (DecodeEx(NULL)) until it yields nothing twice in a row; on_pass is called after each pass and returns
 * the number of frames it found. */
void dec_flush(const struct api *a, void *h, int (*on_pass)(void *ctx), void *ctx, double *ms);
#endif
