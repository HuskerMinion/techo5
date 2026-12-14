/* techo5-vdec: command line. --probe loads the vendor libraries and asks them what they can decode without
 * touching hardware; --decode-file runs one Annex-B H.264/HEVC access unit through the hardware decoder on
 * /dev/Vcodec and dumps the MM21 frame. See README.md. */
#define _GNU_SOURCE
#include <errno.h>
#include <signal.h>
#include <ucontext.h>
#include <fcntl.h>
#include <stdarg.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <time.h>
#include <unistd.h>
#include "vdec.h"
#include "stream.h"
#include "decode.h"
#include "server.h"

int vd_verbose;


static void say(const char *fmt, ...) __attribute__((format(printf, 1, 2)));
static FILE *g_txt;
static int g_quiet; /* server mode: stdout is not a log */
static void say(const char *fmt, ...)
{
	va_list ap;
	if (g_quiet)
		return;
	va_start(ap, fmt);
	vprintf(fmt, ap);
	va_end(ap);
	if (g_txt) {
		va_start(ap, fmt);
		vfprintf(g_txt, fmt, ap);
		va_end(ap);
	}
}

static void words(const char *what, const uint32_t *w, int n)
{
	say("%s:", what);
	for (int i = 0; i < n; i++)
		say(" %u", w[i]);
	say("\n");
}

/* ------------------------------------------------------------------ probe */
static int do_probe(struct vd_loader *ld)
{
	struct api a;
	get_api(ld, &a);
	say("exports: eVDecDrvQueryCapability eVDecDrvCreate eVDecDrvInit eVDecDrvDecodeEx eVDecDrvGetParam "
	    "eVDecDrvSetParam eVDecDrvDeInit eVDecDrvRelease: all found\n");
	uint32_t v[16];
	memset(v, 0, sizeof(v));
	int r = a.query(0, NULL, v);
	say("QueryCapability(0) ret=%d out=%u\n", r, v[0]);
	memset(v, 0, sizeof(v));
	r = a.query(3, NULL, v);
	say("QueryCapability(3 chip) ret=%d out=%u (19 is MT8163)\n", r, v[0]);
	memset(v, 0, sizeof(v));
	r = a.query(2, NULL, v);
	say("QueryCapability(2 alignment) ret=%d", r);
	words("", v, 4);
	static const struct { const char *n; uint32_t f; } fmts[] = { { "H.264", FMT_H264 }, { "HEVC", FMT_HEVC },
		{ "MPEG-4", 0x40 }, { "MPEG-2", 0x20 } };
	for (unsigned i = 0; i < sizeof(fmts) / sizeof(fmts[0]); i++) {
		uint32_t in[16], out[16];
		memset(in, 0, sizeof(in));
		memset(out, 0, sizeof(out));
		in[0] = fmts[i].f;
		in[4] = 1920; /* the width and height asked about; the library rejects 0 */
		in[5] = 1088;
		r = a.query(1, in, out);
		say("QueryCapability(1 %s) ret=%d: format=%u profile=%u level=%u resolution=%u max=%ux%u "
		    "stride_align=%u slice_align=%u pixel_format=%u\n",
		    fmts[i].n, r, out[0], out[1], out[2], out[3], out[4], out[5], out[6], out[7], out[8]);
	}
	return 0;
}


static int dump_frame(struct frame *f, const char *out)
{
	__sync_synchronize();
	FILE *o = fopen(out, "wb");
	if (!o || fwrite(f->b.va, 1, g_fsize, o) != g_fsize) {
		if (o)
			fclose(o);
		return -1;
	}
	fclose(o);
	say("frame_file=%s\n", out);
	return 0;
}


/* run state shared by the drain helpers */
struct run {
	struct api a;
	void *h;
	FILE *md5;
	const char *out;
	int dump_idx;      /* display index to dump as MM21, -1 none */
	int hevc;
	uint32_t cx, cy, cw, ch; /* output rectangle in luma samples */
	uint8_t *nv12;
	int displayed, dumped, bad, md5_err;
};

static void emit_frame(struct run *r, struct frame *f)
{
	frame_sync(f);
	__sync_synchronize();
	if (r->md5 && r->nv12) {
		struct md5 m;
		char hex[33];
		mm21_to_nv12(f->b.va, g_bufw, g_ysize, r->cx, r->cy, r->cw, r->ch, r->nv12);
		md5_init(&m);
		md5_update(&m, r->nv12, (size_t)r->cw * r->ch * 3 / 2);
		md5_hex(&m, hex);
		if (fprintf(r->md5, "%s\n", hex) < 0)
			r->md5_err = 1;
	}
	if (r->out && r->displayed == r->dump_idx && !dump_frame(f, r->out))
		r->dumped = 1;
	r->displayed++;
}

