/*
 * abmark: mark the running A/B slot as successfully booted, as Android's update_verifier does.
 *
 * The Smart Display's bootloader (Qualcomm LK, Android Things) keeps the A/B state in the GPT, in the
 * attribute field of the boot_a / boot_b entries: bit 50 active, bits 51-53 tries left, bit 54
 * successful, bit 55 unbootable. Flashing boot_X clears "successful", and while it is clear the
 * bootloader counts tries down until the slot is marked unbootable and the other slot boots. Android
 * sets the bit after every good boot; this does the same for TECHO5.
 *
 * It only ever sets bit 54 of one entry, in the two copies the bootloader keeps it in: the primary
 * GPT at LBA 1 and the copy in the eMMC's last sector. On amber that last copy is the factory table
 * (another oem/userdata layout); the primary header points to a third copy at LBA 7405567, left by the
 * repartitioning, whose slot attributes are all zero and which the bootloader never updates
 * (checked 2026-12-20). So, as the bootloader does, this finds boot_X in each of the two arrays and
 * changes its attributes only, and leaves the third copy alone. It refuses unless both copies are
 * valid and agree on boot_X's attributes, writes the last-sector copy first, then the primary, and
 * reads both back. With nothing to do it writes nothing.
 *
 * Usage: abmark [-n] [-d device] [-s suffix]
 *   -n  dry run: say what would change, write nothing
 *   -d  the eMMC (default /dev/mmcblk0)
 *   -s  the slot suffix (default androidboot.slot_suffix from /proc/cmdline; without one, as on
 *       TECHO5's mainline kernel, which lk2nd starts from extlinux.conf with a command line of its own,
 *       the slot whose boot_X entry is marked active in the primary GPT: the one the bootloader, and
 *       so lk2nd in its boot partition, started)
 * Exit: 0 marked or already marked, 1 refused or failed, 2 usage.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <sys/ioctl.h>
#include <sys/stat.h>
#include <linux/fs.h>

#define SECT 512
#define SUCCESS_BIT 54

static uint32_t crc_table[256];

static void crc_init(void)
{
	for (uint32_t i = 0; i < 256; i++) {
		uint32_t c = i;
		for (int k = 0; k < 8; k++)
			c = c & 1 ? 0xedb88320u ^ (c >> 1) : c >> 1;
		crc_table[i] = c;
	}
}

static uint32_t crc32(const uint8_t *p, size_t n)
{
	uint32_t c = 0xffffffffu;
	while (n--)
		c = crc_table[(c ^ *p++) & 0xff] ^ (c >> 8);
	return c ^ 0xffffffffu;
}

static uint32_t le32(const uint8_t *p) { return p[0] | p[1] << 8 | p[2] << 16 | (uint32_t)p[3] << 24; }
static uint64_t le64(const uint8_t *p) { return le32(p) | (uint64_t)le32(p + 4) << 32; }
static void put32(uint8_t *p, uint32_t v) { for (int i = 0; i < 4; i++) p[i] = v >> (8 * i); }
static void put64(uint8_t *p, uint64_t v) { for (int i = 0; i < 8; i++) p[i] = v >> (8 * i); }

struct gpt {
	uint64_t lba;          /* where this header is */
	uint8_t hdr[SECT];
	uint32_t hdr_size;
	uint64_t alt_lba, entries_lba;
	uint32_t num, esz;
	uint8_t *entries;
	size_t entries_len;
};

static int rd(int fd, uint64_t lba, void *buf, size_t len)
{
	ssize_t n = pread(fd, buf, len, (off_t)(lba * SECT));
	if (n != (ssize_t)len) {
		fprintf(stderr, "abmark: read at LBA %llu: %s\n", (unsigned long long)lba, n < 0 ? strerror(errno) : "short");
		return -1;
	}
	return 0;
}

static int wr(int fd, uint64_t lba, const void *buf, size_t len)
{
	ssize_t n = pwrite(fd, buf, len, (off_t)(lba * SECT));
	if (n != (ssize_t)len) {
		fprintf(stderr, "abmark: write at LBA %llu: %s\n", (unsigned long long)lba, n < 0 ? strerror(errno) : "short");
		return -1;
	}
	return 0;
}

static uint32_t hdr_crc(const struct gpt *g)
{
	uint8_t h[SECT];
	memcpy(h, g->hdr, g->hdr_size);
	put32(h + 16, 0);
	return crc32(h, g->hdr_size);
}

