/* Bionic-ABI shims for the three vendor decoder libraries (design: NOTES-CRONOS-VDEC-HELPER.md section 2 and 3).
 * The libraries are 32-bit Android code built soft-float (arguments and results of type double travel in core
 * registers), with a 4-byte pthread_mutex_t/cond/sem, an 8-byte struct timeval and the bionic fortify and
 * ION/M4U/BWC platform calls. This file maps every import of the three libraries onto musl or onto a small
 * emulation backed by /dev/Vcodec. */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <malloc.h>
#include <math.h>
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <sys/syscall.h>
#include <time.h>
#include <unistd.h>
#include <linux/futex.h>
#include "vdec.h"

int vd_vcodec_fd = -1;
const char *vd_devinfo_mode;
int vd_devinfo_fd = -1; /* server mode: the sealed memfd of the eFuse words; the path is never opened */
int vd_cached_ok = 1; /* --no-cached-frames clears it */
int vd_dma_live;       /* DMA buffers allocated and not yet freed */

#define VC_ALLOC 0x40044d22u
#define VC_ALLOC_CACHED 0x40044d35u /* patch 0077: cacheable, read-only to the CPU */
#define VC_SYNC_CPU 0x40044d36u
#define VC_FREE 0x40044d23u
#define SYN_ION_FD 0x10000
#define SYN_SHARE_BASE 0x20000
#define NSLOT 1024

/* ------------------------------------------------------------------ logging / traps */
void vd_trap(const char *name)
{
	fprintf(stderr, "techo5-vdec: FATAL: vendor code called the unresolved import '%s' (no shim)\n", name);
	fflush(stderr);
	abort();
}

int vd_log_errors;
char vd_log_last_error[256];

static int vd_android_log_print(int prio, const char *tag, const char *fmt, ...)
{
	static const char pc[] = "??VDIWEF";
	if (prio >= 6) { /* the library reports failures only through ERROR logs and returns 0 */
		va_list ap2;
		va_start(ap2, fmt);
		vsnprintf(vd_log_last_error, sizeof(vd_log_last_error), fmt ? fmt : "", ap2);
		va_end(ap2);
		vd_log_errors++;
	}
	int lvl = vd_verbose >= 2 ? 0 : vd_verbose >= 1 ? 3 : 5; /* default: warnings and up */
	if (prio >= lvl) {
		char buf[512];
		va_list ap;
		va_start(ap, fmt);
		vsnprintf(buf, sizeof(buf), fmt ? fmt : "", ap);
		va_end(ap);
		fprintf(stderr, "vdec[%c/%s] %s\n", prio >= 0 && prio <= 7 ? pc[prio] : '?', tag ? tag : "", buf);
	}
	return 0;
}

/* ------------------------------------------------------------------ properties */
static char *g_props[16];
void vd_prop_set(const char *kv)
{
	for (int i = 0; i < 16; i++)
		if (!g_props[i]) {
			g_props[i] = strdup(kv);
			return;
		}
}
static int vd_property_get(const char *key, char *value, const char *def)
{
	const char *v = def ? def : "";
	size_t kl = key ? strlen(key) : 0;
	for (int i = 0; i < 16 && g_props[i]; i++)
		if (!strncmp(g_props[i], key, kl) && g_props[i][kl] == '=')
			v = g_props[i] + kl + 1;
	snprintf(value, 92, "%s", v);
	VLOG(2, "property_get(%s) = '%s'", key, value);
	return (int)strlen(value);
}

/* ------------------------------------------------------------------ the ABI traps */
/* eVideoGetTimeOfDay keeps an 8-byte struct timeval 8 bytes below its stack canary: musl's 16-byte time64
 * struct would overwrite the canary. */
static int vd_gettimeofday(int32_t *tv, void *tz)
{
	struct timespec ts;
	(void)tz;
	clock_gettime(CLOCK_REALTIME, &ts);
	if (tv) {
		tv[0] = (int32_t)ts.tv_sec;
		tv[1] = (int32_t)(ts.tv_nsec / 1000);
	}
	return 0;
}

/* exp2 and log are called with soft-float conventions: the double travels in r0:r1 and comes back there. */
__attribute__((pcs("aapcs"))) static double vd_exp2(double x) { return exp2(x); }
__attribute__((pcs("aapcs"))) static double vd_log(double x) { return log(x); }