static int g_keep_going; /* host tracing only: go on after a failed AU */

static void display_cb(void *ctx, struct frame *f) { emit_frame(ctx, f); }
static int drain(struct run *r) { return dec_drain(&r->a, r->h, display_cb, r, &r->bad); }
static void busy_cb(void *ctx) { drain(ctx); }
static int pass_cb(void *ctx) { return drain(ctx); }

static int do_decode(struct vd_loader *ld, const char *in, const char *out, int hevc, int whole_au, unsigned w, unsigned h,
		     const char *md5file, int dump_idx, int nframes)
{
	struct run R;
	memset(&R, 0, sizeof(R));
	struct api *a = &R.a;
	get_api(ld, a);
	int rc = 1, inited = 0, created = 0, decode_fail = 0, r = 0;
	void *h_drv = NULL;
	uint32_t pw = 0, ph = 0, bw = 0, bh = 0, crop[16] = { 0 };
	uint8_t *data = NULL;
	struct au *aus = NULL;
	struct bufinfo bs[2] = { { 0 }, { 0 } };
	FILE *fi = fopen(in, "rb");
	if (!fi)
		vd_die("cannot open %s", in);
	fseek(fi, 0, SEEK_END);
	long len = ftell(fi);
	fseek(fi, 0, SEEK_SET);
	data = malloc(len + 1);
	if (len <= 16 || !data || fread(data, 1, len, fi) != (size_t)len)
		vd_die("cannot read %s", in);
	fclose(fi);
	if (out) {
		char txt[600];
		snprintf(txt, sizeof(txt), "%s.txt", out);
		g_txt = fopen(txt, "w");
	}
	if (md5file && !(R.md5 = fopen(md5file, "w")))
		vd_die("cannot write %s", md5file);
	R.out = out;
	R.dump_idx = out ? dump_idx : -1;
	R.hevc = hevc;
	R.h = NULL;
	long vcl = stream_first_vcl(data, len, hevc);
	if (vcl <= 0)
		vd_die("%s: no parameter sets before the first slice (need Annex-B SPS+PPS+IDR)", in);
	size_t nau;
	if (whole_au) {
		nau = stream_split(data, len, hevc, NULL, 0);
		aus = calloc(nau + 1, sizeof(*aus));
		if (!aus || !nau || stream_split(data, len, hevc, aus, nau) != nau)
			vd_die("%s: cannot split into access units", in);
	} else { /* --slices-only: the slices of the first picture, no parameter sets (the old M0 path) */
		nau = 1;
		aus = calloc(1, sizeof(*aus));
		aus[0].off = vcl;
		aus[0].len = len - vcl;
	}
	size_t maxau = 0;
	for (size_t i = 0; i < nau; i++)
		if (aus[i].len > maxau)
			maxau = aus[i].len;
	struct spsinfo sps;
	int have_sps = stream_sps(data, len, hevc, &sps);
	say("input=%s bytes=%ld codec=%s config_bytes=%ld access_units=%zu largest_au=%zu\n", in, len, hevc ? "hevc" : "h264", vcl,
	    nau, maxau);
	if (!have_sps)
		say("sps: %s; falling back to the library's picture size for the output rectangle\n",
		    sps.found ? "found but not parseable (truncated or implausible)" : "none found");
	else
		say("sps: coded=%ux%u crop_origin=%u,%u picture=%ux%u\n", sps.coded_w, sps.coded_h, sps.x0, sps.y0, sps.w, sps.h);

	uint32_t chip = 0;
	a->query(3, NULL, &chip);
	say("chip=%u\n", chip);

	for (int i = 0; i < 2; i++) {
		bs[i].size = ALIGN(maxau > (size_t)vcl ? maxau + 2048 : (size_t)vcl + 2048, 4096);
		bs[i].va = vd_dma_alloc(bs[i].size, &bs[i].iova);
		if (!bs[i].va) {
			say("FAIL: bitstream buffer allocation failed\n");
			goto done;
		}
	}
	r = a->create(&h_drv, hevc ? FMT_HEVC : FMT_H264);
	say("Create ret=%d handle=%p\n", r, h_drv);
	if (r || !h_drv)
		goto done;
	created = 1;
	R.h = h_drv;
	if (w && h) {
		uint32_t sz[2] = { w, h }; /* layout not verified: the library stores two 16-bit values */
		r = a->setp(h_drv, 19, sz, NULL);
		say("SetParam(19 framesize %ux%u) ret=%d\n", w, h, r);
	}
	/* SetParam types 23 (output callback) and 6 (decode mode) need the inner decoder handle that
	 * Init creates (h[0x2c]); before Init type 6 is a silent no-op and type 23 only logs
	 * "Invalid input argument" while still returning 0. They are issued after Init below. */

	uint8_t ring[128];
	uint32_t seq[16];
	memset(seq, 0, sizeof(seq));
	fill_bs(ring, &bs[0], data, vcl, hevc);
	r = a->init(h_drv, ring, seq);
	say("Init ret=%d\n", r);
	words("seqinfo(buf_w buf_h pic_w pic_h profile level ...)", seq, 8);
	inited = r == 0;
	if (!inited)
		goto done;
	vd_log_errors = 0; /* the library logs "open OK" at ERROR priority; count only what comes after Init */
	{
		struct { void *user; uint32_t reserved; void *fn; } cbs = { NULL, 0, (void *)cb_get_output };
		int e0 = vd_log_errors;
		r = a->setp(h_drv, 23, &cbs, NULL);
		say("SetParam(23 callback) ret=%d lib_errors=%d\n", r, vd_log_errors - e0);
		if (r || vd_log_errors != e0) {
			say("FAIL: output-buffer callback was not registered (ret %d): %s\n", r,
			    vd_log_errors != e0 ? vd_log_last_error : "no library message");
			goto done;
		}
		uint32_t mode[3] = { 0, 0, 0 };
		r = a->setp(h_drv, 6, mode, NULL);
		say("SetParam(6 decode mode) ret=%d\n", r);
	}
	/* seqinfo words 0..1 are the aligned BUFFER size (lib log u4Width/u4Height), words 2..3 the PICTURE size
	 * (u4PicWidth/u4PicHeight); picinfo agrees. Taken from the library's own log on the unit, not yet from disassembly. */
	bw = seq[0], bh = seq[1];
	pw = seq[2] ? seq[2] : w, ph = seq[3] ? seq[3] : h;
	if (!bw) bw = ALIGN(pw, hevc ? 64 : 16);
	if (!bh) bh = ALIGN(ph, hevc ? 64 : 32);
	if (bw > MAX_W || bh > MAX_H || pw > MAX_W || ph > MAX_H || w > MAX_W || h > MAX_H) {
		say("FAIL: frame size above the %ux%u limit: buffer %ux%u, picture %ux%u, --width/--height %ux%u\n", MAX_W, MAX_H, bw, bh,
		    pw, ph, w, h);
		goto done;
	}
	if (!bw || !bh || bw < pw || bh < ph) {
		say("FAIL: unusable frame size: buffer %ux%u, picture %ux%u (pass --width and --height if both are 0)\n",
		    bw, bh, pw, ph);
		goto done;
	}
	{
		uint32_t aw = ALIGN(pw, hevc ? 64 : 16), ah = ALIGN(ph, hevc ? 64 : 32);
		uint64_t fsz = ALIGN((uint64_t)bw * bh, 512) + (uint64_t)bw * bh / 2;
		int n = nframes ? nframes : DEF_FRAMES;
		if (n < 4)
			n = 4;
		if (n > MAXFR)
			n = MAXFR;
		if ((uint64_t)n * fsz > POOL_CAP_BYTES) /* also for --frames: the unit has about 1 GB */
			n = (int)(POOL_CAP_BYTES / fsz);
		if (n < 4) {
			say("FAIL: frame size %ux%u leaves fewer than 4 frames under the %llu MiB pool cap\n", bw, bh, POOL_CAP_BYTES >> 20);
			goto done;
		}
		if (!g_nfr && pool_alloc(bw, bh, ALIGN((uint64_t)aw * ah, 512) + (uint64_t)aw * ah / 2, n)) {
			say("FAIL: output frame allocation failed\n");
			goto done;
		}
	}
	say("geometry: pic=%ux%u buf=%ux%u y_size=%u frame_size=%u frames=%d (%u MiB)\n", pw, ph, bw, bh, g_ysize, g_fsize, g_nfr,
	    (unsigned)((uint64_t)g_nfr * g_fsize >> 20));
	uint32_t pic[64];
	memset(pic, 0, sizeof(pic));
	r = a->getp(h_drv, 4, NULL, pic);
	say("GetParam(4 picinfo) ret=%d\n", r);
	words("picinfo", pic, 12);
	r = a->getp(h_drv, 7, NULL, crop);
	say("GetParam(7 crop) ret=%d\n", r);
	words("crop(0 1279 0 719 on 1280x720: left right top bottom, inclusive; theory)", crop, 4);

	/* output rectangle: the SPS cropping rectangle (what ffmpeg outputs); without a readable SPS the library's picture size */
	R.cx = have_sps ? sps.x0 : 0, R.cy = have_sps ? sps.y0 : 0;
	R.cw = have_sps ? sps.w : pw, R.ch = have_sps ? sps.h : ph;
	R.cx &= ~1u, R.cy &= ~1u, R.cw &= ~1u, R.ch &= ~1u;
	if (!R.cw || !R.ch || R.cx > bw || R.cw > bw - R.cx || R.cy > bh || R.ch > bh - R.cy) {
		say("FAIL: output rectangle %ux%u+%u+%u does not fit the %ux%u buffer\n", R.cw, R.ch, R.cx, R.cy, bw, bh);
		goto done;
	}
	say("output: %ux%u at %u,%u (NV12 frame %u bytes)\n", R.cw, R.ch, R.cx, R.cy, (unsigned)((uint64_t)R.cw * R.ch * 3 / 2));
	say("out_x=%u\nout_y=%u\nout_w=%u\nout_h=%u\n", R.cx, R.cy, R.cw, R.ch); /* the SPS-cropped picture, for --bench-detile */
	if (R.md5 && !(R.nv12 = malloc((size_t)R.cw * R.ch * 3 / 2))) {
		say("FAIL: out of memory for the NV12 staging buffer\n");
		goto done;
	}

	/* The decoder's slice parser only knows the SPS/PPS it saw in DecodeEx itself (Init's copy is separate):
	 * a slice-only AU fails with "PPS not found" (parseSliceHeaderInfo returns -16) and DecodeEx still returns 0.
	 * So each AU is sent whole, with the parameter sets that precede its slices. */
	double decode_ms = 0;
	int decoded = 0, retries = 0, partial = 0, dec_err = 0;
	for (size_t i = 0; i < nau && (!decode_fail || g_keep_going); i++) {
		int ret = -1, tries;
		(void)tries;
		if (have_sps) { /* a repeated SPS is fine; a different one means a new stream (the caller restarts the helper) */
			struct spsinfo cur;
			stream_sps(data + aus[i].off, aus[i].len, hevc, &cur);
			if (cur.found && (!cur.ok || cur.coded_w != sps.coded_w || cur.coded_h != sps.coded_h || cur.x0 != sps.x0 ||
					  cur.y0 != sps.y0 || cur.w != sps.w || cur.h != sps.h || cur.bit_depth != sps.bit_depth ||
					  cur.chroma != sps.chroma)) {
				say("FAIL: resolution change at AU %zu: %s (now coded %ux%u, picture %ux%u+%u+%u, depth %u, chroma %u; first coded "
				    "%ux%u, picture %ux%u+%u+%u, depth %u, chroma %u)\n", i, cur.ok ? "SPS differs from the first" : "unparseable SPS",
				    cur.coded_w, cur.coded_h, cur.w, cur.h, cur.x0, cur.y0, cur.bit_depth, cur.chroma, sps.coded_w, sps.coded_h,
				    sps.w, sps.h, sps.x0, sps.y0, sps.bit_depth, sps.chroma);
				decode_fail = 1;
				break;
			}
		}
		size_t aoff = aus[i].off, alen = aus[i].len;
		ret = dec_feed(a, h_drv, ring, &bs[i & 1], data + aoff, alen, hevc, busy_cb, &R, &retries, &partial, &decode_ms);
		tries = retries;
		VLOG(1, "AU %zu (%zu bytes, %u slices): DecodeEx ret=%d after %d retries", i, aus[i].len, aus[i].nvcl, ret, tries);
		if (ret != 0) {
			say("FAIL: AU %zu: DecodeEx ret=%d%s%s\n", i, ret,
			    ret == 3 || ret == 4 ? " (busy/partial) after the maximum number of calls" : "", g_keep_going ? "" : " (stopping)");
			decode_fail = dec_err = 1;
			if (g_starved)
				say("note: the output callback ran out of pool frames %d time(s) (try --frames)\n", g_starved);
			if (g_keep_going)
				continue;
			break;
		}
		decoded++;
		drain(&R);
		if (R.bad) { /* starvation the retry recovered from is only counted, not a failure */
			say("FAIL: AU %zu: frame bookkeeping error (bad=%d)\n", i, R.bad);
			decode_fail = dec_err = 1;
		}
	}
	/* end of stream: flush (DecodeEx(NULL)) and drain, repeated while frames keep coming out, bounded by pool size + margin */
	if (!dec_err || g_keep_going) {
		dec_flush(a, h_drv, pass_cb, &R, &decode_ms);
	}
	for (int k = 0; k < 3; k++)
		drain(&R); /* anything the library still returns after the flush */
	int leaked = 0;
	for (int i = 0; i < g_nfr; i++)
		leaked += g_fr[i].out;
	say("DecodeEx busy retries=%d partial_calls=%d starved=%d bad=%d\n", retries, partial, g_starved, R.bad);
	say("frames_decoded=%d frames_displayed=%d ms_per_frame=%.2f leaked=%d\n", decoded, R.displayed,
	    decoded ? decode_ms / decoded : 0.0, leaked);
	if (R.displayed != decoded)
		say("note: %d access units accepted, %d frames displayed (a legal stream may drop frames; the md5 compare is the check)\n",
		    decoded, R.displayed);
	if (decode_fail || decoded != (int)nau || R.displayed <= 0 || leaked || R.bad || R.md5_err)
		say("FAIL: accepted %d of %zu access units, displayed %d, leaked %d, bad %d, md5 write error %d\n", decoded, nau,
		    R.displayed, leaked, R.bad, R.md5_err);
	else
		rc = 0;
	if (R.out && R.dump_idx >= 0 && !R.dumped) {
		say("FAIL: frame %d was not displayed, no dump written\n", R.dump_idx);
		rc = 1;
	}
done:
	say("pic_width=%u\npic_height=%u\nbuf_width=%u\nbuf_height=%u\ny_size=%u\nframe_size=%u\nformat=MM21\n",
	    pw, ph, bw, bh, g_ysize, g_fsize);
	say("crop=%u,%u,%u,%u\ndecoded=%d\nlib_errors=%d\n", crop[0], crop[1], crop[2], crop[3], R.dumped || R.displayed > 0,
	    vd_log_errors);
	if (rc && !R.displayed && vd_log_errors)
		say("FAIL: no frame, last library error: %s\n", vd_log_last_error);
	if (inited) {
		r = a->deinit(h_drv);
		say("DeInit ret=%d\n", r);
	}
	if (created) {
		r = a->release(h_drv);
		say("Release ret=%d\n", r);
	}
	pool_free();
	for (int i = 0; i < 2; i++)
		if (bs[i].va)
			vd_dma_free(bs[i].va, bs[i].size, bs[i].iova);
	if (R.md5 && fclose(R.md5))
		rc = 1;
	free(R.nv12);
	free(aus);
	free(data);
	if (g_txt)
		fclose(g_txt);
	return rc;
}