/* Reads and checks one copy: signature, header CRC, its own LBA, entry array CRC. */
static int load(int fd, uint64_t lba, struct gpt *g, const char *what)
{
	memset(g, 0, sizeof(*g));
	g->lba = lba;
	if (rd(fd, lba, g->hdr, SECT))
		return -1;
	if (memcmp(g->hdr, "EFI PART", 8)) {
		fprintf(stderr, "abmark: %s GPT header at LBA %llu: no signature\n", what, (unsigned long long)lba);
		return -1;
	}
	g->hdr_size = le32(g->hdr + 12);
	if (g->hdr_size < 92 || g->hdr_size > SECT) {
		fprintf(stderr, "abmark: %s GPT header size %u\n", what, g->hdr_size);
		return -1;
	}
	if (hdr_crc(g) != le32(g->hdr + 16)) {
		fprintf(stderr, "abmark: %s GPT header CRC mismatch\n", what);
		return -1;
	}
	if (le64(g->hdr + 24) != lba) {
		fprintf(stderr, "abmark: %s GPT header says it is at LBA %llu, read at %llu\n", what,
			(unsigned long long)le64(g->hdr + 24), (unsigned long long)lba);
		return -1;
	}
	g->alt_lba = le64(g->hdr + 32);
	g->entries_lba = le64(g->hdr + 72);
	g->num = le32(g->hdr + 80);
	g->esz = le32(g->hdr + 84);
	if (g->esz < 128 || g->esz > 1024 || g->num == 0 || g->num > 1024) {
		fprintf(stderr, "abmark: %s GPT: %u entries of %u bytes\n", what, g->num, g->esz);
		return -1;
	}
	g->entries_len = (size_t)g->num * g->esz;
	size_t sectors = (g->entries_len + SECT - 1) / SECT;
	g->entries = calloc(sectors, SECT);
	if (!g->entries || rd(fd, g->entries_lba, g->entries, sectors * SECT))
		return -1;
	if (crc32(g->entries, g->entries_len) != le32(g->hdr + 88)) {
		fprintf(stderr, "abmark: %s GPT entry array CRC mismatch\n", what);
		return -1;
	}
	return 0;
}

static int find(const struct gpt *g, const char *name)
{
	for (uint32_t i = 0; i < g->num; i++) {
		const uint8_t *e = g->entries + (size_t)i * g->esz;
		int ok = 1;
		size_t k;
		for (k = 0; k < 36; k++) {
			uint16_t ch = e[56 + 2 * k] | e[57 + 2 * k] << 8;
			char want = name[k];
			if (ch != (uint8_t)want) {
				ok = 0;
				break;
			}
			if (!want)
				break;
		}
		if (ok && k < 36)
			return (int)i;
	}
	return -1;
}

/* Puts the changed entry array and its CRC into one copy and writes it (entries, then header). */
static int store(int fd, struct gpt *g, const uint8_t *entries)
{
	size_t sectors = (g->entries_len + SECT - 1) / SECT;
	memcpy(g->entries, entries, g->entries_len);
	put32(g->hdr + 88, crc32(g->entries, g->entries_len));
	put32(g->hdr + 16, hdr_crc(g));
	if (wr(fd, g->entries_lba, g->entries, sectors * SECT) || fsync(fd))
		return -1;
	if (wr(fd, g->lba, g->hdr, SECT) || fsync(fd))
		return -1;
	return 0;
}

static int cmdline_suffix(char *out, size_t len)
{
	char buf[4096];
	FILE *f = fopen("/proc/cmdline", "r");
	if (!f)
		return -1;
	size_t n = fread(buf, 1, sizeof(buf) - 1, f);
	fclose(f);
	buf[n] = 0;
	char *p = strstr(buf, "androidboot.slot_suffix=");
	if (!p)
		return -1;
	p += strlen("androidboot.slot_suffix=");
	size_t k = strcspn(p, " \n");
	if (k == 0 || k >= len)
		return -1;
	memcpy(out, p, k);
	out[k] = 0;
	return 0;
}

static void show(const char *what, uint64_t a)
{
	printf("%s: active %u, tries %u, successful %u, unbootable %u\n", what, (unsigned)(a >> 50 & 1),
	       (unsigned)(a >> 51 & 7), (unsigned)(a >> 54 & 1), (unsigned)(a >> 55 & 1));
}