/* bionic's 4-byte pthread_mutex_t, pthread_cond_t and sem_t, in place on futexes (zero is the initial state). */
static long futex(int *a, int op, int val)
{
	return syscall(SYS_futex, a, op | FUTEX_PRIVATE_FLAG, val, NULL, NULL, 0);
}
static int vd_mutex_init(int *m, const void *attr) { (void)attr; __atomic_store_n(m, 0, __ATOMIC_RELEASE); return 0; }
static int vd_mutex_destroy(int *m) { (void)m; return 0; }
static int vd_mutex_lock(int *m)
{
	int c = 0;
	if (__atomic_compare_exchange_n(m, &c, 1, 0, __ATOMIC_ACQUIRE, __ATOMIC_RELAXED))
		return 0;
	if (c != 2)
		c = __atomic_exchange_n(m, 2, __ATOMIC_ACQUIRE);
	while (c) {
		futex(m, FUTEX_WAIT, 2);
		c = __atomic_exchange_n(m, 2, __ATOMIC_ACQUIRE);
	}
	return 0;
}
static int vd_mutex_trylock(int *m)
{
	int c = 0;
	return __atomic_compare_exchange_n(m, &c, 1, 0, __ATOMIC_ACQUIRE, __ATOMIC_RELAXED) ? 0 : EBUSY;
}
static int vd_mutex_unlock(int *m)
{
	if (__atomic_fetch_sub(m, 1, __ATOMIC_RELEASE) != 1) {
		__atomic_store_n(m, 0, __ATOMIC_RELEASE);
		futex(m, FUTEX_WAKE, 1);
	}
	return 0;
}
static int vd_attr4_init(int *a) { *a = 0; return 0; }
static int vd_attr4_destroy(int *a) { (void)a; return 0; }

static int vd_cond_init(int *c, const void *attr) { (void)attr; *c = 0; return 0; }
static int vd_cond_destroy(int *c) { (void)c; return 0; }
static int vd_cond_wait(int *c, int *m)
{
	int seq = __atomic_load_n(c, __ATOMIC_ACQUIRE);
	vd_mutex_unlock(m);
	futex(c, FUTEX_WAIT, seq);
	vd_mutex_lock(m);
	return 0;
}
static int vd_cond_signal(int *c) { __atomic_fetch_add(c, 1, __ATOMIC_RELEASE); futex(c, FUTEX_WAKE, 1); return 0; }
static int vd_cond_broadcast(int *c) { __atomic_fetch_add(c, 1, __ATOMIC_RELEASE); futex(c, FUTEX_WAKE, INT_MAX); return 0; }

static int vd_sem_init(int *s, int pshared, unsigned v) { (void)pshared; *s = (int)v; return 0; }
static int vd_sem_destroy(int *s) { (void)s; return 0; }
static int vd_sem_wait(int *s)
{
	for (;;) {
		int v = __atomic_load_n(s, __ATOMIC_ACQUIRE);
		if (v > 0 && __atomic_compare_exchange_n(s, &v, v - 1, 0, __ATOMIC_ACQUIRE, __ATOMIC_RELAXED))
			return 0;
		if (v <= 0)
			futex(s, FUTEX_WAIT, v);
	}
}
static int vd_sem_post(int *s) { __atomic_fetch_add(s, 1, __ATOMIC_RELEASE); futex(s, FUTEX_WAKE, 1); return 0; }

/* bionic pthread_attr_t is 40 bytes with the flags word first; bit 0 is "detached". */
struct battr { uint32_t flags; void *stack_base; uint32_t stack_size, guard_size; int32_t policy, prio; char res[16]; };
static int vd_attr_init(struct battr *a) { memset(a, 0, sizeof(*a)); a->stack_size = 1 << 20; a->guard_size = 4096; return 0; }
static int vd_attr_destroy(struct battr *a) { (void)a; return 0; }
static int vd_attr_getdetachstate(const struct battr *a, int *s) { *s = (a->flags & 1) ? PTHREAD_CREATE_DETACHED : PTHREAD_CREATE_JOINABLE; return 0; }
static int vd_attr_setdetachstate(struct battr *a, int s)
{
	if (s != PTHREAD_CREATE_JOINABLE && s != PTHREAD_CREATE_DETACHED)
		return EINVAL;
	a->flags = (a->flags & ~1u) | (s == PTHREAD_CREATE_DETACHED);
	return 0;
}
static int vd_pthread_create(uint32_t *t, const struct battr *a, void *(*fn)(void *), void *arg)
{
	pthread_attr_t pa;
	pthread_t th;
	pthread_attr_init(&pa);
	if (a) {
		if (a->flags & 1)
			pthread_attr_setdetachstate(&pa, PTHREAD_CREATE_DETACHED);
		if (a->stack_size >= 16384)
			pthread_attr_setstacksize(&pa, a->stack_size);
	}
	int r = pthread_create(&th, &pa, fn, arg);
	pthread_attr_destroy(&pa);
	if (!r)
		*t = (uint32_t)(uintptr_t)th;
	return r;
}
static int vd_pthread_equal(uint32_t a, uint32_t b) { return a == b; }
static int vd_pthread_gettid_np(uint32_t t) { return t == (uint32_t)(uintptr_t)pthread_self() ? (int)syscall(SYS_gettid) : -1; }
static long vd_syscall(long nr, ...)
{
	if (nr == 224) /* __NR_gettid: the only number the libraries pass (audited, 146 call sites) */
		return syscall(SYS_gettid);
	errno = ENOSYS;
	return -1;
}