/* ------------------------------------------------------------------ crash report */
static struct vd_loader *g_crash_ld;
static void wr(const char *s) { size_t n = 0; while (s[n]) n++; if (write(2, s, n) < 0) {} }
static void wr_hex(unsigned long v)
{
	char b[11] = "0x00000000";
	for (int i = 0; i < 8; i++)
		b[9 - i] = "0123456789abcdef"[(v >> (4 * i)) & 15];
	wr(b);
}
static void wr_loc(const char *what, unsigned long a)
{
	struct vd_lib *best = NULL;
	wr(what); wr(" "); wr_hex(a);
	if (g_crash_ld) {
		for (unsigned i = 0; i < g_crash_ld->nlib; i++) {
			struct vd_lib *l = &g_crash_ld->lib[i];
			if (a >= l->map_base && a - l->map_base < l->map_size && (!best || l->map_base > best->map_base))
				best = l; /* the library whose real mapped range holds the address */
		}
		if (best) {
			wr(" = "); wr(best->name); wr("+"); wr_hex(a - best->bias);
		}
	}
	wr("\n");
}
static void on_crash(int sig, siginfo_t *si, void *ctx)
{
	ucontext_t *uc = ctx;
	wr(sig == SIGSEGV ? "techo5-vdec: SIGSEGV\n" : "techo5-vdec: SIGBUS\n");
	wr_loc("  fault address", (unsigned long)si->si_addr);
	wr_loc("  pc", uc->uc_mcontext.arm_pc);
	wr_loc("  lr", uc->uc_mcontext.arm_lr);
	wr_loc("  sp", uc->uc_mcontext.arm_sp);
	unsigned long regs[13] = { uc->uc_mcontext.arm_r0, uc->uc_mcontext.arm_r1, uc->uc_mcontext.arm_r2, uc->uc_mcontext.arm_r3,
		uc->uc_mcontext.arm_r4, uc->uc_mcontext.arm_r5, uc->uc_mcontext.arm_r6, uc->uc_mcontext.arm_r7,
		uc->uc_mcontext.arm_r8, uc->uc_mcontext.arm_r9, uc->uc_mcontext.arm_r10, uc->uc_mcontext.arm_fp, uc->uc_mcontext.arm_ip };
	for (int i = 0; i < 13; i++) { wr("  r"); char d[3] = { (char)('0' + i / 10), (char)('0' + i % 10), 0 }; wr(d + (i < 10)); wr("="); wr_hex(regs[i]); wr("\n"); }
	_exit(139);
}

