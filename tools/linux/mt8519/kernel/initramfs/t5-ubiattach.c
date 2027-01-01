// SPDX-License-Identifier: MIT
/*
 * t5-ubiattach: attach the Echo Pop (churro) MTD partition named "ubi0" as UBI device 0, for
 * READ-ONLY use by the flash-mode init (t5-flash). It refuses unless every MTD partition is
 * read-only (sysfs flags without MTD_WRITEABLE 0x400) and there are exactly 8 of them, so UBI
 * attaches in ro_mode and never writes the NAND (no scrub, no wear-leveling, no erase). After
 * the attach it checks /sys/class/ubi/ubi0/ro_mode == 1 and detaches again if not.
 * Attach parameters as the stock U-Boot passes them to Fire OS: VID header offset 2048,
 * max_beb_per1024 20.
 *
 * Built with the kernel's nolibc (tools/include/nolibc), no C library:
 *   aarch64-linux-gnu-gcc -Os -static -nostdlib -fno-pie -no-pie -fno-stack-protector -s \
 *     -include $KTREE/tools/include/nolibc/nolibc.h -o t5-ubiattach t5-ubiattach.c -lgcc
 * Exit status: 0 attached read-only (or already attached read-only), 1 refused or failed.
 *
 * Built with -DT5_UBI_RW (Stage 4 RAM-only proof kernel, UBI_RW=1 FLASH=1): the opposite check for
 * ubi0 only. ubi0 must be WRITEABLE, the other 7 partitions must still be read-only, and UBI must come
 * up with ro_mode == 0. Never packed into a FIT that goes to flash, and it refuses unless exactly one
 * CPU is online (/sys/devices/system/cpu/online == "0"): a RAM boot (2023 RAM U-Boot, no real BL31)
 * always has one, a boot from flash (Amazon's BL31) always has four, so a mis-flashed copy cannot
 * attach read-write.
 *
 * Built with -DT5_UBI_PROD (the release flash kernel, UBI_PROD=1): ubi0 writeable, the other 7 read-only,
 * any number of CPUs. Only safe with a kernel that has the TECHO5 UBI lock (patch 0025:
 * CONFIG_MTD_UBI_TECHO5_LOCK_VTBL + CONFIG_MTD_UBI_TECHO5_WRITABLE), so it proves the lock is live:
 * BEFORE the attach, opening the (writeable) /dev/mtd<ubi0> for writing must fail with EACCES, so a kernel
 * without the lock never attaches read-write at all; AFTER the attach, opening the volume "tee1" for writing
 * must fail with EROFS and opening "userdata" for writing must succeed. Opens only, nothing is written. The
 * same test runs if ubi0 is found already attached read-write. On any failure it detaches ubi0 (checked,
 * retried) and exits 1, so the unit comes up without storage rather than with an unguarded read-write UBI.
 */
#include <linux/types.h>
#include <mtd/ubi-user.h>

#define MTD_WRITEABLE 0x400
#if defined(T5_UBI_RW) && defined(T5_UBI_PROD)
#error "T5_UBI_RW and T5_UBI_PROD are exclusive"
#endif
#if defined(T5_UBI_RW) || defined(T5_UBI_PROD)
#define WANT_RO 0
#else
#define WANT_RO 1
#endif

static void say(const char *a, const char *b)
{
	write(2, "t5-ubiattach: ", 14);
	write(2, a, strlen(a));
	if (b)
		write(2, b, strlen(b));
	write(2, "\n", 1);
}

/* Read a small sysfs file into buf (NUL-terminated, trailing newline removed). 0 on success. */
static int rd(const char *path, char *buf, int len)
{
	int fd = open(path, O_RDONLY, 0);
	int n;

	if (fd < 0)
		return -1;
	n = read(fd, buf, len - 1);
	close(fd);
	if (n <= 0)
		return -1;
	buf[n] = 0;
	while (n > 0 && (buf[n - 1] == '\n' || buf[n - 1] == ' '))
		buf[--n] = 0;
	return 0;
}