/* ARM EABI memory helpers: __aeabi_memset has (dest, n, c), not (dest, c, n). */
static void vd_aeabi_memset(void *d, size_t n, int c) { memset(d, c, n); }
static void vd_aeabi_memclr(void *d, size_t n) { memset(d, 0, n); }
static void vd_aeabi_memcpy(void *d, const void *s, size_t n) { memcpy(d, s, n); }
static void vd_aeabi_memmove(void *d, const void *s, size_t n) { memmove(d, s, n); }

/* bionic fortify entry points */
static void chk_fail(const char *what) { fprintf(stderr, "techo5-vdec: fortify check failed in %s\n", what); abort(); }
static ssize_t vd_read_chk(int fd, void *b, size_t n, size_t bl) { if (n > bl) chk_fail("__read_chk"); return read(fd, b, n); }
static ssize_t vd_write_chk(int fd, const void *b, size_t n, size_t bl) { if (n > bl) chk_fail("__write_chk"); return write(fd, b, n); }
static char *vd_fgets_chk(char *s, int n, FILE *f, size_t sl) { if ((size_t)n > sl) chk_fail("__fgets_chk"); return fgets(s, n, f); }
static size_t vd_fwrite_chk(const void *p, size_t sz, size_t n, FILE *f, size_t bl) { if (sz * n > bl) chk_fail("__fwrite_chk"); return fwrite(p, sz, n, f); }
static void *vd_memcpy_chk(void *d, const void *s, size_t n, size_t dl) { if (n > dl) chk_fail("__memcpy_chk"); return memcpy(d, s, n); }
static size_t vd_strlen_chk(const char *s, size_t sl) { size_t n = strlen(s); if (n >= sl) chk_fail("__strlen_chk"); return n; }
static int vd_vsnprintf_chk(char *d, size_t n, int fl, size_t sl, const char *fmt, va_list ap) { (void)fl; if (n > sl) chk_fail("__vsnprintf_chk"); return vsnprintf(d, n, fmt, ap); }
static int vd_vsprintf_chk(char *d, int fl, size_t sl, const char *fmt, va_list ap) { (void)fl; return vsnprintf(d, sl, fmt, ap); }

static FILE *g_stderr; /* the import "stderr" is the address of a FILE * variable */
static uintptr_t g_stack_guard;
static void vd_stack_chk_fail(void) { fputs("techo5-vdec: stack smashing detected in vendor code\n", stderr); _exit(134); }
static int *vd_errno(void) { return __errno_location(); }
static void *vd_memalign(size_t a, size_t n) { void *p; if (a < sizeof(void *)) a = sizeof(void *); return posix_memalign(&p, a, n) ? NULL : p; }
static void *vd_new(size_t n) { return malloc(n ? n : 1); }
static FILE *vd_fopen(const char *p, const char *m) { VLOG(1, "fopen(%s,%s) denied", p, m); errno = ENOENT; return NULL; }

/* __cxa_atexit / __cxa_finalize for the libraries' .fini_array thunks */
static struct { void (*fn)(void *); void *arg; void *dso; } g_atexit[32];
static int vd_cxa_atexit(void (*fn)(void *), void *arg, void *dso)
{
	for (int i = 0; i < 32; i++)
		if (!g_atexit[i].fn) { g_atexit[i].fn = fn; g_atexit[i].arg = arg; g_atexit[i].dso = dso; return 0; }
	return -1;
}
static void vd_cxa_finalize(void *dso)
{
	for (int i = 31; i >= 0; i--)
		if (g_atexit[i].fn && (!dso || g_atexit[i].dso == dso)) {
			void (*fn)(void *) = g_atexit[i].fn;
			g_atexit[i].fn = NULL;
			fn(g_atexit[i].arg);
		}
}
static int vd_ret0(void) { return 0; }
static void *vd_ret_this(void *t) { return t; }
static void *vd_ret_null(void) { return NULL; }
static const char *vd_dlerror(void) { return "disabled"; }
static int vd_ret_enosys(void) { errno = ENOSYS; return -1; }
static void vd_void(void) {}
static void *vd_signal(int s, void *h) { (void)s; (void)h; return SIG_DFL; }

