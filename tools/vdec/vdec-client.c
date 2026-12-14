/* vdec-client: decodes a whole Annex-B H.264/HEVC file through `techo5-vdec --server` (PROTOCOL.md) the way echod
 * will, and writes one MD5 line per delivered frame (the NV12 slot content, like techo5-vdec --md5, or the halved
 * frame with --half). Meant for the unit: it starts the helper itself with /dev/Vcodec on fd 4 and the devinfo
 * memfd on fd 5, as root and without a chroot (the sandbox is echod's).
 *
 *   vdec-client --helper /usr/local/bin/techo5-vdec --libdir /store/vendor/vdec in.h264 [--md5 out.md5] [--half]
 *               [--seccomp | --seccomp-trap] [--no-cached-frames] [--stage-copy] [--slots K] [--dpb N] [--codec h264|hevc] [-v]
 *
 * Prints fps, frame count, PTS order check and what CLOSE says about leaks; exit 0 only when every AU was accepted,
 * the PTS order held and nothing leaked. Static build: tools/vdec/build.sh --cross builds bin/vdec-client-arm. */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>
#include "stream.h"

struct req { uint32_t op; uint32_t a[7]; };
struct rep { int32_t status; uint32_t a[7]; char text[96]; };
enum { HELLO = 1, OPEN, ATTACH, DECODE, DRAIN, CLOSE };
#define NONE 0xffffffffu

static int sock;
struct stat_t { unsigned n; double sum, max, dec, det, cpy, feed; long retries, partial, starved; };
static struct stat_t st_dec, st_drn;
static void rec(struct stat_t *t, double ms, const struct rep *r)
{
	t->n++; t->sum += ms; if (ms > t->max) t->max = ms;
	{ const char *p;
	  if ((p = strstr(r->text, "feed="))) t->feed += atof(p + 5) / 1000.0;
	  if ((p = strstr(r->text, "retries="))) t->retries += atol(p + 8);
	  if ((p = strstr(r->text, "partial="))) t->partial += atol(p + 8);
	  if ((p = strstr(r->text, "starved="))) t->starved = atol(p + 8); }
	t->dec += r->a[4] / 1000.0; t->det += r->a[5] / 1000.0; t->cpy += r->a[6] / 1000.0;
}
static void show(const char *n, const struct stat_t *t)
{
	if (t->n)
		printf("%s: %u calls, round trip avg %.2f max %.2f ms; helper-side avg: decode %.2f, detile %.2f, copy-out %.2f ms\n", n, t->n,
		       t->sum / t->n, t->max, t->dec / t->n, t->det / t->n, t->cpy / t->n);
	if (t->feed || t->retries)
		printf("%s: DecodeEx time avg %.2f ms; busy retries %ld, partial calls %ld, pool starved %ld times\n", n, t->feed / t->n, t->retries, t->partial, t->starved);
}
static int verbose;

static double now(void)
{
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static int call(uint32_t op, const uint32_t *a, int na, const int *fds, int nfds, struct rep *r)
{
	struct req q;
	memset(&q, 0, sizeof(q));
	q.op = op;
	for (int i = 0; i < na; i++)
		q.a[i] = a[i];
	char cb[CMSG_SPACE(16 * sizeof(int))];
	struct iovec iov = { &q, sizeof(q) };
	struct msghdr m = { .msg_iov = &iov, .msg_iovlen = 1 };
	if (nfds) {
		memset(cb, 0, sizeof(cb));
		m.msg_control = cb;
		m.msg_controllen = CMSG_SPACE(nfds * sizeof(int));
		struct cmsghdr *c = CMSG_FIRSTHDR(&m);
		c->cmsg_level = SOL_SOCKET;
		c->cmsg_type = SCM_RIGHTS;
		c->cmsg_len = CMSG_LEN(nfds * sizeof(int));
		memcpy(CMSG_DATA(c), fds, nfds * sizeof(int));
	}
	if (sendmsg(sock, &m, MSG_NOSIGNAL) != (ssize_t)sizeof(q))
		return -1000 - errno;
	ssize_t n = recv(sock, r, sizeof(*r), 0);
	if (n != (ssize_t)sizeof(*r)) {
		memset(r, 0, sizeof(*r));
		return -2000; /* the helper died */
	}
	r->text[sizeof(r->text) - 1] = 0;
	return r->status;
}

static int memfd(size_t size)
{
	int fd = memfd_create("vdec", MFD_ALLOW_SEALING);
	if (fd < 0 || ftruncate(fd, size) || fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK)) {
		perror("memfd");
		exit(2);
	}
	return fd;
}

