/* techo5-vdec: runs a unit's own 32-bit Android (bionic, soft-float) MediaTek decoder libraries inside a
 * static musl armv7 (hard-float) process. Shared declarations. */
#ifndef VDEC_H
#define VDEC_H
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>

extern int vd_verbose;
extern int vd_log_errors;          /* count of ERROR-priority vendor log lines */
extern char vd_log_last_error[256]; /* 0 quiet, 1 info, 2 trace */
#define VLOG(l, ...) do { if (vd_verbose >= (l)) { fprintf(stderr, "techo5-vdec: " __VA_ARGS__); fputc('\n', stderr); } } while (0)
void vd_die(const char *fmt, ...) __attribute__((noreturn, format(printf, 1, 2)));

/* ---- elfload.c ---- */
#define VD_MAX_LIBS 8
struct vd_lib {
	char name[64];
	uintptr_t bias;
	uintptr_t map_base; size_t map_size; /* the reserved address range of the whole library */
	void *syms; /* Elf32_Sym * */
	const char *strs;
	unsigned nsyms;
	uint32_t *init_array, *fini_array;
	unsigned n_init, n_fini;
	uintptr_t init, fini;
	unsigned nreloc[4]; /* RELATIVE GLOB_DAT JUMP_SLOT ABS32 */
	unsigned n_shim, n_trap, n_internal;
	char needed_stub[16][40];
	unsigned n_needed_stub;
};
struct vd_loader {
	struct vd_lib lib[VD_MAX_LIBS];
	unsigned nlib;
	const char *dir;
	char trap_names[64][96];
	unsigned n_trap;
};
/* Resolve by name in a shim/libc table; NULL if the helper does not provide it. */
void *vd_shim_lookup(const char *name);
int vd_load(struct vd_loader *ld, const char *dir, const char *top);
void *vd_sym(struct vd_loader *ld, const char *name);
void vd_run_init(struct vd_loader *ld);
void vd_run_fini(struct vd_loader *ld);

/* ---- shim.c ---- */
extern int vd_vcodec_fd; /* the one /dev/Vcodec descriptor, -1 when not allowed (probe) */
extern int vd_devinfo_fd; /* >= 0: reads of the devinfo path are served from this descriptor */
extern int vd_dma_live;
extern const char *vd_devinfo_mode; /* NULL: the unit's real file, "zero": 260 zero bytes */
void vd_shim_init(void);
void vd_prop_set(const char *kv);
/* DMA buffer from /dev/Vcodec: returns CPU address, fills *iova; NULL on failure. */
void *vd_dma_alloc(size_t size, uint32_t *iova);
extern int vd_cached_ok;
void *vd_dma_alloc_ro(size_t size, uint32_t *iova, int *cached);
void vd_dma_sync_cpu(uint32_t iova, size_t size);
void vd_dma_free(void *va, size_t size, uint32_t iova);
void vd_trap(const char *name) __attribute__((noreturn));
int vd_selftest(void);

#endif