/* ------------------------------------------------------------------ files */
static int vd_close(int fd)
{
	if (fd == SYN_ION_FD || fd >= SYN_SHARE_BASE || (vd_vcodec_fd >= 0 && fd == vd_vcodec_fd))
		return 0;
	return close(fd);
}

static int vd_open2(const char *path, int flags)
{
	(void)flags;
	if (!strcmp(path, "/dev/Vcodec")) {
		if (vd_vcodec_fd < 0) {
			VLOG(1, "open(%s) refused: no /dev/Vcodec in this mode", path);
			errno = ENOENT;
			return -1;
		}
		return dup(vd_vcodec_fd);
	}
	if (!strcmp(path, "/proc/device-tree/chosen/atag,devinfo")) {
		if (vd_devinfo_fd >= 0) {
			int fd = dup(vd_devinfo_fd);
			if (fd >= 0 && lseek(fd, 0, SEEK_SET) != 0) {
				close(fd);
				return -1;
			}
			return fd;
		}
		if (vd_devinfo_mode && !strcmp(vd_devinfo_mode, "zero")) {
			int fd = memfd_create("devinfo", 0);
			static const char z[260];
			if (fd >= 0 && write(fd, z, sizeof(z)) == (ssize_t)sizeof(z) && lseek(fd, 0, SEEK_SET) == 0)
				return fd;
			return -1;
		}
		return open(path, O_RDONLY | O_CLOEXEC);
	}
	VLOG(1, "open(%s) denied", path);
	errno = ENOENT;
	return -1;
}

/* Host debugging aid: VD_FAKEDEV=1 with --dev /dev/zero makes every /dev/Vcodec ioctl succeed so the
 * vendor code can be traced under qemu-arm. Nothing is decoded in this mode. */
static int vd_fake(void)
{
	static int f = -1;
	if (f < 0) {
		const char *v = getenv("VD_FAKEDEV");
		f = v && !strcmp(v, "1");
		if (f)
			fprintf(stderr, "techo5-vdec: VD_FAKEDEV=1: FAKE DEVICE, nothing reaches the hardware\n");
	}
	return f;
}

static int vd_ioctl(int fd, unsigned long req, void *arg)
{
	int r = vd_fake() ? 0 : ioctl(fd, req, arg);
	VLOG(2, "ioctl(%d, 0x%lx) = %d (errno %d)", fd, req, r, r < 0 ? errno : 0);
	return r;
}
static void *vd_mmap64(void *a, size_t l, int p, int f, int fd, off_t o)
{
	void *r = vd_fake() && fd >= 0 ? mmap(a, l, p, (f & ~MAP_SHARED) | MAP_PRIVATE | MAP_ANONYMOUS, -1, 0) : mmap(a, l, p, f, fd, o);
	VLOG(2, "mmap(len 0x%zx, fd %d, off 0x%llx) = %p", l, fd, (unsigned long long)o, r);
	return r;
}

/* ------------------------------------------------------------------ DMA buffers from /dev/Vcodec */
static int dma_ioctl_alloc_cmd(unsigned long cmd, size_t size, uint32_t *iova)
{
	uint32_t m[24];
	memset(m, 0, sizeof(m));
	m[2] = (uint32_t)size; /* mem_size, low half */
	if (vd_fake()) {
		static uint32_t next = 0x10000000;
		*iova = next;
		next += (uint32_t)((size + 0xffff) & ~0xffffu);
		vd_dma_live++;
		return 0;
	}
	if (ioctl(vd_vcodec_fd, cmd, m) < 0)
		return cmd != VC_ALLOC && (errno == ENOTTY || errno == EINVAL) ? -2 : -1;
	if (cmd != VC_ALLOC && !m[6])
		return -2; /* a kernel without the command answers success and fills in nothing */
	*iova = m[6]; /* mem_pa: the device address, also the mmap offset */
	vd_dma_live++;
	return 0;
}
static int dma_ioctl_alloc(size_t size, uint32_t *iova) { return dma_ioctl_alloc_cmd(VC_ALLOC, size, iova); }
static void dma_ioctl_free(uint32_t iova)
{
	uint32_t m[24];
	memset(m, 0, sizeof(m));
	m[6] = iova;
	m[12] = iova;
	vd_dma_live--;
	if (!vd_fake()) ioctl(vd_vcodec_fd, VC_FREE, m);
}
void *vd_dma_alloc(size_t size, uint32_t *iova)
{
	if (vd_vcodec_fd < 0)
		return NULL;
	size = (size + 4095) & ~(size_t)4095;
	if (dma_ioctl_alloc(size, iova))
		return NULL;
	void *va = vd_fake() ? mmap(NULL, size, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0)
	                     : mmap(NULL, size, PROT_READ | PROT_WRITE, MAP_SHARED, vd_vcodec_fd, (off_t)*iova);
	if (va == MAP_FAILED) {
		dma_ioctl_free(*iova);
		return NULL;
	}
	return va;
}
void vd_dma_free(void *va, size_t size, uint32_t iova)
{
	munmap(va, (size + 4095) & ~(size_t)4095);
	dma_ioctl_free(iova);
}

