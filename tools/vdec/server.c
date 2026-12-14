/* techo5-vdec --server: the M3 protocol (PROTOCOL.md) on fd 3, /dev/Vcodec on fd 4, the devinfo memfd on fd 5,
 * plus the seccomp-bpf filter that is installed once the libraries are loaded and have answered the capability
 * query. */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <linux/audit.h>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/socket.h>
#include <sys/syscall.h>
#include <unistd.h>
#include "decode.h"
#include "stream.h"
#include "server.h"
#ifdef __ARM_NEON
#include <arm_neon.h>
#endif

#define SOCK_FD 3
#define MAX_SLOTS 16
#define PTS_CAP 32
#define BS_CAP_MAX (4u << 20) /* the bitstream DMA buffers: at most this much of the input memfd, so two of them stay small */
#define NONE_SLOT 0xffffffffu

struct req { uint32_t op; uint32_t a[7]; };
struct rep { int32_t status; uint32_t a[7]; char text[96]; };
_Static_assert(sizeof(struct req) == 32 && sizeof(struct rep) == 128, "protocol sizes");

enum { OP_HELLO = 1, OP_OPEN, OP_ATTACH, OP_DECODE, OP_DRAIN, OP_CLOSE };

struct ready { struct frame *f; int64_t pts; };

struct srv {
	struct api api;
	/* HELLO */
	uint32_t chip, codecs, max_w, max_h;
	int base_dma;
	/* stream */
	int open, hevc, failed, flushed;
	void *h;
	int created, inited;
	uint8_t ring[128];
	struct bufinfo bs[2];
	uint32_t bs_cap;
	unsigned bs_idx;
	const uint8_t *in;
	size_t in_size;
	struct spsinfo sps;
	uint32_t cx, cy, cw, ch, bw, bh;
	/* output */
	int nslot;
	uint8_t *slot[MAX_SLOTS];
	size_t slot_size[MAX_SLOTS];
	int half;
	uint32_t ow, oh;
	/* frames waiting to be taken */
	struct ready rq[MAXFR + 1];
	int rq_head, rq_n;
	int64_t heap[PTS_CAP];
	int heap_n;
	int bad;
	unsigned long decoded, delivered;
};
static struct srv S;
int vd_stage_copy; /* --stage-copy: read each frame out of the DMA mapping with 64-byte loads into cached memory, then de-tile from there */
static uint8_t *g_stage;
static size_t g_stage_size;
static char g_note[96]; /* request text: DecodeEx time, retries, partial calls, starvation, queue depth */
static double g_dec_ms, g_det_ms, g_copy_ms; /* helper-side time of the request being served, reported in a[4..6] */

static void stage_copy(uint8_t *d, const uint8_t *s, size_t n)
{
	size_t i = 0;
#ifdef __ARM_NEON
	for (; i + 64 <= n; i += 64) {
		uint8x16x4_t v = vld1q_u8_x4(s + i);
		vst1q_u8_x4(d + i, v);
	}
#endif
	if (i < n)
		memcpy(d + i, s + i, n - i);
}

static void heap_push(int64_t v)
{
	if (S.heap_n == PTS_CAP) { /* a frame that was never displayed leaves its PTS behind: drop the smallest */
		int64_t drop = S.heap[0];
		S.heap[0] = S.heap[--S.heap_n];
		for (int i = 0;;) {
			int l = 2 * i + 1, r = l + 1, m = i;
			if (l < S.heap_n && S.heap[l] < S.heap[m]) m = l;
			if (r < S.heap_n && S.heap[r] < S.heap[m]) m = r;
			if (m == i) break;
			int64_t t = S.heap[i]; S.heap[i] = S.heap[m]; S.heap[m] = t;
			i = m;
		}
		VLOG(1, "pts heap full, dropped %lld", (long long)drop);
	}
	int i = S.heap_n++;
	S.heap[i] = v;
	while (i > 0 && S.heap[(i - 1) / 2] > S.heap[i]) {
		int p = (i - 1) / 2;
		int64_t t = S.heap[p]; S.heap[p] = S.heap[i]; S.heap[i] = t;
		i = p;
	}
}
static int64_t heap_pop(int64_t fallback)
{
	if (!S.heap_n)
		return fallback;
	int64_t v = S.heap[0];
	S.heap[0] = S.heap[--S.heap_n];
	for (int i = 0;;) {
		int l = 2 * i + 1, r = l + 1, m = i;
		if (l < S.heap_n && S.heap[l] < S.heap[m]) m = l;
		if (r < S.heap_n && S.heap[r] < S.heap[m]) m = r;
		if (m == i) break;
		int64_t t = S.heap[i]; S.heap[i] = S.heap[m]; S.heap[m] = t;
		i = m;
	}
	return v;
}

/* ------------------------------------------------------------------ replies */
static int reply(int s, int status, const uint32_t *a, const char *fmt, ...)
{
	struct rep r;
	memset(&r, 0, sizeof(r));
	r.status = status;
	if (a)
		memcpy(r.a, a, sizeof(r.a));
	if (fmt) {
		va_list ap;
		va_start(ap, fmt);
		vsnprintf(r.text, sizeof(r.text), fmt, ap);
		va_end(ap);
	}
	if (status && r.text[0])
		VLOG(0, "error %d: %s", status, r.text);
	struct iovec iov = { &r, sizeof(r) };
	struct msghdr m = { .msg_iov = &iov, .msg_iovlen = 1 };
	ssize_t n;
	do
		n = sendmsg(s, &m, MSG_NOSIGNAL);
	while (n < 0 && errno == EINTR);
	return n == (ssize_t)sizeof(r) ? 0 : -1;
}
#define FAIL(s, st, ...) return reply(s, -(st), NULL, __VA_ARGS__)