struct taker { FILE *md5; uint8_t **smap; size_t frame_bytes; unsigned delivered, pts_bad; int64_t last_pts; };
static void take(const struct rep *rp, int slot, struct taker *k)
{
	if (!rp->a[0])
		return;
	int64_t pts = (int64_t)(((uint64_t)rp->a[2] << 32) | rp->a[1]);
	if (pts <= k->last_pts) /* a repeat is as wrong as a step back */
		k->pts_bad++;
	k->last_pts = pts;
	struct md5 m;
	char hex[33];
	md5_init(&m);
	md5_update(&m, k->smap[slot], k->frame_bytes);
	md5_hex(&m, hex);
	if (k->md5)
		fprintf(k->md5, "%s\n", hex);
	if (verbose)
		printf("frame %u pts %lld %s\n", k->delivered, (long long)pts, hex);
	k->delivered++;
}

static void usage(void)
{
	fputs("usage: vdec-client --helper PATH --libdir DIR in.h264|in.h265 [--md5 FILE] [--half] [--seccomp|--seccomp-trap]\n"
	      "                   [--slots K] [--dpb N] [--codec h264|hevc] [--dev /dev/Vcodec] [--devinfo FILE] [--wrap 'qemu-arm'] [-v]\n", stderr);
	exit(1);
}