/* Parse "0x..." (hex) or decimal; -1 on any other text. */
static long num(const char *s)
{
	long v = 0;
	int base = 10;

	if (s[0] == '0' && (s[1] == 'x' || s[1] == 'X')) {
		base = 16;
		s += 2;
	}
	if (!*s)
		return -1;
	for (; *s; s++) {
		int d;

		if (*s >= '0' && *s <= '9')
			d = *s - '0';
		else if (base == 16 && *s >= 'a' && *s <= 'f')
			d = *s - 'a' + 10;
		else if (base == 16 && *s >= 'A' && *s <= 'F')
			d = *s - 'A' + 10;
		else
			return -1;
		v = v * base + d;
	}
	return v;
}

static int ro_mode(void)
{
	char b[16];

	if (rd("/sys/class/ubi/ubi0/ro_mode", b, sizeof(b)))
		return -1;
	return (int)num(b);
}

static void path_n(char *out, const char *pre, int n, const char *post)
{
	char d[12];
	int i = 0, j;

	do {
		d[i++] = '0' + n % 10;
		n /= 10;
	} while (n);
	strcpy(out, pre);
	j = strlen(out);
	while (i)
		out[j++] = d[--i];
	while (*post)
		out[j++] = *post++;
	out[j] = 0;
}

#ifdef T5_UBI_PROD
/* 1 if a write open of /dev/mtd<mtd> fails with EACCES (the TECHO5 raw-MTD lock), else 0. Opens only. */
static int mtd_lock_ok(int mtd)
{
	char dev[32];
	int fd;

	path_n(dev, "/dev/mtd", mtd, "");
	fd = open(dev, O_RDWR, 0);
	if (fd >= 0) {
		close(fd);
		say("raw ubi0 MTD opened for writing: the TECHO5 MTD lock is NOT active", 0);
		return 0;
	}
	if (errno != EACCES) {
		say("raw ubi0 MTD write open failed, but not with EACCES", 0);
		return 0;
	}
	return 1;
}

/* Open the volume NAME for writing (retrying while devtmpfs creates the node) and close it again at once.
 * Returns 0 if it opened, else the errno; -1 if NAME is not exactly one volume. Nothing is written. */
static int vol_write_open(const char *name)
{
	char p[96], b[64], dev[32];
	int i, t, fd, found = 0, err = -1;

	for (i = 0; i < 128; i++) {
		path_n(p, "/sys/class/ubi/ubi0_", i, "/name");
		if (rd(p, b, sizeof(b)) || strcmp(b, name))
			continue;
		found++;
		path_n(dev, "/dev/ubi0_", i, "");
		for (t = 0; t < 50; t++) {
			fd = open(dev, O_RDWR, 0);
			if (fd >= 0) {
				close(fd);
				err = 0;
				break;
			}
			err = errno;
			if (err != ENOENT)
				break;
			msleep(100);
		}
	}
	return found == 1 ? err : -1;
}

/* 0 if the lock is live on the attached ubi0: tee1 refused (EROFS), userdata allowed, raw MTD refused.
 * in_use: ubi0 was found already attached, so userdata may already have its one writer (UBIFS): EBUSY there
 * also means "not refused by the allow-list". */
static int lock_selftest(int mtd, int in_use)
{
	int u;

	if (vol_write_open("tee1") != EROFS) {
		say("tee1 was not refused for writing with EROFS: the UBI write allow-list is NOT active", 0);
		return 1;
	}
	u = vol_write_open("userdata");
	if (u != 0 && !(in_use && u == EBUSY)) {
		say("userdata could not be opened for writing", 0);
		return 1;
	}
	return mtd_lock_ok(mtd) ? 0 : 1;
}

/* Detach ubi0 through /dev/ubi_ctrl, retrying while busy. 0 if it is gone. */
static int detach_ubi0(void)
{
	int fd, i;
	int32_t dev = 0;

	fd = open("/dev/ubi_ctrl", O_RDONLY, 0);
	if (fd < 0) {
		say("DETACH FAILED: cannot open /dev/ubi_ctrl; ubi0 stays attached with an unverified lock", 0);
		return 1;
	}
	for (i = 0; i < 20; i++) {
		if (ioctl(fd, UBI_IOCDET, &dev) == 0 || ro_mode() < 0)
			break;
		msleep(100);
	}
	close(fd);
	if (ro_mode() >= 0) {
		say("DETACH FAILED: ubi0 is still attached read-write with an unverified lock", 0);
		return 1;
	}
	return 0;
}
#endif