/* ------------------------------------------------------------------ stream teardown */
static void queue_cb(void *ctx, struct frame *f)
{
	(void)ctx;
	if (S.rq_n >= MAXFR || f->queued) {
		S.bad++;
		return;
	}
	int i = (S.rq_head + S.rq_n++) % (MAXFR + 1);
	S.rq[i].f = f;
	S.rq[i].pts = heap_pop(0);
	f->queued = 1;
}
static void pull(void) { dec_drain(&S.api, S.h, queue_cb, NULL, &S.bad); }
static void busy_cb(void *ctx) { (void)ctx; pull(); }
static int pass_cb(void *ctx) { (void)ctx; return dec_drain(&S.api, S.h, queue_cb, NULL, &S.bad); } /* displayed + handed back */
static void discard_cb(void *ctx, struct frame *f) { (void)ctx; (void)f; }
static int discard_pass(void *ctx) { (void)ctx; return dec_drain(&S.api, S.h, discard_cb, NULL, &S.bad); }

static void drop_ready(void)
{
	while (S.rq_n) {
		struct frame *f = S.rq[S.rq_head].f;
		f->queued = 0;
		if (f->free_pending)
			f->out = 0;
		f->free_pending = 0;
		S.rq_head = (S.rq_head + 1) % (MAXFR + 1);
		S.rq_n--;
	}
}

static void unmap_slots(void)
{
	for (int i = 0; i < S.nslot; i++)
		if (S.slot[i])
			munmap(S.slot[i], S.slot_size[i]);
	memset(S.slot, 0, sizeof(S.slot));
	S.nslot = 0;
}

/* Returns the number of pool frames the library did not give back. */
static int close_stream(void)
{
	int leaked = 0;
	drop_ready(); /* teardown reads no more frames: what the library still displays is only handed back */
	if (S.open && S.inited) {
		if (!S.failed) {
			double ms = 0;
			dec_flush(&S.api, S.h, discard_pass, NULL, &ms);
		}
		for (int k = 0; k < 3; k++)
			discard_pass(NULL);
	}
	for (int i = 0; i < g_nfr; i++)
		leaked += g_fr[i].out;
	if (S.inited)
		S.api.deinit(S.h);
	if (S.created)
		S.api.release(S.h);
	pool_free();
	for (int i = 0; i < 2; i++)
		if (S.bs[i].va)
			vd_dma_free(S.bs[i].va, S.bs[i].size, S.bs[i].iova);
	memset(S.bs, 0, sizeof(S.bs));
	if (S.in)
		munmap((void *)S.in, S.in_size);
	S.in = NULL;
	unmap_slots();
	S.open = S.created = S.inited = S.failed = S.flushed = 0;
	S.heap_n = S.rq_head = S.rq_n = 0;
	S.h = NULL;
	return leaked;
}

/* ------------------------------------------------------------------ operations */
static int do_hello(int s, const struct req *q)
{
	if (q->a[0] != 1)
		FAIL(s, EPROTO, "protocol version %u, this helper speaks 1", q->a[0]);
	uint32_t a[7] = { 1, S.chip, S.codecs, S.max_w, S.max_h };
	return reply(s, 0, a, "techo5-vdec protocol 1");
}

static int fd_size(int fd, size_t *n)
{
	off_t e = lseek(fd, 0, SEEK_END);
	if (e < 0 || (uint64_t)e > (uint64_t)SIZE_MAX)
		return -1;
	*n = (size_t)e;
	return 0;
}

/* A memfd the other side could shrink under our mapping would give us SIGBUS: it has to be sealed against it. */
static int sealed(int fd)
{
	int seals = fcntl(fd, F_GET_SEALS);
	return seals >= 0 && (seals & F_SEAL_SHRINK);
}