int main(int argc, char **argv)
{
	const char *dev = "/dev/mmcblk0";
	char suffix[8] = "";
	int dry = 0, opt;
	while ((opt = getopt(argc, argv, "nd:s:")) != -1) {
		switch (opt) {
		case 'n': dry = 1; break;
		case 'd': dev = optarg; break;
		case 's': snprintf(suffix, sizeof(suffix), "%s", optarg); break;
		default:
			fprintf(stderr, "usage: abmark [-n] [-d device] [-s suffix]\n");
			return 2;
		}
	}
	if (!suffix[0])
		cmdline_suffix(suffix, sizeof(suffix));
	if (suffix[0] && strcmp(suffix, "_a") && strcmp(suffix, "_b")) {
		fprintf(stderr, "abmark: slot suffix '%s'\n", suffix);
		return 1;
	}
	char name[16];
	crc_init();

	int fd = open(dev, dry ? O_RDONLY : O_RDWR | O_SYNC);
	if (fd < 0) {
		fprintf(stderr, "abmark: %s: %s\n", dev, strerror(errno));
		return 1;
	}
	uint64_t bytes = 0;
	struct stat st;
	if (fstat(fd, &st) == 0 && S_ISREG(st.st_mode))
		bytes = (uint64_t)st.st_size;
	else if (ioctl(fd, BLKGETSIZE64, &bytes) != 0) {
		fprintf(stderr, "abmark: %s: size: %s\n", dev, strerror(errno));
		return 1;
	}
	if (bytes < 64 * SECT) {
		fprintf(stderr, "abmark: %s: too small\n", dev);
		return 1;
	}
	uint64_t last = bytes / SECT - 1;
	struct gpt pri, bak;
	if (load(fd, 1, &pri, "primary") || load(fd, last, &bak, "last-sector"))
		return 1;
	if (!suffix[0]) {
		int ia = find(&pri, "boot_a"), ib = find(&pri, "boot_b");
		int aa = ia >= 0 && (le64(pri.entries + (size_t)ia * pri.esz + 48) >> 50 & 1);
		int ab = ib >= 0 && (le64(pri.entries + (size_t)ib * pri.esz + 48) >> 50 & 1);
		if (aa == ab) {
			fprintf(stderr, "abmark: no androidboot.slot_suffix on the command line, and %s slot is active\n",
				aa ? "more than one" : "no");
			return 1;
		}
		snprintf(suffix, sizeof(suffix), "%s", aa ? "_a" : "_b");
		printf("abmark: no slot on the command line; boot%s is the active one\n", suffix);
	}
	snprintf(name, sizeof(name), "boot%s", suffix);
	int i = find(&pri, name), j = find(&bak, name);
	if (i < 0 || j < 0) {
		fprintf(stderr, "abmark: no %s partition in the %s GPT\n", name, i < 0 ? "primary" : "last-sector");
		return 1;
	}
	uint8_t *e = pri.entries + (size_t)i * pri.esz;
	uint8_t *eb = bak.entries + (size_t)j * bak.esz;
	uint64_t attr = le64(e + 48);
	show(name, attr);
	if (le64(eb + 48) != attr || memcmp(e, eb, 32)) {
		show("last-sector copy", le64(eb + 48));
		fprintf(stderr, "abmark: the two copies disagree on %s; not touching either\n", name);
		return 1;
	}
	if (attr >> SUCCESS_BIT & 1) {
		printf("abmark: %s already marked successful\n", name);
		return 0;
	}
	if (attr >> 55 & 1) {
		fprintf(stderr, "abmark: %s is marked unbootable; not marking it\n", name);
		return 1;
	}
	uint64_t want = attr | (uint64_t)1 << SUCCESS_BIT;
	if (dry) {
		show("would become", want);
		printf("abmark: dry run; would write the GPT at LBA 1 and at LBA %llu\n", (unsigned long long)last);
		return 0;
	}
	uint8_t *cp = malloc(pri.entries_len), *cb = malloc(bak.entries_len);
	if (!cp || !cb)
		return 1;
	memcpy(cp, pri.entries, pri.entries_len);
	memcpy(cb, bak.entries, bak.entries_len);
	put64(cp + (size_t)i * pri.esz + 48, want);
	put64(cb + (size_t)j * bak.esz + 48, want);

	/* Last-sector copy first: until the primary is written the bootloader still reads the old, valid one. */
	if (store(fd, &bak, cb) || store(fd, &pri, cp))
		return 1;

	struct gpt p2, b2;
	if (load(fd, 1, &p2, "primary") || load(fd, last, &b2, "last-sector") ||
	    le64(p2.entries + (size_t)i * p2.esz + 48) != want || le64(b2.entries + (size_t)j * b2.esz + 48) != want) {
		fprintf(stderr, "abmark: read-back check failed\n");
		return 1;
	}
	show(name, want);
	printf("abmark: %s marked successful\n", name);
	close(fd);
	return 0;
}