/* --bench-detile N frame.mm21: time only the de-tile (MM21 to packed NV12, crop applied) of a dumped frame,
 * N times each for the plain and the tile-by-tile function, from frame.mm21.txt's geometry; checks they agree. */
static const char *g_nv12_out;
static unsigned g_crop[4], g_have_crop;
static int g_nv12_half;

static int bench_detile(const char *file, int n)
{
	char txt[600], line[256];
	unsigned bw = 0, bh = 0, pw = 0, ph = 0, cl = 0, cr = 0, ct = 0, cb = 0, ox = 0, oy = 0, ow0 = 0, oh0 = 0;
	snprintf(txt, sizeof(txt), "%s.txt", file);
	FILE *t = fopen(txt, "r");
	while (t && fgets(line, sizeof(line), t)) {
		sscanf(line, "buf_width=%u", &bw);
		sscanf(line, "buf_height=%u", &bh);
		sscanf(line, "pic_width=%u", &pw);
		sscanf(line, "pic_height=%u", &ph);
		sscanf(line, "crop=%u,%u,%u,%u", &cl, &cr, &ct, &cb);
		sscanf(line, "out_x=%u", &ox);
		sscanf(line, "out_y=%u", &oy);
		sscanf(line, "out_w=%u", &ow0);
		sscanf(line, "out_h=%u", &oh0);
	}
	if (t)
		fclose(t);
	if (!bw || !bh || !pw || !ph || bw % 16 || bh % 32 || n < 0)
		vd_die("%s: need geometry (buf_width, buf_height, pic_width, pic_height) in %s", file, txt);
	/* The picture is the SPS-cropped one: --crop X Y W H, else out_x/y/w/h of the .txt (written since the helper
	 * writes them), else (an older .txt) the library's picture: its crop line is left, right, top, bottom,
	 * inclusive, and its size is the buffer's for 1080p (1088 high), which the player must not see. */
	uint32_t x0 = cl & ~1u, y0 = ct & ~1u, w = pw & ~1u, h = ph & ~1u;
	if (g_have_crop)
		x0 = g_crop[0] & ~1u, y0 = g_crop[1] & ~1u, w = g_crop[2] & ~1u, h = g_crop[3] & ~1u;
	else if (ow0 && oh0)
		x0 = ox & ~1u, y0 = oy & ~1u, w = ow0 & ~1u, h = oh0 & ~1u;
	else
		say("note: %s.txt has no out_w/out_h and the library's picture is %ux%u; pass --crop X Y W H for the SPS crop\n", file, pw, ph);
	size_t fsize = (size_t)bw * bh * 3 / 2;
	uint8_t *src = malloc(fsize), *o1 = malloc((size_t)w * h * 3 / 2), *o2 = malloc((size_t)w * h * 3 / 2);
	FILE *f = fopen(file, "rb");
	if (!src || !o1 || !o2 || !f || fread(src, 1, fsize, f) != fsize || x0 + w > bw || y0 + h > bh)
		vd_die("cannot read %s (%zu bytes) or crop does not fit", file, fsize);
	fclose(f);
	uint32_t ow, oh;
	mm21_half_size(w, h, &ow, &oh);
	uint8_t *o3 = malloc((size_t)ow * oh * 3 / 2);
	if (!o3)
		vd_die("out of memory");
	int half_err = 0;
	double best[3] = { 1e9, 1e9, 1e9 }, sum[3] = { 0, 0, 0 };
	for (int k = 0; k < 3; k++)
		for (int i = 0; i < n; i++) {
			double t0 = now_ms();
			if (k == 2)
				half_err |= mm21_to_nv12_half(src, bw, bw * bh, x0, y0, w, h, o3);
			else if (k)
				mm21_to_nv12_fast(src, bw, bw * bh, x0, y0, w, h, o2);
			else
				mm21_to_nv12(src, bw, bw * bh, x0, y0, w, h, o1);
			double d = now_ms() - t0;
			sum[k] += d;
			if (d < best[k])
				best[k] = d;
		}
	if (half_err)
		vd_die("the half-size detile could not get its memory");
	if (n)
		printf("detile %ux%u (buffer %ux%u) at %u,%u, %d runs: plain avg %.2f min %.2f ms; tile-by-tile avg %.2f min %.2f ms (%s); "
		       "half (%ux%u) avg %.2f min %.2f ms\n",
		       w, h, bw, bh, x0, y0, n, sum[0] / n, best[0], sum[1] / n, best[1],
		       memcmp(o1, o2, (size_t)w * h * 3 / 2) ? "RESULTS DIFFER" : "same result", ow, oh, sum[2] / n, best[2]);
	if (g_nv12_out) {
		if (!n) {
			mm21_to_nv12_fast(src, bw, bw * bh, x0, y0, w, h, o2);
			half_err |= mm21_to_nv12_half(src, bw, bw * bh, x0, y0, w, h, o3);
		}
		size_t len = g_nv12_half ? (size_t)ow * oh * 3 / 2 : (size_t)w * h * 3 / 2;
		FILE *o = fopen(g_nv12_out, "wb");
		if (!o || fwrite(g_nv12_half ? o3 : o2, 1, len, o) != len || fclose(o))
			vd_die("cannot write %s", g_nv12_out);
		printf("wrote %s: NV12 %ux%u (%zu bytes)%s\n", g_nv12_out, g_nv12_half ? ow : w, g_nv12_half ? oh : h, len,
		       g_nv12_half ? ", halved" : "");
	}
	return 0;
}