static int do_open(int s, const struct req *q, int *fds, int nfds)
{
	if (S.open)
		FAIL(s, EBUSY, "a stream is already open");
	if (nfds != 1)
		FAIL(s, EINVAL, "OPEN takes exactly one fd (the input memfd), got %d", nfds);
	uint32_t codec = q->a[0], cfg = q->a[1], dpb = q->a[2] ? q->a[2] : DEF_FRAMES;
	size_t isz;
	if ((codec != 1 && codec != 2) || !(S.codecs & (1u << (codec - 1))))
		FAIL(s, EINVAL, "codec %u not supported (mask %u)", codec, S.codecs);
	if (!sealed(fds[0]))
		FAIL(s, EINVAL, "the input memfd must have F_SEAL_SHRINK");
	if (fd_size(fds[0], &isz) || isz < (2u << 20) || isz > (64u << 20))
		FAIL(s, EINVAL, "input memfd must be 2 MiB to 64 MiB");
	if (!cfg || cfg > isz || cfg > BS_CAP_MAX)
		FAIL(s, EINVAL, "bad config length %u", cfg);
	void *m = mmap(NULL, isz, PROT_READ, MAP_SHARED, fds[0], 0);
	if (m == MAP_FAILED)
		FAIL(s, ENOMEM, "cannot map the input memfd");
	S.in = m;
	S.in_size = isz;
	S.hevc = codec == 2;
	memset(&S.sps, 0, sizeof(S.sps));
	if (!stream_sps(S.in, cfg, S.hevc, &S.sps)) {
		close_stream();
		FAIL(s, EINVAL, "no usable SPS in the config bytes (found %d)", S.sps.found);
	}
	if (S.sps.bit_depth != 8 || S.sps.chroma != 1) {
		close_stream();
		FAIL(s, EINVAL, "only 8-bit 4:2:0 (bit depth %u, chroma %u)", S.sps.bit_depth, S.sps.chroma);
	}
	S.open = 1;
	S.bs_cap = isz < BS_CAP_MAX ? (uint32_t)isz : BS_CAP_MAX;
	for (int i = 0; i < 2; i++) {
		S.bs[i].size = ALIGN(S.bs_cap + 2048, 4096);
		S.bs[i].va = vd_dma_alloc(S.bs[i].size, &S.bs[i].iova);
		if (!S.bs[i].va) {
			S.bs[i].size = 0;
			close_stream();
			FAIL(s, ENOMEM, "bitstream buffer allocation failed");
		}
	}
	int r = S.api.create(&S.h, S.hevc ? FMT_HEVC : FMT_H264);
	if (r || !S.h) {
		close_stream();
		FAIL(s, EIO, "Create ret=%d: %s", r, vd_log_last_error);
	}
	S.created = 1;
	uint32_t seq[16];
	memset(seq, 0, sizeof(seq));
	fill_bs(S.ring, &S.bs[0], S.in, cfg, S.hevc);
	r = S.api.init(S.h, S.ring, seq);
	if (r) {
		close_stream();
		FAIL(s, EIO, "Init ret=%d: %s", r, vd_log_last_error);
	}
	S.inited = 1;
	vd_log_errors = 0;
	struct { void *user; uint32_t reserved; void *fn; } cbs = { NULL, 0, (void *)cb_get_output };
	r = S.api.setp(S.h, 23, &cbs, NULL);
	uint32_t mode[3] = { 0, 0, 0 };
	if (r || vd_log_errors || S.api.setp(S.h, 6, mode, NULL)) {
		S.failed = 1;
		close_stream();
		FAIL(s, EIO, "SetParam failed (ret %d): %s", r, vd_log_last_error);
	}
	uint32_t pw = seq[2], ph = seq[3], bw = seq[0], bh = seq[1];
	if (!bw) bw = ALIGN(S.sps.coded_w, S.hevc ? 64 : 16);
	if (!bh) bh = ALIGN(S.sps.coded_h, S.hevc ? 64 : 32);
	if (!pw) pw = S.sps.coded_w;
	if (!ph) ph = S.sps.coded_h;
	if (bw > MAX_W || bh > MAX_H || pw > MAX_W || ph > MAX_H || !bw || !bh || bw < pw || bh < ph || bw % 16 || bh % 32) {
		S.failed = 1;
		close_stream();
		FAIL(s, EINVAL, "unusable frame size: buffer %ux%u, picture %ux%u", bw, bh, pw, ph);
	}
	S.cx = S.sps.x0 & ~1u, S.cy = S.sps.y0 & ~1u, S.cw = S.sps.w & ~1u, S.ch = S.sps.h & ~1u;
	if (!S.cw || !S.ch || S.cx > bw || S.cw > bw - S.cx || S.cy > bh || S.ch > bh - S.cy) {
		S.failed = 1;
		close_stream();
		FAIL(s, EINVAL, "output rectangle %ux%u+%u+%u does not fit the %ux%u buffer", S.cw, S.ch, S.cx, S.cy, bw, bh);
	}
	S.bw = bw, S.bh = bh;
	uint32_t aw = ALIGN(pw, S.hevc ? 64 : 16), ah = ALIGN(ph, S.hevc ? 64 : 32);
	uint64_t fsz = ALIGN((uint64_t)bw * bh, 512) + (uint64_t)bw * bh / 2;
	/* the decoder must never wait for the client: frames waiting for a slot stay out of the library's hands, so the pool
	 * is the DPB plus a margin for them */
	int n = dpb < 4 ? 4 : dpb > MAXFR - 8 ? MAXFR : (int)dpb + 8;
	if ((uint64_t)n * fsz > POOL_CAP_BYTES)
		n = (int)(POOL_CAP_BYTES / fsz);
	if (n < 4 || pool_alloc(bw, bh, ALIGN((uint64_t)aw * ah, 512) + (uint64_t)aw * ah / 2, n)) {
		S.failed = 1;
		close_stream();
		FAIL(s, ENOMEM, "output frame pool allocation failed (%d frames of %llu bytes)", n, (unsigned long long)fsz);
	}
	S.bad = 0;
	S.decoded = S.delivered = 0;
	S.slot_size[0] = 0;
	close(fds[0]); /* the mapping keeps the memfd alive */
	fds[0] = -1;
	uint32_t a[7] = { S.cw, S.ch, bw, bh, S.cx, S.cy };
	VLOG(1, "open %s: picture %ux%u buffer %ux%u crop %u,%u frames %d", S.hevc ? "hevc" : "h264", S.cw, S.ch, bw, bh, S.cx, S.cy, g_nfr);
	return reply(s, 0, a, "opened");
}

