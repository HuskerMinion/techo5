/* Minimal ARM32 ELF shared-object loader for the three vendor decoder libraries (design: NOTES-CRONOS-VDEC-HELPER.md
 * section 1). Maps PT_LOAD segments from a file, applies DT_REL/DT_JMPREL relocations (RELATIVE, GLOB_DAT,
 * JUMP_SLOT, ABS32 only), enforces RELRO and runs the init functions. Imports are bound to symbols of the other
 * loaded libraries first, then to the helper's shim table; anything else gets a trap stub that names the symbol
 * and aborts when called. */
#include <elf.h>
#include <fcntl.h>
#include <stdarg.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
#include "vdec.h"

#define PG 4096u
#define PG_DOWN(x) ((x) & ~(PG - 1))
#define PG_UP(x) (((x) + PG - 1) & ~(PG - 1))

/* Only these are ever loaded; every other DT_NEEDED name is satisfied by the shim table or stubbed. */
static const char *const loadable[] = { "libmtk_drvb.so", "libvcodec_utility.so", "libvcodecdrv.so", NULL };

static struct vd_loader *g_ld;

void vd_die(const char *fmt, ...)
{
	va_list ap;
	fputs("techo5-vdec: fatal: ", stderr);
	va_start(ap, fmt);
	vfprintf(stderr, fmt, ap);
	va_end(ap);
	fputc('\n', stderr);
	fflush(stderr);
	_exit(2);
}

/* ---- trap stubs: a fixed pool of functions, each remembers its slot ---- */
static void vd_trap_idx(unsigned i)
{
	vd_trap(g_ld && i < g_ld->n_trap ? g_ld->trap_names[i] : "?");
}
#define T1(n) static void trap##n(void) { vd_trap_idx(n); }
#define T8(n) T1(n##0) T1(n##1) T1(n##2) T1(n##3) T1(n##4) T1(n##5) T1(n##6) T1(n##7)
T1(0) T1(1) T1(2) T1(3) T1(4) T1(5) T1(6) T1(7) T1(8) T1(9)
T8(1) T8(2) T8(3) T8(4) T8(5)
#define P1(n) trap##n,
#define P8(n) P1(n##0) P1(n##1) P1(n##2) P1(n##3) P1(n##4) P1(n##5) P1(n##6) P1(n##7)
static void (*const trap_fn[])(void) = {
	P1(0) P1(1) P1(2) P1(3) P1(4) P1(5) P1(6) P1(7) P1(8) P1(9)
	P8(1) P8(2) P8(3) P8(4) P8(5)
};
#define N_TRAP (sizeof(trap_fn) / sizeof(trap_fn[0]))

static void *make_trap(struct vd_loader *ld, const char *name)
{
	for (unsigned i = 0; i < ld->n_trap; i++)
		if (!strcmp(ld->trap_names[i], name))
			return (void *)trap_fn[i];
	if (ld->n_trap >= N_TRAP || ld->n_trap >= 64)
		vd_die("too many unresolved imports (last: %s)", name);
	snprintf(ld->trap_names[ld->n_trap], sizeof(ld->trap_names[0]), "%s", name);
	return (void *)trap_fn[ld->n_trap++];
}

/* ---- symbol lookup ---- */
static int sym_exported(const Elf32_Sym *s)
{
	unsigned bind = ELF32_ST_BIND(s->st_info);
	return s->st_shndx != SHN_UNDEF && (bind == STB_GLOBAL || bind == STB_WEAK) &&
	       ELF32_ST_VISIBILITY(s->st_other) != STV_HIDDEN && ELF32_ST_TYPE(s->st_info) != STT_SECTION;
}

static void *lib_find(const struct vd_lib *l, const char *name)
{
	const Elf32_Sym *s = l->syms;
	for (unsigned i = 1; i < l->nsyms; i++)
		if (sym_exported(&s[i]) && !strcmp(l->strs + s[i].st_name, name))
			return (void *)(l->bias + s[i].st_value);
	return NULL;
}

void *vd_sym(struct vd_loader *ld, const char *name)
{
	for (unsigned i = 0; i < ld->nlib; i++) {
		void *p = lib_find(&ld->lib[i], name);
		if (p)
			return p;
	}
	return NULL;
}

/* ---- mapping ---- */
struct dyninfo {
	const char *strs;
	Elf32_Sym *syms;
	Elf32_Rel *rel, *jmprel;
	unsigned relsz, jmprelsz;
	uintptr_t init, fini;
	uint32_t *init_array, *fini_array;
	unsigned init_arraysz, fini_arraysz;
	unsigned needed[16], nneeded;
};

