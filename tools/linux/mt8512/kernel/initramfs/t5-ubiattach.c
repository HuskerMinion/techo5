// SPDX-License-Identifier: MIT
/*
 * t5-ubiattach: tiny nolibc UBI attach helper for Echo Dot 4th Gen ("brownie", MT8512).
 *
 * Stock brownie U-Boot attaches ubi0 with `ubi.mtd=ubi0,4096,20,0`:
 *   - vid_hdr_offset = 4096 (no sub-page writes on MT8512 4096+256 SPI-NAND;
 *     LEB size = 262144 - 2 * 4096 = 253952 = 0x3E000 bytes)
 *   - max_beb_per1024 = 20
 *
 * Modes (compile-time, never run-time flags):
 *   default        read-only attach; verifies EVERY /sys/class/mtd/mtdN carries
 *                  the read-only flag (!(flags & MTD_WRITEABLE)) before attach.
 *   -DT5_UBI_RW    RAM-only RW proof: requires single-CPU RAM boot
 *                  (/sys/devices/system/cpu/online == "0") and verifies every
 *                  MTD partition OTHER than ubi0 is still read-only.
 *   -DT5_UBI_PROD  release flash kernel: attaches ubi0 read-write on normal SMP
 *                  flash boots, verifies non-ubi0 MTD partitions are read-only,
 *                  and self-tests the TECHO5 UBI volume-table lock (patch 0010):
 *                    1) UBI_IOCRMVOL on volume 9999 -> EROFS
 *                    2) opening tee1 O_WRONLY -> EROFS
 *                    3) opening /dev/mtd0 and ubi0's /dev/mtdN O_WRONLY -> EACCES
 *                  If any self-test fails, immediately detaches ubi0 and exits
 *                  non-zero so storage is left unattached.
 *
 * RW and PROD attach only after the kernel reports a positive MediaTek BBT load
 * and a clear fatal latch (/sys/kernel/t5safety/bbt_loaded == 1, fatal == 0,
 * patches 0030/0031). The check runs before everything else that could return
 * success, including the already-attached early return, so no path (first
 * attach, rescue retry, already attached) reaches read-write without it.
 * Every mode logs the target MTD's ecc_strength and bitflip_threshold once.
 * Volume modes (any build; they only need the volume's /dev/ubi0_N node, no MTD checks):
 *   t5-ubiattach --block VOL     create the read-only ubiblock device of volume VOL (UBI_IOCVOLCRBLK); an
 *                                existing one counts as success. The node is /dev/ubiblock0_N (mdev).
 *   t5-ubiattach --unblock VOL   remove it (UBI_IOCVOLRMBLK); none there counts as success.
 *   t5-ubiwrite VOL FILE         (this binary run as t5-ubiwrite) replace the whole content of boot_b with FILE and
 *                                read it back. Only boot_b is accepted, it is a hard allow-list. It writes per
 *                                logical eraseblock (UBI_IOCEBCH, atomic per LEB): the TECHO5 UBI table lock (patch
 *                                0010) refuses UBI_IOCVOLUP, but leaves LEB changes on the volumes of the write
 *                                allow-list alone. LEBs past the file end are unmapped, so they read as 0xFF.
 *                                Exit 0 only when the read-back matches; any other code means boot_b is not proven.
 *
 * Built by build.sh against $KTREE/tools/include/nolibc/nolibc.h.
 */

#if defined(T5_UBI_RW) && defined(T5_UBI_PROD)
#error "T5_UBI_RW and T5_UBI_PROD are mutually exclusive"
#endif

#include <linux/ioctl.h>

#define MTD_WRITEABLE		0x400

#define UBI_CTRL_IOC_MAGIC	'o'
#define UBI_IOC_MAGIC		'o'
#define UBI_DEV_NUM_AUTO	(-1)

struct ubi_attach_req {
	int32_t ubi_num;
	int32_t mtd_num;
	int32_t vid_hdr_offset;
	int16_t max_beb_per1024;
	int8_t disable_fm;
	int8_t need_resv_pool;
	int8_t padding[8];
};
_Static_assert(sizeof(struct ubi_attach_req) == 24, "ubi_attach_req ABI size must be 24");