static int do_attach(int s, const struct req *q, int *fds, int nfds)
{
	if (!S.open)
		FAIL(s, EINVAL, "ATTACH before OPEN");
	uint32_t flags = q->a[0], k = q->a[1], bytes = q->a[2];
	if (flags & ~1u || !k || k > MAX_SLOTS || (int)k != nfds)
		FAIL(s, EINVAL, "ATTACH: flags %u, %u slots, %d fds", flags, k, nfds);
	uint32_t ow, oh;
	if (flags & 1)
		mm21_half_size(S.cw, S.ch, &ow, &oh);
	else
		ow = S.cw, oh = S.ch;
	if (!ow || !oh)
		FAIL(s, EINVAL, "picture too small to halve");
	size_t need = (size_t)ow * oh * 3 / 2;
	if (bytes < need)
		FAIL(s, EINVAL, "slot of %u bytes, a %ux%u NV12 frame needs %zu", bytes, ow, oh, need);
	uint8_t *maps[MAX_SLOTS];
	for (uint32_t i = 0; i < k; i++) {
		size_t sz;
		maps[i] = MAP_FAILED;
		if (!sealed(fds[i]) || fd_size(fds[i], &sz) || sz < bytes ||
		    (maps[i] = mmap(NULL, bytes, PROT_READ | PROT_WRITE, MAP_SHARED, fds[i], 0)) == MAP_FAILED) {
			for (uint32_t j = 0; j < i; j++)
				munmap(maps[j], bytes);
			FAIL(s, EINVAL, "slot %u: memfd unsealed (F_SEAL_SHRINK), smaller than %u bytes or not mappable", i, bytes);
		}
	}
	unmap_slots();
	for (uint32_t i = 0; i < k; i++) {
		S.slot[i] = maps[i];
		S.slot_size[i] = bytes;
	}
	S.nslot = (int)k;
	S.half = flags & 1;
	S.ow = ow, S.oh = oh;
	uint32_t a[7] = { ow, oh };
	return reply(s, 0, a, "attached %u slots", k);
}

/* Detile the oldest waiting frame into the slot; fills a[] of the reply. */
static int deliver(uint32_t slot, uint32_t *a)
{
	struct ready *e = &S.rq[S.rq_head];
	struct frame *f = e->f;
	__sync_synchronize();
	const uint8_t *src = f->b.va;
	double t0 = now_ms();
	frame_sync(f);
	if (vd_stage_copy) {
		if (g_stage_size < g_fsize) {
			free(g_stage);
			g_stage = malloc(g_fsize);
			g_stage_size = g_stage ? g_fsize : 0;
		}
		if (g_stage) {
			stage_copy(g_stage, src, g_fsize);
			src = g_stage;
		}
	}
	double t1 = now_ms();
	g_copy_ms += t1 - t0;
	if (S.half) {
		if (mm21_to_nv12_half(src, g_bufw, g_ysize, S.cx, S.cy, S.cw, S.ch, S.slot[slot]))
			return -ENOMEM;
	} else {
		mm21_to_nv12_fast(src, g_bufw, g_ysize, S.cx, S.cy, S.cw, S.ch, S.slot[slot]);
	}
	g_det_ms += now_ms() - t1;
	a[0] = 1;
	a[1] = (uint32_t)(uint64_t)e->pts;
	a[2] = (uint32_t)((uint64_t)e->pts >> 32);
	f->queued = 0;
	if (f->free_pending)
		f->out = 0;
	f->free_pending = 0;
	S.rq_head = (S.rq_head + 1) % (MAXFR + 1);
	S.rq_n--;
	S.delivered++;
	return 0;
}

static int finish(int s, uint32_t slot, uint32_t *a)
{
	if (slot != NONE_SLOT && S.rq_n) {
		int r = deliver(slot, a);
		if (r)
			FAIL(s, -r, "detile failed");
	}
	a[3] = (uint32_t)S.rq_n;
	a[4] = (uint32_t)(g_dec_ms * 1000); /* debug: helper-side microseconds: decode, de-tile, copy out of the DMA mapping */
	a[5] = (uint32_t)(g_det_ms * 1000);
	a[6] = (uint32_t)(g_copy_ms * 1000);
	int r = reply(s, 0, a, g_note[0] ? "%s" : NULL, g_note);
	g_note[0] = 0;
	return r;
}