/* ------------------------------------------------------------------ main */
static void usage(void)
{
	fputs("usage: techo5-vdec --libdir DIR --probe [--devinfo zero] [--prop key=value] [-v|-vv]\n"
	      "       techo5-vdec --libdir DIR --decode-file in.h264|in.h265 [--out frame.mm21 [--dump N]] [--md5 FILE]\n"
	      "                   [--codec h264|hevc] [--frames N] [--width W --height H] [--slices-only] [--dev /dev/Vcodec]\n"
	      "       techo5-vdec --bench-detile N frame.mm21 [--crop X Y W H] [--nv12-out FILE [--half]]   (time the de-tile of a dumped frame, plain,\n"
	      "                   tile-by-tile and half size; N 0 only writes FILE, the NV12 (halved) frame; needs frame.mm21.txt)\n"
	      "       techo5-vdec --libdir DIR --server [--seccomp-trap | --no-seccomp] [--no-limits] [--no-cached-frames] [--stage-copy]   (PROTOCOL.md: socket fd 3, /dev/Vcodec fd 4, devinfo memfd fd 5)\n"
	      "       techo5-vdec --selftest | --seccomp-selftest\n", stderr);
	exit(1);
}

int main(int argc, char **argv)
{
	const char *libdir = NULL, *infile = NULL, *outfile = NULL, *dev = "/dev/Vcodec";
	const char *md5file = NULL, *bench_file = NULL;
	int bench_n = 0;
	int server = 0, no_limits = 0, use_seccomp = 1, trap = 0, sc_selftest = 0;
	int probe = 0, selftest = 0, hevc = 0, whole = 1, dump_idx = 0, nframes = 0;
	unsigned w = 0, h = 0;
	for (int i = 1; i < argc; i++) {
		const char *a = argv[i];
		int more = i + 1 < argc;
		if (!strcmp(a, "--libdir") && more) libdir = argv[++i];
		else if (!strcmp(a, "--probe")) probe = 1;
		else if (!strcmp(a, "--server")) server = 1;
		else if (!strcmp(a, "--seccomp-trap")) trap = 1;
		else if (!strcmp(a, "--no-seccomp")) use_seccomp = 0;
		else if (!strcmp(a, "--stage-copy")) vd_stage_copy = 1;
		else if (!strcmp(a, "--no-limits")) no_limits = 1;
		else if (!strcmp(a, "--no-cached-frames")) vd_cached_ok = 0;
		else if (!strcmp(a, "--seccomp-selftest")) sc_selftest = 1;
		else if (!strcmp(a, "--selftest")) selftest = 1;
		else if (!strcmp(a, "--decode-file") && more) infile = argv[++i];
		else if (!strcmp(a, "--out") && more) outfile = argv[++i];
		else if (!strcmp(a, "--keep-going")) g_keep_going = 1;
		else if (!strcmp(a, "--nv12-out") && more) g_nv12_out = argv[++i];
		else if (!strcmp(a, "--half")) g_nv12_half = 1;
		else if (!strcmp(a, "--crop") && i + 4 < argc) {
			for (int k = 0; k < 4; k++) g_crop[k] = atoi(argv[++i]);
			g_have_crop = 1;
		}
		else if (!strcmp(a, "--bench-detile") && i + 2 < argc) { bench_n = atoi(argv[++i]); bench_file = argv[++i]; }
		else if (!strcmp(a, "--md5") && more) md5file = argv[++i];
		else if (!strcmp(a, "--dump") && more) dump_idx = atoi(argv[++i]);
		else if (!strcmp(a, "--frames") && more) nframes = atoi(argv[++i]);
		else if (!strcmp(a, "--width") && more) w = atoi(argv[++i]);
		else if (!strcmp(a, "--height") && more) h = atoi(argv[++i]);
		else if (!strcmp(a, "--codec") && more) hevc = !strcmp(argv[++i], "hevc");
		else if (!strcmp(a, "--whole-au")) whole = 1;
		else if (!strcmp(a, "--slices-only")) whole = 0;
		else if (!strcmp(a, "--dev") && more) dev = argv[++i];
		else if (!strcmp(a, "--devinfo") && more) vd_devinfo_mode = argv[++i];
		else if (!strcmp(a, "--prop") && more) vd_prop_set(argv[++i]);
		else if (!strcmp(a, "-v")) vd_verbose = 1;
		else if (!strcmp(a, "-vv")) vd_verbose = 2;
		else usage();
	}
	if (server && !no_limits) {
		/* The first thing a server does, before any library is loaded: its own limits (echod sets them again after
		 * the start, but cannot set them before the exec). oom_score_adj is best effort: a chroot has no /proc, and
		 * echod writes it from outside. */
		/* no RLIMIT_FSIZE: a write to a stderr that is a file would raise SIGXFSZ; the sandbox has no writable file anyway */
		static const struct { int res; rlim_t v; } lim[] = { { RLIMIT_AS, 384ull << 20 }, { RLIMIT_CORE, 0 },
			{ RLIMIT_NOFILE, 64 }, { RLIMIT_NPROC, 8 } };
		for (unsigned i = 0; i < sizeof(lim) / sizeof(lim[0]); i++) {
			struct rlimit rl;
			if (getrlimit(lim[i].res, &rl))
				continue;
			/* never raise a limit that was already lower, and never fail on one */
			if (rl.rlim_max != RLIM_INFINITY && lim[i].v > rl.rlim_max)
				continue;
			rl.rlim_cur = rl.rlim_max = lim[i].v;
			if (setrlimit(lim[i].res, &rl))
				fprintf(stderr, "techo5-vdec: setrlimit %d: %s\n", lim[i].res, strerror(errno));
		}
		int fd = open("/proc/self/oom_score_adj", O_WRONLY | O_CLOEXEC);
		if (fd >= 0) {
			if (write(fd, "1000", 4) < 0) {}
			close(fd);
		}
	}
	setvbuf(stdout, NULL, _IOLBF, 0);
	vd_shim_init();
	{ struct sigaction sa; memset(&sa, 0, sizeof(sa)); sa.sa_sigaction = on_crash; sa.sa_flags = SA_SIGINFO; sigaction(SIGSEGV, &sa, NULL); sigaction(SIGBUS, &sa, NULL); }
	if (selftest)
		return vd_selftest();
	if (sc_selftest)
		return vd_seccomp_selftest();
	if (bench_file)
		return bench_detile(bench_file, bench_n);
	if (server && (!libdir || probe || infile))
		usage();
	if (!server && (!libdir || (probe == !!infile) || (infile && !outfile && !md5file)))
		usage();
	if (infile && !hevc && strstr(infile, "265") ) /* a .h265 or hevc file name selects HEVC unless --codec says h264 */
		hevc = 1;
	if (server) {
		g_quiet = 1;
		vd_vcodec_fd = 4;
		vd_devinfo_fd = 5;
		dup2(2, 1);
	} else if (infile) {
		vd_vcodec_fd = open(dev, O_RDWR | O_CLOEXEC);
		if (vd_vcodec_fd < 0)
			vd_die("cannot open %s: %s", dev, strerror(errno));
	} /* --probe never opens the device: vd_vcodec_fd stays -1 and the library's own open is refused */
	static struct vd_loader ld;
	g_crash_ld = &ld;
	vd_load(&ld, libdir, "libvcodecdrv.so");
	if (server) {
		vd_run_init(&ld);
		int src = vd_server(&ld, use_seccomp, trap);
		fflush(NULL);
		_exit(src); /* the library finalizers would run syscalls the filter does not allow */
	}
	say("loaded %u libraries:", ld.nlib);
	for (unsigned i = 0; i < ld.nlib; i++)
		say(" %s", ld.lib[i].name);
	say("\n");
	unsigned traps = 0;
	for (unsigned i = 0; i < ld.nlib; i++) {
		struct vd_lib *l = &ld.lib[i];
		say("  %s: relocs relative=%u glob_dat=%u jump_slot=%u abs32=%u; imports: %u internal, %u shim, %u trap\n",
		    l->name, l->nreloc[0], l->nreloc[1], l->nreloc[2], l->nreloc[3], l->n_internal, l->n_shim, l->n_trap);
		if (l->n_needed_stub) {
			say("    DT_NEEDED served by shims or stubbed:");
			for (unsigned k = 0; k < l->n_needed_stub; k++)
				say(" %s", l->needed_stub[k]);
			say("\n");
		}
		traps += l->n_trap;
	}
	say("trap stubs: %u%s", traps, traps ? " (" : "\n");
	for (unsigned i = 0; i < ld.n_trap; i++)
		say("%s%s", ld.trap_names[i], i + 1 < ld.n_trap ? " " : ")\n");
	vd_run_init(&ld);
	int rc = probe ? do_probe(&ld) : do_decode(&ld, infile, outfile, hevc, whole, w, h, md5file, dump_idx, nframes);
	vd_run_fini(&ld);
	return rc;
}