#define UBI_IOCATT	_IOW(UBI_CTRL_IOC_MAGIC, 64, struct ubi_attach_req)
#define UBI_IOCDET	_IOW(UBI_CTRL_IOC_MAGIC, 65, int32_t)
#define UBI_IOCRMVOL	_IOW(UBI_IOC_MAGIC, 1, int32_t)

#define UBI_VOL_IOC_MAGIC	'O'
#define UBI_IOCEBER		_IOW(UBI_VOL_IOC_MAGIC, 1, int32_t)
#define UBI_IOCEBCH		_IOW(UBI_VOL_IOC_MAGIC, 2, int32_t)
#define UBI_IOCVOLCRBLK		0x40804f07u	/* _IOW('O', 7, struct ubi_blkcreate_req), 128 bytes */
#define UBI_IOCVOLRMBLK		0x00004f08u	/* _IO('O', 8) */

struct ubi_leb_change_req {
	int32_t lnum;
	int32_t bytes;
	int8_t dtype;
	int8_t padding[7];
} __attribute__((packed));
_Static_assert(sizeof(struct ubi_leb_change_req) == 16, "ubi_leb_change_req ABI size must be 16");

static void msg(const char *s)
{
	size_t n = 0;

	while (s[n])
		n++;
	(void)write(2, s, n);
}

static int read_small(const char *path, char *buf, size_t cap)
{
	int fd = open(path, O_RDONLY, 0);
	ssize_t r;

	if (fd < 0)
		return -1;
	r = read(fd, buf, cap - 1);
	close(fd);
	if (r <= 0)
		return -1;
	while (r > 0 && (buf[r - 1] == '\n' || buf[r - 1] == '\r'))
		r--;
	buf[r] = '\0';
	return 0;
}

static int parse_hex_or_dec(const char *s, unsigned long *out)
{
	unsigned long v = 0;
	int base = 10;

	if (s[0] == '0' && (s[1] == 'x' || s[1] == 'X')) {
		base = 16;
		s += 2;
	}
	if (!*s)
		return -1;
	while (*s) {
		unsigned int d;

		if (*s >= '0' && *s <= '9')
			d = (unsigned int)(*s - '0');
		else if (base == 16 && *s >= 'a' && *s <= 'f')
			d = 10u + (unsigned int)(*s - 'a');
		else if (base == 16 && *s >= 'A' && *s <= 'F')
			d = 10u + (unsigned int)(*s - 'A');
		else
			return -1;
		v = v * (unsigned long)base + d;
		s++;
	}
	*out = v;
	return 0;
}

static void fmt_path(char *dst, const char *p1, int idx, const char *p2)
{
	char num[16];
	int n = 0, i = 0;

	if (idx == 0) {
		num[n++] = '0';
	} else {
		int t = idx;
		char rev[16];
		int rn = 0;

		while (t > 0) {
			rev[rn++] = (char)('0' + (t % 10));
			t /= 10;
		}
		while (rn > 0)
			num[n++] = rev[--rn];
	}
	num[n] = '\0';

	while (*p1)
		dst[i++] = *p1++;
	for (int j = 0; j < n; j++)
		dst[i++] = num[j];
	while (*p2)
		dst[i++] = *p2++;
	dst[i] = '\0';
}

/* Append src to dst at *n (bounded by cap), always NUL-terminated. */
static void cat(char *dst, size_t *n, size_t cap, const char *src)
{
	while (*src && *n + 1 < cap)
		dst[(*n)++] = *src++;
	dst[*n] = '\0';
}

/* log_ecc builds its whole line in a buffer: /dev/kmsg makes one record per write(2). */
static void log_ecc(int idx)
{
	char p1[64], p2[64], v1[32], v2[32], num[16];

	fmt_path(p1, "/sys/class/mtd/mtd", idx, "/ecc_strength");
	fmt_path(p2, "/sys/class/mtd/mtd", idx, "/bitflip_threshold");
	if (read_small(p1, v1, sizeof(v1)) < 0)
		strcpy(v1, "?");
	if (read_small(p2, v2, sizeof(v2)) < 0)
		strcpy(v2, "?");
	fmt_path(num, "", idx, "");
	{
		char l1[80];
		size_t n = 0;

		cat(l1, &n, sizeof(l1), "t5-ubiattach: mtd");
		cat(l1, &n, sizeof(l1), num);
		cat(l1, &n, sizeof(l1), " ecc_strength ");
		cat(l1, &n, sizeof(l1), v1);
		cat(l1, &n, sizeof(l1), " bitflip_threshold ");
		cat(l1, &n, sizeof(l1), v2);
		cat(l1, &n, sizeof(l1), " (expected 12 / 9)\n");
		(void)write(2, l1, n);
	}
}