static int do_decode(int s, const struct req *q)
{
	if (!S.open || !S.nslot)
		FAIL(s, EINVAL, "DECODE needs OPEN and ATTACH");
	uint32_t len = q->a[0], slot = q->a[3];
	int64_t pts = (int64_t)(((uint64_t)q->a[2] << 32) | q->a[1]);
	if (!len || (slot != NONE_SLOT && slot >= (uint32_t)S.nslot))
		FAIL(s, EINVAL, "DECODE: length %u, slot %u of %d", len, slot, S.nslot);
	if (len > S.in_size || len > S.bs_cap)
		FAIL(s, ENOSPC, "access unit of %u bytes does not fit (memfd %zu, buffer %u)", len, S.in_size, S.bs_cap);
	if (S.failed)
		FAIL(s, EIO, "the decoder failed earlier; CLOSE and OPEN again");
	struct spsinfo cur;
	stream_sps(S.in, len, S.hevc, &cur);
	if (cur.found && (!cur.ok || cur.coded_w != S.sps.coded_w || cur.coded_h != S.sps.coded_h || cur.x0 != S.sps.x0 ||
			  cur.y0 != S.sps.y0 || cur.w != S.sps.w || cur.h != S.sps.h || cur.bit_depth != S.sps.bit_depth ||
			  cur.chroma != S.sps.chroma))
		FAIL(s, ESTALE, "the stream changed: SPS now %ux%u", cur.w, cur.h);
	S.flushed = 0;
	g_dec_ms = g_det_ms = g_copy_ms = 0;
	double td0 = now_ms();
	heap_push(pts);
	int retries = 0, partial = 0;
	double ms = 0;
	/* The size the library is told is what it may flush or invalidate around each call: the access unit's, not the
	 * 4 MiB of the buffer (the CLI's buffers are sized to the largest access unit). */
	struct bufinfo bi = S.bs[S.bs_idx++ & 1];
	if (ALIGN((size_t)len + 2048, 4096) < bi.size)
		bi.size = ALIGN((size_t)len + 2048, 4096);
	int r = dec_feed(&S.api, S.h, S.ring, &bi, S.in, len, S.hevc, busy_cb, NULL, &retries, &partial, &ms);
	if (r) {
		S.failed = 1;
		FAIL(s, EIO, "DecodeEx ret=%d: %s", r, vd_log_last_error);
	}
	S.decoded++;
	pull();
	g_dec_ms = now_ms() - td0;
	snprintf(g_note, sizeof(g_note), "feed=%.0fus retries=%d partial=%d starved=%d queued=%d", ms * 1000, retries, partial, g_starved, S.rq_n);
	if (S.bad) {
		S.failed = 1;
		FAIL(s, EIO, "frame bookkeeping error (%d)", S.bad);
	}
	uint32_t a[7] = { 0 };
	return finish(s, slot, a);
}

static int do_drain(int s, const struct req *q)
{
	if (!S.open || !S.nslot)
		FAIL(s, EINVAL, "DRAIN needs OPEN and ATTACH");
	uint32_t slot = q->a[0];
	if (slot != NONE_SLOT && slot >= (uint32_t)S.nslot)
		FAIL(s, EINVAL, "DRAIN: slot %u of %d", slot, S.nslot);
	if (S.failed)
		FAIL(s, EIO, "the decoder failed earlier");
	g_dec_ms = g_det_ms = g_copy_ms = 0;
	if (q->a[1] && !S.flushed) {
		double ms = 0;
		dec_flush(&S.api, S.h, pass_cb, NULL, &ms);
		for (int k = 0; k < 3; k++)
			pull();
		S.flushed = 1;
		if (S.bad) {
			S.failed = 1;
			FAIL(s, EIO, "frame bookkeeping error (%d)", S.bad);
		}
	}
	uint32_t a[7] = { 0 };
	return finish(s, slot, a);
}

static int do_close(int s)
{
	int open = S.open, leaked = close_stream();
	int live = vd_dma_live - S.base_dma;
	if (open)
		VLOG(1, "closed: decoded=%lu delivered=%lu leaked=%d dma_live=%d", S.decoded, S.delivered, leaked, live);
	return reply(s, 0, NULL, open ? "closed decoded=%lu delivered=%lu leaked=%d dma_live=%d" : "not open", S.decoded, S.delivered,
		     leaked, live);
}

/* ------------------------------------------------------------------ seccomp */
static struct sock_filter g_prog[256];
static unsigned g_n;
static unsigned g_allow_fix[128], g_nallow;

static void emit(uint16_t code, uint8_t jt, uint8_t jf, uint32_t k)
{
	if (g_n >= sizeof(g_prog) / sizeof(g_prog[0]))
		vd_die("seccomp program too long");
	g_prog[g_n++] = (struct sock_filter)BPF_STMT(code, k);
	g_prog[g_n - 1].jt = jt;
	g_prog[g_n - 1].jf = jf;
}
/* the final instructions: index of KILL and ALLOW are patched in once the program length is known */
#define OFF_ARCH 4
#define OFF_NR 0
#define OFF_ARG(i) (16 + 8 * (i))
static void add_allow(int nr)
{
	emit(BPF_JMP | BPF_JEQ | BPF_K, 0, 0, (uint32_t)nr);
	g_allow_fix[g_nallow++] = g_n - 1; /* jt becomes "to ALLOW" */
}
static unsigned g_kill_fix[8], g_nkill, g_allow_fix2[8], g_nallow2;
/* a rule "nr, then test an argument": JEQ nr (not equal: skip the block), load arg, mask, JEQ value -> allow else kill */
static void add_arg_rule(int nr, int arg, uint32_t mask, uint32_t value)
{
	emit(BPF_JMP | BPF_JEQ | BPF_K, 0, 4, (uint32_t)nr);
	emit(BPF_LD | BPF_W | BPF_ABS, 0, 0, OFF_ARG(arg));
	emit(BPF_ALU | BPF_AND | BPF_K, 0, 0, mask);
	emit(BPF_JMP | BPF_JEQ | BPF_K, 0, 0, value);
	g_allow_fix2[g_nallow2++] = g_n - 1;
	g_kill_fix[g_nkill++] = g_n - 1;
}