int main(void)
{
	char p[96], b[64];
	int n = 0, ubi = -1, i, fd, r;
	struct ubi_attach_req req;

#ifdef T5_UBI_RW
	if (rd("/sys/devices/system/cpu/online", b, sizeof(b)) || strcmp(b, "0")) {
		say("read-write build: more than one CPU online (booted from flash?), refusing", 0);
		return 1;
	}
#endif
	if (ro_mode() >= 0) {
		if (ro_mode() == WANT_RO) {
#ifdef T5_UBI_PROD
			long m;

			if (rd("/sys/class/ubi/ubi0/mtd_num", b, sizeof(b)) || (m = num(b)) < 0 ||
			    lock_selftest((int)m, 1)) {
				say("ubi0 already attached read-write but the lock self-test FAILED: detaching", 0);
				detach_ubi0();
				return 1;
			}
			say("ubi0 already attached read-write; UBI lock self-test passed", 0);
			return 0;
#else
			say(WANT_RO ? "ubi0 already attached read-only" : "ubi0 already attached read-write", 0);
			return 0;
#endif
		}
		say("ubi0 is attached in the other mode: refusing", 0);
		return 1;
	}
	for (i = 0; i < 32; i++) {
		long f;

		path_n(p, "/sys/class/mtd/mtd", i, "/flags");
		if (rd(p, b, sizeof(b)))
			continue;
		f = num(b);
		if (f < 0) {
			say("unreadable flags: ", p);
			return 1;
		}
		n++;
		path_n(p, "/sys/class/mtd/mtd", i, "/name");
		if (rd(p, b, sizeof(b))) {
			say("unreadable name: ", p);
			return 1;
		}
		if (!strcmp(b, "ubi0")) {
			if (ubi >= 0) {
				say("more than one MTD named ubi0", 0);
				return 1;
			}
			ubi = i;
			if ((!(f & MTD_WRITEABLE)) != WANT_RO) {
				say(WANT_RO ? "ubi0 is writeable, refusing to attach" :
					      "ubi0 is read-only, refusing (this build attaches read-write)", 0);
				return 1;
			}
		} else if (f & MTD_WRITEABLE) {
			say("an MTD partition other than ubi0 is writeable, refusing to attach: ", p);
			return 1;
		}
	}
	if (n != 8 || ubi < 0) {
		say("expected 8 MTD partitions including ubi0", 0);
		return 1;
	}
#ifdef T5_UBI_PROD
	if (!mtd_lock_ok(ubi)) {
		say("raw MTD lock not active: refusing to attach read-write", 0);
		return 1;
	}
#endif
	memset(&req, 0, sizeof(req));
	req.ubi_num = 0;
	req.mtd_num = ubi;
	req.vid_hdr_offset = 2048;
	req.max_beb_per1024 = 20;
	fd = open("/dev/ubi_ctrl", O_RDONLY, 0);
	if (fd < 0) {
		say("cannot open /dev/ubi_ctrl", 0);
		return 1;
	}
	r = ioctl(fd, UBI_IOCATT, &req);
	if (r < 0) {
		close(fd);
		say("attach failed (see dmesg)", 0);
		return 1;
	}
	for (i = 0; i < 50 && ro_mode() < 0; i++)
		msleep(100);
	if (ro_mode() != WANT_RO) {
		int32_t dev = 0;

		ioctl(fd, UBI_IOCDET, &dev);
		close(fd);
		say("ubi0 did not come up in the expected ro_mode: detached again", 0);
		return 1;
	}
#ifdef T5_UBI_PROD
	close(fd);
	if (lock_selftest(ubi, 0)) {
		if (detach_ubi0() == 0)
			say("UBI lock self-test FAILED: detached ubi0 again (no storage this boot)", 0);
		return 1;
	}
	say("UBI lock self-test passed (tee1 EROFS, userdata writable, raw mtd EACCES)", 0);
	say("attached ubi0 READ-WRITE (ro_mode=0)", 0);
	return 0;
#else
	close(fd);
	say(WANT_RO ? "attached ubi0 read-only (ro_mode=1)" : "attached ubi0 READ-WRITE (ro_mode=0)", 0);
	return 0;
#endif
}