#if defined(T5_UBI_RW) || defined(T5_UBI_PROD)
/* Read-write attach needs a positive MediaTek BBT load and a clear fatal latch. */
static int rw_gate(void)
{
	char v[16];

	if (read_small("/sys/kernel/t5safety/bbt_loaded", v, sizeof(v)) < 0 || strcmp(v, "1") != 0) {
		msg("t5-ubiattach: refused read-write: no positive MediaTek BBT load (or /sys/kernel/t5safety missing)\n");
		return -1;
	}
	if (read_small("/sys/kernel/t5safety/fatal", v, sizeof(v)) < 0 || strcmp(v, "0") != 0) {
		msg("t5-ubiattach: refused read-write: flash safety latch is set (or unreadable)\n");
		return -1;
	}
	return 0;
}
#endif
static void msgn(const char *s, long v)
{
	char num[24];
	int n = 0;
	unsigned long u = v < 0 ? (unsigned long)-v : (unsigned long)v;
	char rev[24];
	int rn = 0;

	msg(s);
	if (v < 0)
		num[n++] = '-';
	if (u == 0)
		rev[rn++] = '0';
	while (u > 0) {
		rev[rn++] = (char)('0' + (u % 10));
		u /= 10;
	}
	while (rn > 0)
		num[n++] = rev[--rn];
	num[n++] = '\n';
	(void)write(2, num, (size_t)n);
}

/* The index N of the UBI volume called @name on ubi0 (/dev/ubi0_N), or -1. */
static int find_vol(const char *name)
{
	for (int v = 0; v < 128; v++) {
		char vp[64], vname[64];

		fmt_path(vp, "/sys/class/ubi/ubi0_", v, "/name");
		if (read_small(vp, vname, sizeof(vname)) < 0)
			continue;
		if (strcmp(vname, name) == 0)
			return v;
	}
	return -1;
}

static int sys_num(const char *p1, int idx, const char *p2, unsigned long *out)
{
	char path[64], val[32];

	fmt_path(path, p1, idx, p2);
	return (read_small(path, val, sizeof(val)) < 0) ? -1 : parse_hex_or_dec(val, out);
}

/* --block / --unblock VOL: exit 0 on success, 2 usage, 3 no such volume, 4 open failed, 5 ioctl failed */
static int block_mode(int create, const char *name)
{
	static char zero[128];
	int v, fd, r;

	if (!name || !name[0]) {
		msg("t5-ubiattach: --block/--unblock needs a volume name\n");
		return 2;
	}
	v = find_vol(name);
	if (v < 0) {
		msg("t5-ubiattach: no such UBI volume\n");
		return 3;
	}
	{
		char dev[32];

		fmt_path(dev, "/dev/ubi0_", v, "");
		fd = open(dev, O_RDONLY, 0);
	}
	if (fd < 0) {
		msgn("t5-ubiattach: cannot open the volume node, errno ", errno);
		return 4;
	}
	errno = 0;
	if (create)
		r = ioctl(fd, UBI_IOCVOLCRBLK, zero);
	else
		r = ioctl(fd, UBI_IOCVOLRMBLK, 0);
	close(fd);
	if (r < 0 && create && errno == EEXIST)
		return 0;
	if (r < 0 && !create && errno == ENODEV)
		return 0;
	if (r < 0) {
		msgn(create ? "t5-ubiattach: block create failed, errno " : "t5-ubiattach: block remove failed, errno ", errno);
		return 5;
	}
	return 0;
}

#define LEB_MAX 262144
static unsigned char wbuf[LEB_MAX], rbuf[LEB_MAX];

static int read_full(int fd, unsigned char *b, size_t n)
{
	size_t got = 0;

	while (got < n) {
		ssize_t r = read(fd, b + got, n - got);

		if (r <= 0)
			return -1;
		got += (size_t)r;
	}
	return 0;
}