static void build_filter(int trap)
{
	g_n = g_nallow = g_nkill = g_nallow2 = 0;
	emit(BPF_LD | BPF_W | BPF_ABS, 0, 0, OFF_ARCH);
	emit(BPF_JMP | BPF_JEQ | BPF_K, 1, 0, AUDIT_ARCH_ARM);
	unsigned arch_fail = g_n;
	emit(BPF_RET | BPF_K, 0, 0, 0); /* replaced by the kill/trap action below */
	emit(BPF_LD | BPF_W | BPF_ABS, 0, 0, OFF_NR);
	/* ioctl: only requests of type 'M' (the Vcodec driver's), bits 8..15 of the request */
#ifdef SYS_ioctl
	add_arg_rule(SYS_ioctl, 1, 0xff00, 'M' << 8);
	/* the argument rule loaded arg words: reload the syscall number for the rules that follow */
	emit(BPF_LD | BPF_W | BPF_ABS, 0, 0, OFF_NR);
#endif
#ifdef SYS_mmap2
	add_arg_rule(SYS_mmap2, 2, PROT_EXEC, 0);
	emit(BPF_LD | BPF_W | BPF_ABS, 0, 0, OFF_NR);
#endif
#ifdef SYS_fcntl64
	add_arg_rule(SYS_fcntl64, 1, 0xffffffff, 1034); /* F_GET_SEALS only: the memfd seal check */
	emit(BPF_LD | BPF_W | BPF_ABS, 0, 0, OFF_NR);
#endif
#ifdef SYS_fcntl
	add_arg_rule(SYS_fcntl, 1, 0xffffffff, 1034);
	emit(BPF_LD | BPF_W | BPF_ABS, 0, 0, OFF_NR);
#endif
#ifdef SYS_mprotect
	add_arg_rule(SYS_mprotect, 2, PROT_EXEC, 0);
	emit(BPF_LD | BPF_W | BPF_ABS, 0, 0, OFF_NR);
#endif
#ifdef SYS_read
	add_allow(SYS_read);
#endif
#ifdef SYS_write
	add_allow(SYS_write);
#endif
#ifdef SYS_writev
	add_allow(SYS_writev);
#endif
#ifdef SYS_readv
	add_allow(SYS_readv);
#endif
#ifdef SYS_close
	add_allow(SYS_close);
#endif
#ifdef SYS_dup
	add_allow(SYS_dup);
#endif
#ifdef SYS_lseek
	add_allow(SYS_lseek);
#endif
#ifdef SYS__llseek
	add_allow(SYS__llseek);
#endif
#ifdef SYS_restart_syscall
	add_allow(SYS_restart_syscall);
#endif
#ifdef SYS_tkill
	add_allow(SYS_tkill);
#endif
#ifdef SYS_tgkill
	add_allow(SYS_tgkill);
#endif
#ifdef SYS_rt_sigaction
	add_allow(SYS_rt_sigaction);
#endif
#ifdef SYS_futex
	add_allow(SYS_futex);
#endif
#ifdef SYS_futex_time64
	add_allow(SYS_futex_time64);
#endif
#ifdef SYS_clock_gettime
	add_allow(SYS_clock_gettime);
#endif
#ifdef SYS_clock_gettime64
	add_allow(SYS_clock_gettime64);
#endif
#ifdef SYS_gettimeofday
	add_allow(SYS_gettimeofday);
#endif
#ifdef SYS_gettid
	add_allow(SYS_gettid);
#endif
#ifdef SYS_getpid
	add_allow(SYS_getpid);
#endif
#ifdef SYS_nanosleep
	add_allow(SYS_nanosleep);
#endif
#ifdef SYS_clock_nanosleep
	add_allow(SYS_clock_nanosleep);
#endif
#ifdef SYS_clock_nanosleep_time64
	add_allow(SYS_clock_nanosleep_time64);
#endif
#ifdef SYS_rt_sigreturn
	add_allow(SYS_rt_sigreturn);
#endif
#ifdef SYS_sigreturn
	add_allow(SYS_sigreturn);
#endif
#ifdef SYS_exit
	add_allow(SYS_exit);
#endif
#ifdef SYS_exit_group
	add_allow(SYS_exit_group);
#endif
#ifdef SYS_brk
	add_allow(SYS_brk);
#endif
#ifdef SYS_munmap
	add_allow(SYS_munmap);
#endif
#ifdef SYS_mremap
	add_allow(SYS_mremap);
#endif
#ifdef SYS_madvise
	add_allow(SYS_madvise);
#endif
#ifdef SYS_recvmsg
	add_allow(SYS_recvmsg);
#endif
#ifdef SYS_sendmsg
	add_allow(SYS_sendmsg);
#endif
#ifdef SYS_poll
	add_allow(SYS_poll);
#endif
#ifdef SYS_ppoll
	add_allow(SYS_ppoll);
#endif
#ifdef SYS_ppoll_time64
	add_allow(SYS_ppoll_time64);
#endif
#ifdef SYS_sched_yield
	add_allow(SYS_sched_yield);
#endif
#ifdef SYS_rt_sigprocmask
	add_allow(SYS_rt_sigprocmask);
#endif
	unsigned kill = g_n;
	emit(BPF_RET | BPF_K, 0, 0, trap ? SECCOMP_RET_TRAP : SECCOMP_RET_KILL_PROCESS);
	unsigned allow = g_n;
	emit(BPF_RET | BPF_K, 0, 0, SECCOMP_RET_ALLOW);
	g_prog[arch_fail] = (struct sock_filter)BPF_STMT(BPF_RET | BPF_K, trap ? SECCOMP_RET_TRAP : SECCOMP_RET_KILL_PROCESS);
	for (unsigned i = 0; i < g_nallow; i++)
		g_prog[g_allow_fix[i]].jt = (uint8_t)(allow - g_allow_fix[i] - 1);
	for (unsigned i = 0; i < g_nallow2; i++)
		g_prog[g_allow_fix2[i]].jt = (uint8_t)(allow - g_allow_fix2[i] - 1);
	for (unsigned i = 0; i < g_nkill; i++)
		g_prog[g_kill_fix[i]].jf = (uint8_t)(kill - g_kill_fix[i] - 1);
	if (allow > 250)
		vd_die("seccomp jumps too far");
}