/* ------------------------------------------------------------------ ION emulation (libion_mtk.so) */
static struct { int used; uint32_t iova; size_t size; } g_slot[NSLOT];
static int g_slot_lock;

static int slot_of_handle(int h) { return h >= 1 && h <= NSLOT && g_slot[h - 1].used ? h - 1 : -1; }
static int slot_of_share(int fd) { return fd >= SYN_SHARE_BASE && fd < SYN_SHARE_BASE + NSLOT && g_slot[fd - SYN_SHARE_BASE].used ? fd - SYN_SHARE_BASE : -1; }

static int vd_mt_ion_open(const char *name)
{
	VLOG(2, "mt_ion_open(%s)", name ? name : "");
	if (vd_vcodec_fd < 0) {
		VLOG(1, "mt_ion_open: no /dev/Vcodec in this mode");
		return -1;
	}
	return SYN_ION_FD;
}
static int vd_ion_alloc_mm(int fd, size_t len, size_t align, unsigned flags, int *handle)
{
	(void)fd; (void)align; (void)flags;
	len = (len + 4095) & ~(size_t)4095;
	vd_mutex_lock(&g_slot_lock);
	int i;
	for (i = 0; i < NSLOT && g_slot[i].used; i++)
		;
	int r = -1;
	if (i < NSLOT && vd_vcodec_fd >= 0 && !dma_ioctl_alloc(len, &g_slot[i].iova)) {
		g_slot[i].used = 1;
		g_slot[i].size = len;
		*handle = i + 1;
		r = 0;
	}
	vd_mutex_unlock(&g_slot_lock);
	VLOG(2, "ion_alloc_mm(len 0x%zx) = %d handle %d", len, r, r ? 0 : *handle);
	return r;
}
static int vd_ion_share(int fd, int handle, int *share)
{
	(void)fd;
	int i = slot_of_handle(handle);
	if (i < 0)
		return -1;
	*share = SYN_SHARE_BASE + i;
	return 0;
}
static void *vd_ion_mmap(int fd, void *addr, size_t len, int prot, int flags, int share, int off)
{
	(void)fd; (void)addr; (void)flags; (void)off;
	int i = slot_of_share(share);
	if (i < 0)
		return MAP_FAILED;
	if (vd_fake())
		return mmap(NULL, (len + 4095) & ~(size_t)4095, prot, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	return mmap(NULL, (len + 4095) & ~(size_t)4095, prot, MAP_SHARED, vd_vcodec_fd, (off_t)g_slot[i].iova);
}
static int vd_ion_munmap(int fd, void *addr, size_t len) { (void)fd; return munmap(addr, (len + 4095) & ~(size_t)4095); }
static int vd_ion_share_close(int fd, int share) { (void)fd; (void)share; return 0; }
static int vd_ion_free(int fd, int handle)
{
	(void)fd;
	int i = slot_of_handle(handle);
	if (i < 0)
		return -1;
	dma_ioctl_free(g_slot[i].iova);
	g_slot[i].used = 0;
	return 0;
}
/* cmd 1 = multimedia (config buffer: nothing to do, the IOMMU is set up in the kernel);
 * cmd 0 = system: sys_cmd 1 get phys (handle +4 -> phy_addr +8, len +12), sys_cmd 0 cache sync (dmb only). */
static int vd_ion_custom_ioctl(int fd, unsigned cmd, uint32_t *a)
{
	(void)fd;
	if (cmd == 1)
		return 0;
	if (cmd == 0) {
		if (a[0] == 1) {
			int i = slot_of_handle((int)a[1]);
			if (i < 0)
				return -1;
			a[2] = g_slot[i].iova;
			a[3] = (uint32_t)g_slot[i].size;
			return 0;
		}
		__sync_synchronize();
		if (a[0] != 0)
			VLOG(1, "ion_custom_ioctl: sys_cmd %u treated as cache sync", a[0]);
		return 0;
	}
	VLOG(1, "ion_custom_ioctl: unknown cmd %u", cmd);
	return -1;
}

/* ------------------------------------------------------------------ the table */
#define D(n) { #n, (void *)n }
#define W(n, f) { #n, (void *)(f) }
static uint64_t g_atrace_tags;
static int32_t g_atrace_ready = 1;
static const struct { const char *name; void *addr; } g_shim[] = {
	/* straight to musl */
	D(abort), D(atoi), D(calloc), D(free), D(malloc), D(memcmp), D(memcpy), D(memset), D(strcmp), D(strerror),
	D(strncmp), D(strstr), D(strtok), D(fclose), D(feof), D(fflush), D(fileno), D(fprintf), D(fputc), D(fwrite),
	D(printf), D(puts), D(fsync), D(getpid), D(munmap), D(usleep), D(raise), D(pthread_self), D(pthread_exit),
	D(pthread_join), D(pthread_kill), D(pthread_once),
	/* wrappers */
	W(fopen, vd_fopen), W(ioctl, vd_ioctl), W(mmap64, vd_mmap64), W(close, vd_close), W(__open_2, vd_open2),
	W(gettimeofday, vd_gettimeofday), W(exp2, vd_exp2), W(log, vd_log), W(syscall, vd_syscall),
	W(pthread_mutex_init, vd_mutex_init), W(pthread_mutex_destroy, vd_mutex_destroy),
	W(pthread_mutex_lock, vd_mutex_lock), W(pthread_mutex_trylock, vd_mutex_trylock),
	W(pthread_mutex_unlock, vd_mutex_unlock), W(pthread_mutexattr_init, vd_attr4_init),
	W(pthread_mutexattr_destroy, vd_attr4_destroy), W(pthread_condattr_init, vd_attr4_init),
	W(pthread_condattr_destroy, vd_attr4_destroy), W(pthread_cond_init, vd_cond_init),
	W(pthread_cond_destroy, vd_cond_destroy), W(pthread_cond_wait, vd_cond_wait),
	W(pthread_cond_signal, vd_cond_signal), W(pthread_cond_broadcast, vd_cond_broadcast),
	W(sem_init, vd_sem_init), W(sem_destroy, vd_sem_destroy), W(sem_wait, vd_sem_wait), W(sem_post, vd_sem_post),
	W(pthread_attr_init, vd_attr_init), W(pthread_attr_destroy, vd_attr_destroy),
	W(pthread_attr_getdetachstate, vd_attr_getdetachstate), W(pthread_attr_setdetachstate, vd_attr_setdetachstate),
	W(pthread_create, vd_pthread_create), W(pthread_equal, vd_pthread_equal), W(pthread_gettid_np, vd_pthread_gettid_np),
	W(__aeabi_memset, vd_aeabi_memset), W(__aeabi_memset4, vd_aeabi_memset), W(__aeabi_memclr, vd_aeabi_memclr),
	W(__aeabi_memclr4, vd_aeabi_memclr), W(__aeabi_memclr8, vd_aeabi_memclr), W(__aeabi_memcpy, vd_aeabi_memcpy),
	W(__aeabi_memcpy4, vd_aeabi_memcpy), W(__aeabi_memcpy8, vd_aeabi_memcpy), W(__aeabi_memmove, vd_aeabi_memmove),
	W(__read_chk, vd_read_chk), W(__write_chk, vd_write_chk), W(__fgets_chk, vd_fgets_chk),
	W(__fwrite_chk, vd_fwrite_chk), W(__memcpy_chk, vd_memcpy_chk), W(__strlen_chk, vd_strlen_chk),
	W(__vsnprintf_chk, vd_vsnprintf_chk), W(__vsprintf_chk, vd_vsprintf_chk),
	W(__errno, vd_errno), W(__stack_chk_fail, vd_stack_chk_fail), W(__stack_chk_guard, &g_stack_guard),
	W(stderr, &g_stderr), W(memalign, vd_memalign), W(_Znwj, vd_new), W(_ZdlPv, free),
	W(__cxa_atexit, vd_cxa_atexit), W(__cxa_finalize, vd_cxa_finalize), W(__register_atfork, vd_ret0),
	W(sched_setaffinity, vd_ret0), W(signal, vd_signal), W(__android_log_print, vd_android_log_print),
	W(property_get, vd_property_get),
	W(dlopen, vd_ret_null), W(dlsym, vd_ret_null), W(dlclose, vd_ret0), W(dlerror, vd_dlerror),
	W(dladdr, vd_ret0), W(dl_iterate_phdr, vd_ret0),
	/* ION on /dev/Vcodec */
	W(mt_ion_open, vd_mt_ion_open), W(ion_alloc_mm, vd_ion_alloc_mm), W(ion_share, vd_ion_share),
	W(ion_mmap, vd_ion_mmap), W(ion_munmap, vd_ion_munmap), W(ion_share_close, vd_ion_share_close),
	W(ion_free, vd_ion_free), W(ion_custom_ioctl, vd_ion_custom_ioctl),
	/* M4U, BWC, atrace, ashmem: nothing to do (the kernel sets up the IOMMU and SMI) */
	W(_ZN9MTKM4UDrvC1Ev, vd_ret_this), W(_ZN9MTKM4UDrvD1Ev, vd_ret_this),
	W(_ZN9MTKM4UDrv13m4u_alloc_mvaEimjjjPj, vd_ret0), W(_ZN9MTKM4UDrv14m4u_cache_syncEi19M4U_CACHE_SYNC_ENUMmjj, vd_ret0),
	W(_ZN9MTKM4UDrv15m4u_config_portEP9_M4U_PORT, vd_ret0), W(_ZN9MTKM4UDrv15m4u_dealloc_mvaEimjj, vd_ret0),
	W(_ZN9MTKM4UDrv18m4u_port_array_addEP14m4u_port_arrayiii, vd_ret0),
	W(_ZN9MTKM4UDrv19m4u_port_array_initEP14m4u_port_array, vd_ret0),
	W(_ZN9MTKM4UDrv20m4u_insert_tlb_rangeEijj23M4U_RANGE_PRIORITY_ENUMj, vd_ret0),
	W(_ZN9MTKM4UDrv21m4u_config_port_arrayEP14m4u_port_array, vd_ret0),
	W(_ZN9MTKM4UDrv21m4u_invalid_tlb_rangeEijj, vd_ret0), W(_ZN9MTKM4UDrv23m4u_manual_insert_entryEijb, vd_ret0),
	W(_ZN3BWC14Profile_ChangeE16BWC_PROFILE_TYPEb, vd_ret0), W(_ZN3BWC19VideoRecordSize_SetERK8BWC_SIZE, vd_ret0),
	W(_ZN3BWC20VideoDecodeCodec_SetE15BWC_VCODEC_TYPE, vd_ret0), W(_ZN3BWC20VideoEncodeCodec_SetE15BWC_VCODEC_TYPE, vd_ret0),
	W(atrace_enabled_tags, &g_atrace_tags), W(atrace_is_ready, &g_atrace_ready), W(atrace_setup, vd_void),
	W(atrace_begin_body, vd_void), W(atrace_end_body, vd_void), W(atrace_int_body, vd_void),
	W(ashmem_create_region, vd_ret_enosys), W(ashmem_set_prot_region, vd_ret_enosys),
};

void *vd_shim_lookup(const char *name)
{
	for (size_t i = 0; i < sizeof(g_shim) / sizeof(g_shim[0]); i++)
		if (!strcmp(g_shim[i].name, name))
			return g_shim[i].addr;
	return NULL;
}

void vd_shim_init(void)
{
	g_stderr = stderr;
	if (getrandom(&g_stack_guard, sizeof(g_stack_guard), 0) != (ssize_t)sizeof(g_stack_guard))
		g_stack_guard = 0x5ca1ab1e;
	g_stack_guard &= ~(uintptr_t)0xff; /* keep a zero byte, as bionic does */
}

/* ------------------------------------------------------------------ self test of the wrappers */
static int g_fail;
#define CHECK(c) do { if (!(c)) { fprintf(stderr, "selftest FAIL %s:%d: %s\n", __FILE__, __LINE__, #c); g_fail++; } } while (0)

static struct { int m; int c; int sem; int count; int ready; } g_t;
static void *t_worker(void *arg)
{
	(void)arg;
	for (int i = 0; i < 2000; i++) {
		vd_mutex_lock(&g_t.m);
		g_t.count++;
		vd_mutex_unlock(&g_t.m);
	}
	vd_mutex_lock(&g_t.m);
	g_t.ready = 1;
	vd_cond_signal(&g_t.c);
	vd_mutex_unlock(&g_t.m);
	vd_sem_post(&g_t.sem);
	return NULL;
}

static uint64_t call_softfloat(void *fn, double x)
{
	/* r0:r1 in, r0:r1 out, the way the soft-float vendor code calls exp2 and log */
	uint64_t b;
	memcpy(&b, &x, 8);
	register uint32_t r0 __asm__("r0") = (uint32_t)b;
	register uint32_t r1 __asm__("r1") = (uint32_t)(b >> 32);
	__asm__ volatile("blx %[f]" : "+r"(r0), "+r"(r1) : [f] "r"(fn)
			 : "r2", "r3", "r12", "lr", "cc", "memory", "d0", "d1", "d2", "d3", "d4", "d5", "d6", "d7",
			   "d16", "d17", "d18", "d19", "d20", "d21", "d22", "d23");
	return ((uint64_t)r1 << 32) | r0;
}

int vd_selftest(void)
{
	/* time32: only 8 bytes may be written */
	struct { int32_t tv[2]; uint32_t canary[2]; } t = { {0, 0}, {0xdeadbeef, 0xcafef00d} };
	time_t now = time(NULL);
	CHECK(vd_gettimeofday(t.tv, NULL) == 0);
	CHECK(t.canary[0] == 0xdeadbeef && t.canary[1] == 0xcafef00d);
	CHECK(t.tv[0] >= (int32_t)now - 1 && t.tv[0] <= (int32_t)now + 2);
	CHECK(t.tv[1] >= 0 && t.tv[1] < 1000000);

	/* soft-float exp2/log, called from asm with the double in r0:r1 */
	double v;
	uint64_t r = call_softfloat((void *)vd_exp2, 10.0);
	memcpy(&v, &r, 8);
	CHECK(v == 1024.0);
	r = call_softfloat((void *)vd_log, 2.718281828459045);
	memcpy(&v, &r, 8);
	CHECK(v > 0.999999999 && v < 1.000000001);

	/* aeabi_memset argument order (dest, n, c) */
	unsigned char buf[8] = {0, 0, 0, 0, 0, 0, 0, 0};
	((void (*)(void *, size_t, int))vd_shim_lookup("__aeabi_memset"))(buf, 5, 0xab);
	CHECK(buf[0] == 0xab && buf[4] == 0xab && buf[5] == 0);

	/* 4-byte primitives: two threads, mutex counting, cond and sem hand-off */
	CHECK(sizeof(g_t.m) == 4);
	struct { int m; int guard; } mm = { 0, 0x12345678 };
	CHECK(vd_mutex_trylock(&mm.m) == 0 && vd_mutex_trylock(&mm.m) == EBUSY);
	vd_mutex_unlock(&mm.m);
	CHECK(mm.m == 0 && mm.guard == 0x12345678);
	pthread_t th[2];
	for (int i = 0; i < 2; i++)
		CHECK(pthread_create(&th[i], NULL, t_worker, NULL) == 0);
	vd_sem_wait(&g_t.sem);
	vd_sem_wait(&g_t.sem);
	for (int i = 0; i < 2; i++)
		pthread_join(th[i], NULL);
	CHECK(g_t.count == 4000);
	vd_mutex_lock(&g_t.m);
	while (!g_t.ready)
		vd_cond_wait(&g_t.c, &g_t.m);
	vd_mutex_unlock(&g_t.m);

	/* bionic attr */
	struct battr a;
	int ds = -1;
	vd_attr_init(&a);
	vd_attr_setdetachstate(&a, PTHREAD_CREATE_DETACHED);
	vd_attr_getdetachstate(&a, &ds);
	CHECK(ds == PTHREAD_CREATE_DETACHED && vd_attr_setdetachstate(&a, 7) == EINVAL);

	/* property default, syscall gettid, every import symbol in the table resolves */
	char pv[92];
	CHECK(vd_property_get("vendor.mtk.vcodec.720p", pv, "1") == 1 && !strcmp(pv, "1"));
	CHECK(vd_syscall(224) == syscall(SYS_gettid) && vd_syscall(1) == -1);
	CHECK(vd_shim_lookup("exp2") && !vd_shim_lookup("nonexistent_symbol"));
	fprintf(stderr, "selftest: %s\n", g_fail ? "FAILED" : "all ok");
	return g_fail ? 1 : 0;
}

/* A buffer the CPU only reads (the decoder's output frames): cacheable where the kernel has patch 0077 (*cached is
 * set, and vd_dma_sync_cpu must precede every read), else the coherent one. */
void *vd_dma_alloc_ro(size_t size, uint32_t *iova, int *cached)
{
	*cached = 0;
	if (vd_vcodec_fd < 0)
		return NULL;
	size = (size + 4095) & ~(size_t)4095;
	if (vd_cached_ok && !vd_fake()) {
		int r = dma_ioctl_alloc_cmd(VC_ALLOC_CACHED, size, iova);
		if (!r) {
			void *va = mmap(NULL, size, PROT_READ, MAP_SHARED, vd_vcodec_fd, (off_t)*iova);
			if (va != MAP_FAILED) {
				*cached = 1;
				return va;
			}
			dma_ioctl_free(*iova);
		} else if (r == -2) {
			vd_cached_ok = 0; /* this kernel has no such command: do not ask again */
		} /* any other failure (out of memory, a failed map): this buffer only */
	}
	return vd_dma_alloc(size, iova);
}
void vd_dma_sync_cpu(uint32_t iova, size_t size)
{
	uint32_t m[24];
	memset(m, 0, sizeof(m));
	m[2] = (uint32_t)size;
	m[6] = iova;
	m[12] = iova;
	if (!vd_fake())
		ioctl(vd_vcodec_fd, VC_SYNC_CPU, m);
}