/*
 * t5-ubiwrite VOL FILE. Exit: 0 written and read back equal; 2 usage or volume not allowed; 3 no such volume or
 * geometry; 4 file problem; 5 open failed; 6 write failed; 7 read-back differs. Past 0 boot_b is not proven.
 */
static int write_mode(const char *name, const char *file)
{
	unsigned long leb, nleb, minio;
	long fsize, left;
	int v, vfd, ffd;
	char dev[32];

	if (!name || !file || !file[0] || strcmp(name, "boot_b") != 0) {
		msg("t5-ubiwrite: usage: t5-ubiwrite boot_b FILE (boot_b is the only volume it writes)\n");
		return 2;
	}
	v = find_vol(name);
	if (v < 0) {
		msg("t5-ubiwrite: no boot_b volume\n");
		return 3;
	}
	if (sys_num("/sys/class/ubi/ubi0_", v, "/usable_eb_size", &leb) < 0 ||
	    sys_num("/sys/class/ubi/ubi0_", v, "/reserved_ebs", &nleb) < 0 ||
	    sys_num("/sys/class/ubi/ubi", 0, "/min_io_size", &minio) < 0 ||
	    leb == 0 || leb > LEB_MAX || nleb == 0 || minio == 0 || leb % minio) {
		msg("t5-ubiwrite: cannot read the volume geometry\n");
		return 3;
	}
	ffd = open(file, O_RDONLY, 0);
	if (ffd < 0) {
		msg("t5-ubiwrite: cannot open the file\n");
		return 4;
	}
	fsize = lseek(ffd, 0, SEEK_END);
	if (fsize <= 0 || (unsigned long)fsize > leb * nleb || lseek(ffd, 0, SEEK_SET) != 0) {
		msg("t5-ubiwrite: the file is empty or larger than the volume\n");
		close(ffd);
		return 4;
	}
	fmt_path(dev, "/dev/ubi0_", v, "");
	vfd = open(dev, O_RDWR, 0);
	if (vfd < 0) {
		msgn("t5-ubiwrite: cannot open boot_b for writing, errno ", errno);
		close(ffd);
		return 5;
	}

	left = fsize;
	for (unsigned long l = 0; l < nleb; l++) {
		if (left > 0) {
			size_t n = (unsigned long)left < leb ? (size_t)left : (size_t)leb;
			size_t padded = (n + minio - 1) / minio * minio;
			struct ubi_leb_change_req req;
			size_t put = 0;

			if (read_full(ffd, wbuf, n) < 0) {
				msg("t5-ubiwrite: cannot read the file\n");
				close(vfd); close(ffd);
				return 4;
			}
			memset(wbuf + n, 0xff, padded - n);
			memset(&req, 0, sizeof(req));
			req.lnum = (int32_t)l;
			req.bytes = (int32_t)padded;
			if (ioctl(vfd, UBI_IOCEBCH, &req) < 0) {
				msgn("t5-ubiwrite: LEB change failed, errno ", errno);
				close(vfd); close(ffd);
				return 6;
			}
			while (put < padded) {
				ssize_t w = write(vfd, wbuf + put, padded - put);

				if (w <= 0) {
					msgn("t5-ubiwrite: LEB write failed, errno ", errno);
					close(vfd); close(ffd);
					return 6;
				}
				put += (size_t)w;
			}
			left -= (long)n;
		} else {
			int32_t ln = (int32_t)l;

			if (ioctl(vfd, UBI_IOCEBER, &ln) < 0) {
				msgn("t5-ubiwrite: LEB erase failed, errno ", errno);
				close(vfd); close(ffd);
				return 6;
			}
		}
	}
	/* UBI propagates a failed sync (ubi_sync) through fsync(): the read-back below is not trusted past one */
	if (fsync(vfd) != 0) {
		msgn("t5-ubiwrite: fsync of boot_b failed, errno ", errno);
		close(vfd); close(ffd);
		return 6;
	}
	if (close(vfd) != 0) {
		msgn("t5-ubiwrite: close of boot_b failed, errno ", errno);
		close(ffd);
		return 6;
	}

	/* read back: the file bytes, then 0xFF (erased or unmapped) to the end of the volume */
	vfd = open(dev, O_RDONLY, 0);
	if (vfd < 0 || lseek(ffd, 0, SEEK_SET) != 0) {
		msg("t5-ubiwrite: cannot reopen boot_b for the read-back\n");
		if (vfd >= 0)
			close(vfd);
		close(ffd);
		return 7;
	}
	left = fsize;
	for (unsigned long l = 0; l < nleb; l++) {
		size_t n = left <= 0 ? 0 : ((unsigned long)left < leb ? (size_t)left : (size_t)leb);

		if (read_full(vfd, rbuf, (size_t)leb) < 0) {
			msg("t5-ubiwrite: read-back read failed\n");
			close(vfd); close(ffd);
			return 7;
		}
		if (n) {
			if (read_full(ffd, wbuf, n) < 0 || memcmp(rbuf, wbuf, n) != 0) {
				msg("t5-ubiwrite: read-back differs from the file\n");
				close(vfd); close(ffd);
				return 7;
			}
		}
		for (size_t i = n; i < (size_t)leb; i++) {
			if (rbuf[i] != 0xff) {
				msg("t5-ubiwrite: read-back is not erased past the file\n");
				close(vfd); close(ffd);
				return 7;
			}
		}
		left -= (long)n;
	}
	close(vfd);
	close(ffd);
	return 0;
}

