// SPDX-License-Identifier: MIT
// fblogo: put the boot logo (mklogo.py's file) on /dev/fb0 and keep the panel on.
//
//   fblogo FILE [SECONDS]
//
// The Smart Display 8's panel goes dark when the last process closes /dev/fb0, so after painting
// page 0 and panning to it this forks: the child holds the node for SECONDS (default 90), by when
// the daemon has opened it, and the parent returns at once so /init goes on.
#include <fcntl.h>
#include <linux/fb.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <unistd.h>

static uint16_t u16(const uint8_t *p) { return p[0] | p[1] << 8; }

static uint32_t pack(const struct fb_var_screeninfo *v, unsigned r, unsigned g, unsigned b)
{
	return (r >> (8 - v->red.length)) << v->red.offset | (g >> (8 - v->green.length)) << v->green.offset |
	       (b >> (8 - v->blue.length)) << v->blue.offset |
	       (v->transp.length ? (0xFFu >> (8 - v->transp.length)) << v->transp.offset : 0);
}

int main(int argc, char **argv)
{
	if (argc < 2) {
		fprintf(stderr, "usage: fblogo FILE [SECONDS]\n");
		return 2;
	}
	int hold = argc > 2 ? atoi(argv[2]) : 90;
	FILE *f = fopen(argv[1], "rb");
	uint8_t h[24];
	if (!f || fread(h, 1, sizeof h, f) != sizeof h || memcmp(h, "T5LOGO1", 8)) {
		fprintf(stderr, "fblogo: %s: not a logo\n", argv[1]);
		return 1;
	}
	unsigned pw = u16(h + 8), ph = u16(h + 10), x0 = u16(h + 16), y0 = u16(h + 18), w = u16(h + 20), hh = u16(h + 22);
	size_t n = (size_t)w * hh * 3;
	uint8_t *px = malloc(n);
	if (!px || fread(px, 1, n, f) != n) {
		fprintf(stderr, "fblogo: %s: short\n", argv[1]);
		return 1;
	}
	fclose(f);

	int fd = open("/dev/fb0", O_RDWR | O_CLOEXEC);
	struct fb_var_screeninfo v;
	struct fb_fix_screeninfo fx;
	if (fd < 0 || ioctl(fd, FBIOGET_VSCREENINFO, &v) || ioctl(fd, FBIOGET_FSCREENINFO, &fx)) {
		perror("fblogo: /dev/fb0");
		return 1;
	}
	if (v.bits_per_pixel != 32 || v.xres != pw || v.yres != ph || x0 + w > pw || y0 + hh > ph) {
		fprintf(stderr, "fblogo: the panel is %ux%u %u bpp, the logo is for %ux%u\n", v.xres, v.yres,
			v.bits_per_pixel, pw, ph);
		return 1;
	}
	size_t len = (size_t)fx.line_length * v.yres;
	uint8_t *fb = mmap(NULL, len, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (fb == MAP_FAILED) {
		perror("fblogo: mmap");
		return 1;
	}
	uint32_t bg = pack(&v, h[12], h[13], h[14]);
	uint32_t *row = malloc(fx.line_length);
	for (unsigned y = 0; y < v.yres; y++) {
		for (unsigned x = 0; x < v.xres; x++)
			row[x] = bg;
		if (y >= y0 && y < y0 + hh)
			for (unsigned x = 0; x < w; x++) {
				const uint8_t *p = px + ((size_t)(y - y0) * w + x) * 3;
				row[x0 + x] = pack(&v, p[0], p[1], p[2]);
			}
		memcpy(fb + (size_t)y * fx.line_length, row, v.xres * 4);
	}
	v.xoffset = v.yoffset = 0;
	ioctl(fd, FBIOPAN_DISPLAY, &v);
	ioctl(fd, FBIOBLANK, FB_BLANK_UNBLANK);

	pid_t pid = fork();
	if (pid != 0)
		return pid < 0;
	setsid();
	for (int i = 0; i < 3; i++)
		close(i);
	sleep(hold);
	return 0;
}