/* A tiny classic-BPF evaluator for --seccomp-selftest (qemu-user cannot install a filter). */
static uint32_t bpf_run(uint32_t nr, uint32_t arch, const uint32_t *args)
{
	uint32_t A = 0;
	for (unsigned pc = 0; pc < g_n; pc++) {
		struct sock_filter *f = &g_prog[pc];
		switch (f->code) {
		case BPF_LD | BPF_W | BPF_ABS:
			A = f->k == OFF_NR ? nr : f->k == OFF_ARCH ? arch : args[(f->k - 16) / 8];
			break;
		case BPF_ALU | BPF_AND | BPF_K: A &= f->k; break;
		case BPF_JMP | BPF_JEQ | BPF_K: pc += A == f->k ? f->jt : f->jf; break;
		case BPF_RET | BPF_K: return f->k;
		default: vd_die("selftest: opcode 0x%x", f->code);
		}
	}
	vd_die("selftest: fell off the program");
}

int vd_seccomp_selftest(void)
{
	build_filter(0);
	uint32_t z[6] = { 0 };
	int bad = 0;
#define EXPECT(what, got, want) do { if ((got) != (want)) { fprintf(stderr, "seccomp selftest FAIL: %s (got 0x%x)\n", what, got); bad++; } } while (0)
	uint32_t v[6] = { 0, 0x40044d22u, 0 }; /* ioctl 'M' (VC_ALLOC) */
	EXPECT("ioctl M", bpf_run(SYS_ioctl, AUDIT_ARCH_ARM, v), SECCOMP_RET_ALLOW);
	v[1] = 0x5401; /* TCGETS */
	EXPECT("ioctl T", bpf_run(SYS_ioctl, AUDIT_ARCH_ARM, v), SECCOMP_RET_KILL_PROCESS);
	v[2] = PROT_READ | PROT_WRITE;
	EXPECT("mmap2 rw", bpf_run(SYS_mmap2, AUDIT_ARCH_ARM, v), SECCOMP_RET_ALLOW);
	v[2] = PROT_READ | PROT_EXEC;
	EXPECT("mmap2 rx", bpf_run(SYS_mmap2, AUDIT_ARCH_ARM, v), SECCOMP_RET_KILL_PROCESS);
	EXPECT("mprotect rx", bpf_run(SYS_mprotect, AUDIT_ARCH_ARM, v), SECCOMP_RET_KILL_PROCESS);
	v[2] = PROT_READ;
	EXPECT("mprotect r", bpf_run(SYS_mprotect, AUDIT_ARCH_ARM, v), SECCOMP_RET_ALLOW);
	EXPECT("recvmsg", bpf_run(SYS_recvmsg, AUDIT_ARCH_ARM, z), SECCOMP_RET_ALLOW);
	EXPECT("exit_group", bpf_run(SYS_exit_group, AUDIT_ARCH_ARM, z), SECCOMP_RET_ALLOW);
	EXPECT("write", bpf_run(SYS_write, AUDIT_ARCH_ARM, z), SECCOMP_RET_ALLOW);
	v[1] = 1034; /* F_GET_SEALS */
	EXPECT("fcntl64 F_GET_SEALS", bpf_run(SYS_fcntl64, AUDIT_ARCH_ARM, v), SECCOMP_RET_ALLOW);
	v[1] = 4; /* F_SETFL */
	EXPECT("fcntl64 F_SETFL", bpf_run(SYS_fcntl64, AUDIT_ARCH_ARM, v), SECCOMP_RET_KILL_PROCESS);
	EXPECT("tgkill (abort)", bpf_run(SYS_tgkill, AUDIT_ARCH_ARM, z), SECCOMP_RET_ALLOW);
	EXPECT("restart_syscall", bpf_run(SYS_restart_syscall, AUDIT_ARCH_ARM, z), SECCOMP_RET_ALLOW);
	EXPECT("statx", bpf_run(SYS_statx, AUDIT_ARCH_ARM, z), SECCOMP_RET_KILL_PROCESS);
	EXPECT("openat", bpf_run(SYS_openat, AUDIT_ARCH_ARM, z), SECCOMP_RET_KILL_PROCESS);
	EXPECT("socket", bpf_run(SYS_socket, AUDIT_ARCH_ARM, z), SECCOMP_RET_KILL_PROCESS);
	EXPECT("execve", bpf_run(SYS_execve, AUDIT_ARCH_ARM, z), SECCOMP_RET_KILL_PROCESS);
	EXPECT("wrong arch", bpf_run(SYS_write, 0xc00000b7, z), SECCOMP_RET_KILL_PROCESS);
	build_filter(1);
	EXPECT("trap action", bpf_run(SYS_openat, AUDIT_ARCH_ARM, z), SECCOMP_RET_TRAP);
	printf("seccomp selftest: %u instructions, %s\n", g_n, bad ? "FAIL" : "PASS");
	return bad != 0;
}