static void map_lib(struct vd_lib *l, const uint8_t *f, size_t fsz, int fd, const char *path, struct dyninfo *di)
{
	const Elf32_Ehdr *eh = (const void *)f;
	if (fsz < sizeof(*eh) || memcmp(eh->e_ident, ELFMAG, SELFMAG) || eh->e_ident[EI_CLASS] != ELFCLASS32 ||
	    eh->e_ident[EI_DATA] != ELFDATA2LSB || eh->e_type != ET_DYN || eh->e_machine != EM_ARM ||
	    eh->e_phentsize != sizeof(Elf32_Phdr) || eh->e_phoff + (size_t)eh->e_phnum * sizeof(Elf32_Phdr) > fsz)
		vd_die("%s: not an ARM32 shared object", path);
	const Elf32_Phdr *ph = (const void *)(f + eh->e_phoff);
	uint32_t lo = 0xffffffffu, hi = 0;
	const Elf32_Phdr *dyn = NULL;
	for (unsigned i = 0; i < eh->e_phnum; i++) {
		if (ph[i].p_type == PT_TLS)
			vd_die("%s: PT_TLS is not supported", path);
		if (ph[i].p_type == PT_DYNAMIC)
			dyn = &ph[i];
		if (ph[i].p_type != PT_LOAD)
			continue;
		if (ph[i].p_offset + ph[i].p_filesz > fsz)
			vd_die("%s: segment beyond end of file", path);
		if (PG_DOWN(ph[i].p_vaddr) < lo)
			lo = PG_DOWN(ph[i].p_vaddr);
		if (PG_UP(ph[i].p_vaddr + ph[i].p_memsz) > hi)
			hi = PG_UP(ph[i].p_vaddr + ph[i].p_memsz);
	}
	if (!dyn || lo >= hi)
		vd_die("%s: no PT_LOAD or PT_DYNAMIC", path);
	void *base = mmap(NULL, hi - lo, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	if (base == MAP_FAILED)
		vd_die("%s: address space reservation failed", path);
	l->bias = (uintptr_t)base - lo;
	l->map_base = (uintptr_t)base;
	l->map_size = hi - lo;
	for (unsigned i = 0; i < eh->e_phnum; i++) {
		if (ph[i].p_type != PT_LOAD)
			continue;
		uint32_t start = PG_DOWN(ph[i].p_vaddr), fend = ph[i].p_vaddr + ph[i].p_filesz;
		uint32_t mend = PG_UP(ph[i].p_vaddr + ph[i].p_memsz);
		int prot = ((ph[i].p_flags & PF_R) ? PROT_READ : 0) | ((ph[i].p_flags & PF_W) ? PROT_WRITE : 0) |
			   ((ph[i].p_flags & PF_X) ? PROT_EXEC : 0);
		if (PG_UP(fend) > start) {
			if (mmap((void *)(l->bias + start), PG_UP(fend) - start, prot | PROT_WRITE,
				 MAP_PRIVATE | MAP_FIXED, fd, PG_DOWN(ph[i].p_offset)) == MAP_FAILED)
				vd_die("%s: segment map failed", path);
			if ((ph[i].p_flags & PF_W) && PG_UP(fend) > fend)
				memset((void *)(l->bias + fend), 0, PG_UP(fend) - fend);
		}
		if (mend > PG_UP(fend) && mmap((void *)(l->bias + PG_UP(fend)), mend - PG_UP(fend), prot | PROT_WRITE,
					       MAP_PRIVATE | MAP_FIXED | MAP_ANONYMOUS, -1, 0) == MAP_FAILED)
			vd_die("%s: bss map failed", path);
		/* file pages were mapped writable only to zero the tail; text goes back to its own protection */
		if (!(ph[i].p_flags & PF_W) && PG_UP(fend) > start)
			mprotect((void *)(l->bias + start), PG_UP(fend) - start, prot);
		if (ph[i].p_flags & PF_X)
			__builtin___clear_cache((char *)(l->bias + start), (char *)(l->bias + PG_UP(fend)));
	}
	/* dynamic section */
	memset(di, 0, sizeof(*di));
	const Elf32_Dyn *d = (const void *)(l->bias + dyn->p_vaddr);
	unsigned needed_off[16], nn = 0;
	for (; d->d_tag != DT_NULL; d++) {
		uintptr_t v = d->d_un.d_ptr;
		switch (d->d_tag) {
		case DT_NEEDED: if (nn < 16) needed_off[nn++] = v; break;
		case DT_STRTAB: di->strs = (const char *)(l->bias + v); break;
		case DT_SYMTAB: di->syms = (void *)(l->bias + v); break;
		case DT_REL: di->rel = (void *)(l->bias + v); break;
		case DT_RELSZ: di->relsz = v; break;
		case DT_JMPREL: di->jmprel = (void *)(l->bias + v); break;
		case DT_PLTRELSZ: di->jmprelsz = v; break;
		case DT_INIT: di->init = l->bias + v; break;
		case DT_FINI: di->fini = l->bias + v; break;
		case DT_INIT_ARRAY: di->init_array = (void *)(l->bias + v); break;
		case DT_INIT_ARRAYSZ: di->init_arraysz = v; break;
		case DT_FINI_ARRAY: di->fini_array = (void *)(l->bias + v); break;
		case DT_FINI_ARRAYSZ: di->fini_arraysz = v; break;
		case DT_TEXTREL: vd_die("%s: DT_TEXTREL is not supported", path);
		case DT_RELA: case DT_RELASZ: vd_die("%s: RELA relocations are not supported", path);
		}
	}
	if (!di->strs || !di->syms)
		vd_die("%s: no dynamic symbol table", path);
	for (unsigned i = 0; i < nn; i++)
		di->needed[di->nneeded++] = needed_off[i];
	/* symbol count from the section headers (.dynsym), else the distance to .dynstr */
	l->syms = di->syms;
	l->strs = di->strs;
	l->nsyms = 0;
	if (eh->e_shoff && eh->e_shentsize == sizeof(Elf32_Shdr) &&
	    eh->e_shoff + (size_t)eh->e_shnum * sizeof(Elf32_Shdr) <= fsz) {
		const Elf32_Shdr *sh = (const void *)(f + eh->e_shoff);
		for (unsigned i = 0; i < eh->e_shnum; i++)
			if (sh[i].sh_type == SHT_DYNSYM && sh[i].sh_entsize == sizeof(Elf32_Sym))
				l->nsyms = sh[i].sh_size / sizeof(Elf32_Sym);
	}
	if (!l->nsyms && (uintptr_t)di->strs > (uintptr_t)di->syms)
		l->nsyms = ((uintptr_t)di->strs - (uintptr_t)di->syms) / sizeof(Elf32_Sym);
	if (!l->nsyms)
		vd_die("%s: cannot size the dynamic symbol table", path);
	l->init = di->init;
	l->fini = di->fini;
	l->init_array = di->init_array;
	l->n_init = di->init_arraysz / 4;
	l->fini_array = di->fini_array;
	l->n_fini = di->fini_arraysz / 4;
}

static void relro_apply(struct vd_lib *l, const uint8_t *f)
{
	const Elf32_Ehdr *eh = (const void *)f;
	const Elf32_Phdr *ph = (const void *)(f + eh->e_phoff);
	for (unsigned i = 0; i < eh->e_phnum; i++)
		if (ph[i].p_type == PT_GNU_RELRO) {
			uint32_t s = PG_DOWN(ph[i].p_vaddr), e = PG_UP(ph[i].p_vaddr + ph[i].p_memsz);
			if (mprotect((void *)(l->bias + s), e - s, PROT_READ))
				vd_die("%s: RELRO mprotect failed", l->name);
		}
}

static uintptr_t resolve(struct vd_loader *ld, struct vd_lib *self, const struct dyninfo *di, unsigned symi)
{
	const Elf32_Sym *s = &di->syms[symi];
	const char *name = di->strs + s->st_name;
	if (s->st_shndx != SHN_UNDEF) {
		self->n_internal++;
		return self->bias + s->st_value;
	}
	void *p = vd_sym(ld, name);
	if (p) {
		self->n_internal++;
		return (uintptr_t)p;
	}
	p = vd_shim_lookup(name);
	if (p) {
		self->n_shim++;
		VLOG(2, "%s: %s -> shim", self->name, name);
		return (uintptr_t)p;
	}
	if (ELF32_ST_BIND(s->st_info) == STB_WEAK) {
		VLOG(1, "%s: weak import %s left null", self->name, name);
		return 0;
	}
	self->n_trap++;
	fprintf(stderr, "techo5-vdec: warning: %s imports %s: no shim, trap stub\n", self->name, name);
	return (uintptr_t)make_trap(ld, name);
}

static void reloc_table(struct vd_loader *ld, struct vd_lib *l, const struct dyninfo *di, const Elf32_Rel *r, unsigned sz)
{
	for (unsigned i = 0; i < sz / sizeof(Elf32_Rel); i++) {
		uint32_t *P = (uint32_t *)(l->bias + r[i].r_offset);
		unsigned type = ELF32_R_TYPE(r[i].r_info), sym = ELF32_R_SYM(r[i].r_info);
		switch (type) {
		case R_ARM_RELATIVE: *P += l->bias; l->nreloc[0]++; break;
		case R_ARM_GLOB_DAT: *P = resolve(ld, l, di, sym); l->nreloc[1]++; break;
		case R_ARM_JUMP_SLOT: *P = resolve(ld, l, di, sym); l->nreloc[2]++; break;
		case R_ARM_ABS32: *P += resolve(ld, l, di, sym); l->nreloc[3]++; break;
		default: vd_die("%s: unsupported relocation type %u at 0x%x", l->name, type, r[i].r_offset);
		}
	}
}

static int is_loadable(const char *n)
{
	for (int i = 0; loadable[i]; i++)
		if (!strcmp(n, loadable[i]))
			return 1;
	return 0;
}

static int load_one(struct vd_loader *ld, const char *name)
{
	for (unsigned i = 0; i < ld->nlib; i++)
		if (!strcmp(ld->lib[i].name, name))
			return i;
	if (ld->nlib >= VD_MAX_LIBS)
		vd_die("too many libraries");
	char path[512];
	snprintf(path, sizeof(path), "%s/%s", ld->dir, name);
	int fd = open(path, O_RDONLY | O_CLOEXEC);
	if (fd < 0)
		vd_die("cannot open %s", path);
	struct stat st;
	if (fstat(fd, &st) || st.st_size < (off_t)sizeof(Elf32_Ehdr))
		vd_die("%s: bad file", path);
	uint8_t *f = mmap(NULL, st.st_size, PROT_READ, MAP_PRIVATE, fd, 0);
	if (f == MAP_FAILED)
		vd_die("%s: cannot read", path);
	struct vd_lib *l = calloc(1, sizeof(*l));
	struct dyninfo di;
	snprintf(l->name, sizeof(l->name), "%s", name);
	map_lib(l, f, st.st_size, fd, path, &di);
	/* dependencies first (load order = dependency order), the rest are served by shims */
	for (unsigned i = 0; i < di.nneeded; i++) {
		const char *dn = di.strs + di.needed[i];
		if (is_loadable(dn) && strcmp(dn, name))
			load_one(ld, dn);
		else if (l->n_needed_stub < 16)
			snprintf(l->needed_stub[l->n_needed_stub++], 40, "%s", dn);
	}
	unsigned idx = ld->nlib++;
	ld->lib[idx] = *l;
	free(l);
	l = &ld->lib[idx];
	reloc_table(ld, l, &di, di.rel, di.relsz);
	reloc_table(ld, l, &di, di.jmprel, di.jmprelsz);
	relro_apply(l, f);
	munmap(f, st.st_size);
	close(fd);
	VLOG(1, "loaded %s at 0x%lx: %u relative, %u glob_dat, %u jump_slot, %u abs32; %u shim imports, %u trap stubs",
	     l->name, (unsigned long)l->bias, l->nreloc[0], l->nreloc[1], l->nreloc[2], l->nreloc[3], l->n_shim, l->n_trap);
	return idx;
}

int vd_load(struct vd_loader *ld, const char *dir, const char *top)
{
	g_ld = ld;
	ld->dir = dir;
	return load_one(ld, top);
}

static void call0(uintptr_t fn)
{
	((void (*)(void))fn)();
}

void vd_run_init(struct vd_loader *ld)
{
	for (unsigned i = 0; i < ld->nlib; i++) {
		struct vd_lib *l = &ld->lib[i];
		if (l->init)
			call0(l->init);
		for (unsigned k = 0; k < l->n_init; k++)
			if (l->init_array[k] && l->init_array[k] != 0xffffffffu)
				call0(l->init_array[k]);
		VLOG(1, "%s: init done (DT_INIT %s, %u init_array)", l->name, l->init ? "yes" : "no", l->n_init);
	}
}

void vd_run_fini(struct vd_loader *ld)
{
	for (unsigned i = ld->nlib; i-- > 0;) {
		struct vd_lib *l = &ld->lib[i];
		for (unsigned k = l->n_fini; k-- > 0;)
			if (l->fini_array[k] && l->fini_array[k] != 0xffffffffu)
				call0(l->fini_array[k]);
		if (l->fini)
			call0(l->fini);
	}
}