int main(int argc, char **argv)
{
	const char *want_name = (argc > 1 && argv[1][0]) ? argv[1] : "ubi0";
	int ubi_mtd = -1;
	int seen = 0;
	int ctrl_fd;
	struct ubi_attach_req req;

	{
		size_t n0 = 0, base = 0;

		while (argv[0][n0]) {
			if (argv[0][n0] == '/')
				base = n0 + 1;
			n0++;
		}
		if (strcmp(argv[0] + base, "t5-ubiwrite") == 0)
			return write_mode(argc > 1 ? argv[1] : 0, argc > 2 ? argv[2] : 0);
	}
	if (argc > 1 && strcmp(argv[1], "--block") == 0)
		return block_mode(1, argc > 2 ? argv[2] : 0);
	if (argc > 1 && strcmp(argv[1], "--unblock") == 0)
		return block_mode(0, argc > 2 ? argv[2] : 0);

#ifdef T5_UBI_RW
	{
		char online[32];

		if (read_small("/sys/devices/system/cpu/online", online, sizeof(online)) < 0 ||
		    strcmp(online, "0") != 0) {
			msg("t5-ubiattach(RW): refused: SMP online != 0 (not a RAM-only boot)\n");
			return 2;
		}
	}
#endif

	for (int i = 0; i < 16; i++) {
		char p_name[64], p_flags[64], name[64], fstr[32];
		unsigned long flags = 0;

		fmt_path(p_name, "/sys/class/mtd/mtd", i, "/name");
		if (read_small(p_name, name, sizeof(name)) < 0)
			continue;
		seen++;
		fmt_path(p_flags, "/sys/class/mtd/mtd", i, "/flags");
		if (read_small(p_flags, fstr, sizeof(fstr)) < 0 ||
		    parse_hex_or_dec(fstr, &flags) < 0) {
			msg("t5-ubiattach: cannot parse MTD flags\n");
			return 3;
		}
		if (strcmp(name, want_name) == 0) {
			ubi_mtd = i;
#if !defined(T5_UBI_RW) && !defined(T5_UBI_PROD)
			if (flags & MTD_WRITEABLE) {
				msg("t5-ubiattach(RO): refused: target MTD partition is writable\n");
				return 4;
			}
#endif
		} else {
			if (flags & MTD_WRITEABLE) {
				msg("t5-ubiattach: refused: non-UBI MTD partition is writable\n");
				return 5;
			}
		}
	}

	if (seen < 8 || ubi_mtd < 0) {
		msg("t5-ubiattach: expected >=8 MTD partitions including ubi0\n");
		return 6;
	}

	log_ecc(ubi_mtd);

#if defined(T5_UBI_RW) || defined(T5_UBI_PROD)
	/* before the already-attached early return below: an attach made by anything else must pass too */
	if (rw_gate() < 0)
		return 10;
#endif

	if (open("/dev/ubi0", O_RDONLY, 0) >= 0)
		return 0;

	ctrl_fd = open("/dev/ubi_ctrl", O_RDWR, 0);
	if (ctrl_fd < 0) {
		msg("t5-ubiattach: open /dev/ubi_ctrl failed\n");
		return 7;
	}

	memset(&req, 0, sizeof(req));
	req.ubi_num = 0;
	req.mtd_num = ubi_mtd;
	/* Brownie SPI-NAND uses 4096-byte page writes (no sub-pages): vid_hdr_offset = 4096 */
	req.vid_hdr_offset = 4096;
	req.max_beb_per1024 = 20;

	if (ioctl(ctrl_fd, UBI_IOCATT, &req) < 0) {
		msg("t5-ubiattach: UBI_IOCATT failed\n");
		close(ctrl_fd);
		return 8;
	}

#if defined(T5_UBI_RW) || defined(T5_UBI_PROD)
	/* the flash safety latch can be set during the attach scan itself: report it, do not go on */
	{
		char v[16];

		if (read_small("/sys/kernel/t5safety/fatal", v, sizeof(v)) < 0 || strcmp(v, "0") != 0) {
			msg("t5-ubiattach: flash safety latch is set (or unreadable) after attach, stopping\n");
			close(ctrl_fd);
			return 11;
		}
	}
#endif

#ifdef T5_UBI_PROD
	{
		int ufd, tfd, ok = 1;
		int32_t dummy_vol = 9999;
		char mtd_dev[32];

		/* Wait briefly for devtmpfs /dev/ubi0* nodes */
		for (int w = 0; w < 50; w++) {
			ufd = open("/dev/ubi0", O_RDONLY, 0);
			if (ufd >= 0) {
				close(ufd);
				break;
			}
			usleep(20000);
		}

		/* 1. Volume-table mutation ioctl must fail with EROFS */
		ufd = open("/dev/ubi0", O_RDONLY, 0);
		if (ufd < 0) {
			msg("t5-ubiattach(PROD): open /dev/ubi0 failed\n");
			ok = 0;
		} else {
			errno = 0;
			if (ioctl(ufd, UBI_IOCRMVOL, &dummy_vol) == 0 || errno != EROFS) {
				msg("t5-ubiattach(PROD): LOCK_VTBL self-test failed on UBI_IOCRMVOL\n");
				ok = 0;
			}
			close(ufd);
		}

		/* 2. Protected volume tee1 must refuse O_WRONLY with EROFS */
		if (ok) {
			int found_tee1 = 0;

			for (int v = 0; v < 32; v++) {
				char vp[64], vname[64], vdev[32];

				fmt_path(vp, "/sys/class/ubi/ubi0_", v, "/name");
				if (read_small(vp, vname, sizeof(vname)) < 0)
					continue;
				if (strcmp(vname, "tee1") == 0) {
					found_tee1 = 1;
					fmt_path(vdev, "/dev/ubi0_", v, "");
					errno = 0;
					tfd = open(vdev, O_WRONLY, 0);
					if (tfd >= 0 || errno != EROFS) {
						if (tfd >= 0)
							close(tfd);
						msg("t5-ubiattach(PROD): allow-list self-test failed on tee1\n");
						ok = 0;
					}
					break;
				}
			}
			if (!found_tee1) {
				msg("t5-ubiattach(PROD): tee1 volume not found for allow-list self-test\n");
				ok = 0;
			}
		}

		/* 3. Raw MTD char write on mtd0 and ubi0's mtdN must fail with EACCES */
		if (ok) {
			errno = 0;
			tfd = open("/dev/mtd0", O_WRONLY, 0);
			if (tfd >= 0 || (errno != EACCES && errno != EROFS)) {
				if (tfd >= 0)
					close(tfd);
				msg("t5-ubiattach(PROD): raw /dev/mtd0 write was not blocked\n");
				ok = 0;
			}
		}
		if (ok) {
			fmt_path(mtd_dev, "/dev/mtd", ubi_mtd, "");
			errno = 0;
			tfd = open(mtd_dev, O_WRONLY, 0);
			if (tfd >= 0 || (errno != EACCES && errno != EROFS)) {
				if (tfd >= 0)
					close(tfd);
				msg("t5-ubiattach(PROD): raw ubi0 /dev/mtdN write was not blocked\n");
				ok = 0;
			}
		}

		if (!ok) {
			int32_t det = 0;

			(void)ioctl(ctrl_fd, UBI_IOCDET, &det);
			close(ctrl_fd);
			return 9;
		}
	}
#endif

	close(ctrl_fd);
	return 0;
}