static void on_sigsys(int sig, siginfo_t *si, void *ctx)
{
	(void)sig; (void)ctx;
	char b[64] = "techo5-vdec: SECCOMP TRAP syscall ";
	size_t n = strlen(b);
	int nr = si->si_syscall;
	char d[12];
	int k = 0;
	if (nr == 0)
		d[k++] = '0';
	while (nr > 0) { d[k++] = (char)('0' + nr % 10); nr /= 10; }
	while (k)
		b[n++] = d[--k];
	b[n++] = '\n';
	if (write(2, b, n) < 0) {}
	_exit(159);
}

static int install_seccomp(int trap)
{
	build_filter(trap);
	if (trap) {
		struct sigaction sa;
		memset(&sa, 0, sizeof(sa));
		sa.sa_sigaction = on_sigsys;
		sa.sa_flags = SA_SIGINFO;
		sigaction(SIGSYS, &sa, NULL);
	}
	if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0))
		return -1;
	struct sock_fprog p = { .len = (unsigned short)g_n, .filter = g_prog };
	if (prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &p))
		return -1;
	return 0;
}

/* ------------------------------------------------------------------ main loop */
static void query_caps(struct vd_loader *ld)
{
	get_api(ld, &S.api);
	S.api.query(3, NULL, &S.chip);
	static const struct { uint32_t fmt; } f[2] = { { FMT_H264 }, { FMT_HEVC } };
	for (int i = 0; i < 2; i++) {
		uint32_t in[16], out[16];
		memset(in, 0, sizeof(in));
		memset(out, 0, sizeof(out));
		in[0] = f[i].fmt;
		in[4] = 1920;
		in[5] = 1088;
		if (!S.api.query(1, in, out) && out[4] && out[5]) {
			S.codecs |= 1u << i;
			if (out[4] > S.max_w) S.max_w = out[4];
			if (out[5] > S.max_h) S.max_h = out[5];
		}
	}
	VLOG(1, "capabilities: chip %u codecs 0x%x max %ux%u", S.chip, S.codecs, S.max_w, S.max_h);
}

int vd_server(struct vd_loader *ld, int use_seccomp, int trap)
{
	query_caps(ld);
	S.base_dma = vd_dma_live;
	if (use_seccomp) {
		if (install_seccomp(trap)) {
			VLOG(0, "seccomp install failed: %s", strerror(errno));
			return 1;
		}
		VLOG(1, "seccomp filter installed (%u instructions, %s)", g_n, trap ? "trap" : "kill");
	} else
		VLOG(0, "WARNING: running without seccomp");
	for (;;) {
		struct req q;
		union { char b[CMSG_SPACE(MAX_SLOTS * sizeof(int))]; struct cmsghdr a; } cb;
		struct iovec iov = { &q, sizeof(q) };
		struct msghdr m = { .msg_iov = &iov, .msg_iovlen = 1, .msg_control = cb.b, .msg_controllen = sizeof(cb.b) };
		ssize_t n;
		do
			n = recvmsg(SOCK_FD, &m, MSG_CMSG_CLOEXEC);
		while (n < 0 && errno == EINTR);
		if (n <= 0)
			break; /* EOF (echod went away) or a socket error */
		int fds[MAX_SLOTS], nfds = 0;
		for (struct cmsghdr *c = CMSG_FIRSTHDR(&m); c; c = CMSG_NXTHDR(&m, c))
			if (c->cmsg_level == SOL_SOCKET && c->cmsg_type == SCM_RIGHTS) {
				int cnt = (int)((c->cmsg_len - CMSG_LEN(0)) / sizeof(int));
				for (int i = 0; i < cnt; i++) {
					int fd;
					memcpy(&fd, CMSG_DATA(c) + i * sizeof(int), sizeof(int));
					if (nfds < MAX_SLOTS)
						fds[nfds++] = fd;
					else
						close(fd);
				}
			}
		int rc;
		if (n != (ssize_t)sizeof(q) || (m.msg_flags & (MSG_TRUNC | MSG_CTRUNC)))
			rc = reply(SOCK_FD, -EINVAL, NULL, "bad request size %zd or too many fds", n);
		else
			switch (q.op) {
			case OP_HELLO: rc = do_hello(SOCK_FD, &q); break;
			case OP_OPEN: rc = do_open(SOCK_FD, &q, fds, nfds); break;
			case OP_ATTACH: rc = do_attach(SOCK_FD, &q, fds, nfds); break;
			case OP_DECODE: rc = do_decode(SOCK_FD, &q); break;
			case OP_DRAIN: rc = do_drain(SOCK_FD, &q); break;
			case OP_CLOSE: rc = do_close(SOCK_FD); break;
			default: rc = reply(SOCK_FD, -EINVAL, NULL, "unknown op %u", q.op);
			}
		for (int i = 0; i < nfds; i++)
			if (fds[i] >= 0)
				close(fds[i]);
		if (rc)
			break;
	}
	int leaked = close_stream();
	VLOG(1, "server exit (leaked %d, dma_live %d)", leaked, vd_dma_live - S.base_dma);
	return 0;
}
