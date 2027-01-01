/* nv12half: reads raw NV12 frames (W x H) on stdin, prints the MD5 of each frame halved the way techo5-vdec does
 * (2x2 box, (a + b + c + d + 2) >> 2, Cb and Cr each over their own 2x2, size = half rounded down to even).
 * Host helper for compare-md5.py --half; built on the fly. */
#include <stdio.h>
#include <stdlib.h>
#include "stream.h"

int main(int argc, char **argv)
{
	if (argc != 3)
		return 1;
	unsigned w = atoi(argv[1]), h = atoi(argv[2]), ow, oh;
	mm21_half_size(w, h, &ow, &oh);
	size_t fsz = (size_t)w * h * 3 / 2;
	unsigned char *in = malloc(fsz), *out = malloc((size_t)ow * oh * 3 / 2);
	while (fread(in, 1, fsz, stdin) == fsz) {
		for (unsigned j = 0; j < oh; j++)
			for (unsigned i = 0; i < ow; i++) {
				const unsigned char *p = in + (size_t)2 * j * w + 2 * i;
				out[(size_t)j * ow + i] = (p[0] + p[1] + p[w] + p[w + 1] + 2) >> 2;
			}
		for (unsigned j = 0; j < oh / 2; j++)
			for (unsigned i = 0; i < ow / 2; i++)
				for (int c = 0; c < 2; c++) {
					const unsigned char *p = in + (size_t)w * h + (size_t)2 * j * w + 4 * i + c;
					out[(size_t)ow * oh + (size_t)j * ow + 2 * i + c] = (p[0] + p[2] + p[w] + p[w + 2] + 2) >> 2;
				}
		struct md5 m;
		char hex[33];
		md5_init(&m);
		md5_update(&m, out, (size_t)ow * oh * 3 / 2);
		md5_hex(&m, hex);
		puts(hex);
	}
	return 0;
}