int main(int argc, char **argv)
{
	const char *helper = NULL, *libdir = NULL, *in = NULL, *md5file = NULL, *dev = "/dev/Vcodec", *devinfo = "/proc/device-tree/chosen/atag,devinfo",
		   *wrap = NULL;
	int nocache = 0, stage = 0, half = 0, seccomp = 0, trap = 0, slots = 4, dpb = 0, hevc = -1;
	for (int i = 1; i < argc; i++) {
		const char *a = argv[i];
		int more = i + 1 < argc;
		if (!strcmp(a, "--helper") && more) helper = argv[++i];
		else if (!strcmp(a, "--libdir") && more) libdir = argv[++i];
		else if (!strcmp(a, "--md5") && more) md5file = argv[++i];
		else if (!strcmp(a, "--half")) half = 1;
		else if (!strcmp(a, "--seccomp")) seccomp = 1;
		else if (!strcmp(a, "--seccomp-trap")) seccomp = trap = 1;
		else if (!strcmp(a, "--slots") && more) slots = atoi(argv[++i]);
		else if (!strcmp(a, "--dpb") && more) dpb = atoi(argv[++i]);
		else if (!strcmp(a, "--codec") && more) hevc = !strcmp(argv[++i], "hevc");
		else if (!strcmp(a, "--dev") && more) dev = argv[++i];
		else if (!strcmp(a, "--devinfo") && more) devinfo = argv[++i];
		else if (!strcmp(a, "--stage-copy")) stage = 1;
		else if (!strcmp(a, "--no-cached-frames")) nocache = 1;
		else if (!strcmp(a, "--wrap") && more) wrap = argv[++i];
		else if (!strcmp(a, "-v")) verbose = 1;
		else if (a[0] != '-' && !in) in = a;
		else usage();
	}
	if (!helper || !libdir || !in || slots < 1 || slots > 16)
		usage();
	if (hevc < 0)
		hevc = strstr(in, "265") || strstr(in, "hevc");

	/* the input file */
	FILE *f = fopen(in, "rb");
	if (!f) { perror(in); return 2; }
	fseek(f, 0, SEEK_END);
	long len = ftell(f);
	fseek(f, 0, SEEK_SET);
	uint8_t *data = malloc(len + 1);
	if (!data || fread(data, 1, len, f) != (size_t)len) { fprintf(stderr, "cannot read %s\n", in); return 2; }
	fclose(f);
	long vcl = stream_first_vcl(data, len, hevc);
	size_t nau = stream_split(data, len, hevc, NULL, 0);
	struct au *aus = calloc(nau + 1, sizeof(*aus));
	if (vcl <= 0 || !nau || !aus || stream_split(data, len, hevc, aus, nau) != nau) { fprintf(stderr, "%s: cannot split\n", in); return 2; }
	size_t maxau = 0;
	for (size_t i = 0; i < nau; i++)
		if (aus[i].len > maxau)
			maxau = aus[i].len;
	size_t insz = 2u << 20;
	while (insz < maxau + 4096)
		insz <<= 1;

	/* the helper: fd 3 socket, fd 4 /dev/Vcodec, fd 5 the devinfo bytes in a sealed memfd */
	int sv[2];
	if (socketpair(AF_UNIX, SOCK_SEQPACKET, 0, sv)) { perror("socketpair"); return 2; }
	int vc = open(dev, O_RDWR);
	if (vc < 0) { fprintf(stderr, "cannot open %s: %s\n", dev, strerror(errno)); return 2; }
	int di = memfd_create("devinfo", MFD_ALLOW_SEALING);
	{
		int src = open(devinfo, O_RDONLY);
		char buf[4096];
		ssize_t n;
		if (src < 0) { fprintf(stderr, "cannot open %s: %s\n", devinfo, strerror(errno)); return 2; }
		while ((n = read(src, buf, sizeof(buf))) > 0)
			if (write(di, buf, n) != n) { perror("devinfo"); return 2; }
		close(src);
		fcntl(di, F_ADD_SEALS, F_SEAL_WRITE | F_SEAL_GROW | F_SEAL_SHRINK | F_SEAL_SEAL);
	}
	pid_t pid = fork();
	if (pid == 0) {
		int t1 = fcntl(sv[1], F_DUPFD, 10), t2 = fcntl(vc, F_DUPFD, 10), t3 = fcntl(di, F_DUPFD, 10);
		dup2(t1, 3); dup2(t2, 4); dup2(t3, 5);
		for (int fd = 6; fd < 64; fd++)
			close(fd);
		char *av[24];
		int n = 0;
		char *w = wrap ? strdup(wrap) : NULL;
		for (char *p = w ? strtok(w, " ") : NULL; p; p = strtok(NULL, " "))
			av[n++] = p;
		av[n++] = (char *)helper;
		av[n++] = "--libdir"; av[n++] = (char *)libdir;
		av[n++] = "--server";
		if (!seccomp) av[n++] = "--no-seccomp";
		if (trap) av[n++] = "--seccomp-trap";
		if (stage) av[n++] = "--stage-copy";
		if (nocache) av[n++] = "--no-cached-frames";
		if (wrap) av[n++] = "--no-limits"; /* qemu-user maps far more than the helper would */
		if (verbose) av[n++] = "-v";
		av[n] = NULL;
		execvp(av[0], av);
		perror("exec helper");
		_exit(127);
	}
	close(sv[1]); close(vc); close(di);
	sock = sv[0];

	struct rep r;
	uint32_t a[7] = { 1 };
	int st = call(HELLO, a, 1, NULL, 0, &r);
	if (st) { fprintf(stderr, "HELLO failed: %d %s\n", st, r.text); return 1; }
	printf("HELLO: chip %u codecs 0x%x max %ux%u\n", r.a[1], r.a[2], r.a[3], r.a[4]);

	int in_fd = memfd(insz);
	uint8_t *inmap = mmap(NULL, insz, PROT_READ | PROT_WRITE, MAP_SHARED, in_fd, 0);
	memcpy(inmap, data, vcl);
	a[0] = hevc ? 2 : 1; a[1] = (uint32_t)vcl; a[2] = (uint32_t)dpb;
	st = call(OPEN, a, 3, &in_fd, 1, &r);
	if (st) { fprintf(stderr, "OPEN failed: %d %s\n", st, r.text); return 1; }
	uint32_t pw = r.a[0], ph = r.a[1];
	printf("OPEN: picture %ux%u buffer %ux%u crop %u,%u\n", pw, ph, r.a[2], r.a[3], r.a[4], r.a[5]);
	size_t slot_bytes = (size_t)pw * ph * 3 / 2;
	int sfd[16];
	uint8_t *smap[16];
	for (int i = 0; i < slots; i++) {
		sfd[i] = memfd(slot_bytes);
		smap[i] = mmap(NULL, slot_bytes, PROT_READ, MAP_SHARED, sfd[i], 0);
	}
	a[0] = half; a[1] = slots; a[2] = (uint32_t)slot_bytes;
	st = call(ATTACH, a, 3, sfd, slots, &r);
	if (st) { fprintf(stderr, "ATTACH failed: %d %s\n", st, r.text); return 1; }
	size_t ow = r.a[0], oh = r.a[1], frame_bytes = ow * oh * 3 / 2;
	printf("ATTACH: %d slots, output %zux%zu%s\n", slots, ow, oh, half ? " (halved)" : "");

	FILE *md5 = md5file ? fopen(md5file, "w") : NULL;
	if (md5file && !md5) { fprintf(stderr, "cannot write %s: %s\n", md5file, strerror(errno)); return 2; }
	unsigned accepted = 0, slot_rot = 0;
	struct taker tk = { .md5 = md5, .smap = smap, .frame_bytes = frame_bytes, .last_pts = -1 };
#define delivered tk.delivered
#define pts_bad tk.pts_bad
	int fail = 0;
	double t0 = now();
	for (size_t i = 0; i < nau && !fail; i++) {
		memcpy(inmap, data + aus[i].off, aus[i].len);
		int64_t pts = (int64_t)i * 1000; /* the decode index: the helper labels each displayed frame with the smallest PTS it holds */
		int slot = slot_rot++ % slots;
		a[0] = (uint32_t)aus[i].len; a[1] = (uint32_t)pts; a[2] = (uint32_t)((uint64_t)pts >> 32); a[3] = slot;
		double tc = now();
		st = call(DECODE, a, 4, NULL, 0, &r);
		rec(&st_dec, (now() - tc) * 1000, &r);
		if (st) { fprintf(stderr, "DECODE AU %zu failed: %d %s\n", i, st, r.text); fail = 1; break; }
		accepted++;
		take(&r, slot, &tk);
		while (r.a[3] > 0) { /* frames still waiting inside the helper */
			slot = slot_rot++ % slots;
			a[0] = (uint32_t)slot; a[1] = 0;
			double tc = now();
			st = call(DRAIN, a, 2, NULL, 0, &r);
			rec(&st_drn, (now() - tc) * 1000, &r);
			if (st) { fprintf(stderr, "DRAIN failed: %d %s\n", st, r.text); fail = 1; break; }
			take(&r, slot, &tk);
			if (!r.a[0])
				break;
		}
	}
	if (!fail)
		for (;;) { /* end of stream */
			int slot = slot_rot++ % slots;
			a[0] = (uint32_t)slot; a[1] = 1;
			double tc = now();
			st = call(DRAIN, a, 2, NULL, 0, &r);
			rec(&st_drn, (now() - tc) * 1000, &r);
			if (st) { fprintf(stderr, "DRAIN(eos) failed: %d %s\n", st, r.text); fail = 1; break; }
			if (!r.a[0])
				break;
			take(&r, slot, &tk);
		}
	double dt = now() - t0;
	st = call(CLOSE, a, 0, NULL, 0, &r);
	printf("CLOSE: %d %s\n", st, r.text);
	show("DECODE", &st_dec);
	show("DRAIN", &st_drn);
	int leaked = 0, dma = 0;
	char *p = strstr(r.text, "leaked=");
	if (p) leaked = atoi(p + 7);
	p = strstr(r.text, "dma_live=");
	if (p) dma = atoi(p + 9);
	if (md5 && fclose(md5)) fail = 1;
	close(sock);
	int ws = 0;
	waitpid(pid, &ws, 0);
	printf("access_units=%zu accepted=%u delivered=%u time=%.2fs fps=%.1f ms_per_frame=%.2f pts_out_of_order=%u leaked=%d dma_live=%d helper_exit=%d\n",
	       nau, accepted, delivered, dt, delivered / dt, dt * 1000 / (delivered ? delivered : 1), pts_bad, leaked, dma,
	       WIFEXITED(ws) ? WEXITSTATUS(ws) : 128 + WTERMSIG(ws));
	if (fail || pts_bad || accepted != nau || !delivered || leaked || dma || st || !WIFEXITED(ws) || WEXITSTATUS(ws)) {
		puts("FAIL");
		return 1;
	}
	puts("PASS");
	return 0;
}
