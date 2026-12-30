/*
 * techo5-h264 — the camera stream's H.264 encoder (echod/internal/lib/h264enc): pictures in on stdin,
 * H.264 access units out on stdout, for as long as the stream runs. Built on Cisco's openh264
 * (tools/h264/build.sh), in its own process so the daemon stays pure Go and a fault in the encoder ends
 * only the helper.
 *
 *   techo5-h264 <fps> <kbit/s> <keyframe interval in frames> [<preprocessing>]
 *
 * preprocessing is a sum of 1 (denoise), 2 (background detection), 4 (adaptive quantization) and 8 (scene
 * change detection); 6 when not given. Denoising costs more than the encode itself: about 120 ms a
 * noisy 800x600 picture on the Show 5's A53 cores with it, 50 without, 28 for a still room.
 *
 * Each picture in is a 12-byte header and the picture:
 *
 *   "T5V1", u8 format (1 RGBA, 2 I420), u8 flags (bit 0: make this a keyframe), u16 width, u16 height,
 *   u16 zero, all little-endian; then width*height*4 bytes of RGBA, or the I420 planes (Y, then U and V
 *   at half size each way).
 *
 * The width and height are even, from 16 to 2048. A picture of another size than the last starts the
 * encoder again at the new one (with a keyframe). For each picture in, one record out:
 *
 *   "T5H1", u32 length, u8 flags (bit 0: a keyframe, with its SPS and PPS ahead of it), 3 bytes zero; then
 *   length bytes of Annex B (start codes and NAL units). A length of 0 is a picture the encoder
 *   skipped, which with frame skipping off it should not do.
 *
 * Baseline profile, one slice, CAVLC, constant SPS/PPS ids, so a stream any recorder decodes and whose
 * parameter sets are the same each time it starts. Exit status: 0 at the end of its input, 1 for
 * input it does not take, 3 when the encoder fails.
 */
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include <wels/codec_api.h>

#define MAX_SIDE 2048

static int read_full(int fd, void *buf, size_t n) {
	uint8_t *p = buf;
	while (n > 0) {
		ssize_t r = read(fd, p, n);
		if (r == 0)
			return 0;
		if (r < 0) {
			if (errno == EINTR)
				continue;
			return -1;
		}
		p += r;
		n -= (size_t)r;
	}
	return 1;
}

static int write_full(int fd, const void *buf, size_t n) {
	const uint8_t *p = buf;
	while (n > 0) {
		ssize_t w = write(fd, p, n);
		if (w < 0) {
			if (errno == EINTR)
				continue;
			return -1;
		}
		p += w;
		n -= (size_t)w;
	}
	return 0;
}

static uint16_t le16(const uint8_t *b) { return (uint16_t)(b[0] | b[1] << 8); }

static void put32(uint8_t *b, uint32_t v) {
	b[0] = (uint8_t)v;
	b[1] = (uint8_t)(v >> 8);
	b[2] = (uint8_t)(v >> 16);
	b[3] = (uint8_t)(v >> 24);
}

/* rgba_to_i420 converts with BT.601's limited-range matrix, which is what a decoder assumes of a stream
 * that says nothing about its colour (no VUI). Chroma is the average of each 2x2 block. */
static void rgba_to_i420(const uint8_t *rgba, int w, int h, uint8_t *y, uint8_t *u, uint8_t *v) {
	for (int j = 0; j < h; j++) {
		const uint8_t *s = rgba + (size_t)j * w * 4;
		uint8_t *d = y + (size_t)j * w;
		for (int i = 0; i < w; i++, s += 4)
			d[i] = (uint8_t)((66 * s[0] + 129 * s[1] + 25 * s[2] + 128) >> 8) + 16;
	}
	int cw = w / 2;
	for (int j = 0; j < h / 2; j++) {
		const uint8_t *a = rgba + (size_t)(2 * j) * w * 4, *b = a + (size_t)w * 4;
		for (int i = 0; i < cw; i++, a += 8, b += 8) {
			int r = a[0] + a[4] + b[0] + b[4], g = a[1] + a[5] + b[1] + b[5], bl = a[2] + a[6] + b[2] + b[6];
			/* r, g and b are four times the average: the shifts below take that out. */
			u[(size_t)j * cw + i] = (uint8_t)(((-38 * r - 74 * g + 112 * bl + 512) >> 10) + 128);
			v[(size_t)j * cw + i] = (uint8_t)(((112 * r - 94 * g - 18 * bl + 512) >> 10) + 128);
		}
	}
}

static ISVCEncoder *open_encoder(int w, int h, float fps, int bps, int gop, int pre) {
	ISVCEncoder *enc = NULL;
	if (WelsCreateSVCEncoder(&enc) != 0 || enc == NULL)
		return NULL;
	SEncParamExt p;
	(*enc)->GetDefaultParams(enc, &p);
	p.iUsageType = CAMERA_VIDEO_REAL_TIME;
	p.iPicWidth = w;
	p.iPicHeight = h;
	p.fMaxFrameRate = fps;
	p.iTargetBitrate = bps;
	p.iMaxBitrate = bps + bps / 2;
	p.iRCMode = RC_BITRATE_MODE;
	/* A recorder plays every picture it is sent: one the rate control skips is a stutter. Over budget,
	 * the encoder raises the quantizer instead, and iMaxBitrate bounds what it spends. */
	p.bEnableFrameSkip = false;
	p.uiIntraPeriod = (unsigned)gop;
	p.iTemporalLayerNum = 1;
	p.iSpatialLayerNum = 1;
	p.iNumRefFrame = 1;
	p.eSpsPpsIdStrategy = CONSTANT_ID;
	p.bPrefixNalAddingCtrl = false;
	p.iEntropyCodingModeFlag = 0;
	p.iComplexityMode = LOW_COMPLEXITY;
	p.iMultipleThreadIdc = 1;
	/* Adaptive quantization spends the bits on what moves, background detection saves them on what does
	 * not; denoising would spend them on the picture rather than a dim room's grain, but costs too much
	 * time on these cores to be on by default. */
	p.bEnableDenoise = (pre & 1) != 0;
	p.bEnableBackgroundDetection = (pre & 2) != 0;
	p.bEnableAdaptiveQuant = (pre & 4) != 0;
	p.bEnableSceneChangeDetect = (pre & 8) != 0;
	p.bEnableFrameCroppingFlag = true;
	p.iMinQp = 12;
	p.iMaxQp = 42;
	SSpatialLayerConfig *l = &p.sSpatialLayers[0];
	l->iVideoWidth = w;
	l->iVideoHeight = h;
	l->fFrameRate = fps;
	l->iSpatialBitrate = bps;
	l->iMaxSpatialBitrate = bps + bps / 2;
	l->uiProfileIdc = PRO_BASELINE;
	l->uiLevelIdc = LEVEL_UNKNOWN;
	l->sSliceArgument.uiSliceMode = SM_SINGLE_SLICE;
	if ((*enc)->InitializeExt(enc, &p) != cmResultSuccess) {
		WelsDestroySVCEncoder(enc);
		return NULL;
	}
	int fmt = videoFormatI420;
	(*enc)->SetOption(enc, ENCODER_OPTION_DATAFORMAT, &fmt);
	int trace = WELS_LOG_QUIET;
	(*enc)->SetOption(enc, ENCODER_OPTION_TRACE_LEVEL, &trace);
	return enc;
}

int main(int argc, char **argv) {
	if (argc != 4 && argc != 5) {
		fprintf(stderr, "usage: techo5-h264 <fps> <kbit/s> <keyframe interval> [<preprocessing>]\n");
		return 1;
	}
	int fps = atoi(argv[1]), kbps = atoi(argv[2]), gop = atoi(argv[3]), pre = argc == 5 ? atoi(argv[4]) : 6;
	if (fps < 1 || fps > 60 || kbps < 64 || kbps > 20000 || gop < 1 || gop > 600) {
		fprintf(stderr, "techo5-h264: fps 1-60, 64-20000 kbit/s, keyframes every 1-600 frames\n");
		return 1;
	}
	ISVCEncoder *enc = NULL;
	int cw = 0, ch = 0;
	uint8_t *in = NULL, *yuv = NULL;
	uint8_t *out = NULL;
	size_t outcap = 0;
	int64_t n = 0;
	for (;;) {
		uint8_t hdr[12];
		int r = read_full(0, hdr, sizeof hdr);
		if (r == 0)
			break;
		if (r < 0 || memcmp(hdr, "T5V1", 4) != 0) {
			fprintf(stderr, "techo5-h264: not a picture header\n");
			return 1;
		}
		int format = hdr[4], flags = hdr[5], w = le16(hdr + 6), h = le16(hdr + 8);
		if ((format != 1 && format != 2) || w < 16 || h < 16 || w > MAX_SIDE || h > MAX_SIDE || (w | h) & 1) {
			fprintf(stderr, "techo5-h264: a %dx%d picture of format %d\n", w, h, format);
			return 1;
		}
		size_t planes = (size_t)w * h * 3 / 2, size = format == 1 ? (size_t)w * h * 4 : planes;
		if (w != cw || h != ch) {
			if (enc != NULL) {
				(*enc)->Uninitialize(enc);
				WelsDestroySVCEncoder(enc);
			}
			free(in);
			free(yuv);
			in = malloc((size_t)w * h * 4);
			yuv = malloc(planes);
			if (in == NULL || yuv == NULL) {
				fprintf(stderr, "techo5-h264: out of memory\n");
				return 3;
			}
			enc = open_encoder(w, h, (float)fps, kbps * 1000, gop, pre & 15);
			if (enc == NULL) {
				fprintf(stderr, "techo5-h264: the encoder did not start at %dx%d\n", w, h);
				return 3;
			}
			cw = w;
			ch = h;
			flags |= 1;
		}
		if (read_full(0, in, size) != 1) {
			fprintf(stderr, "techo5-h264: a picture cut short\n");
			return 1;
		}
		const uint8_t *src = in;
		if (format == 1) {
			rgba_to_i420(in, w, h, yuv, yuv + (size_t)w * h, yuv + (size_t)w * h * 5 / 4);
			src = yuv;
		}
		if (flags & 1)
			(*enc)->ForceIntraFrame(enc, true);

		SSourcePicture pic;
		memset(&pic, 0, sizeof pic);
		pic.iColorFormat = videoFormatI420;
		pic.iPicWidth = w;
		pic.iPicHeight = h;
		pic.iStride[0] = w;
		pic.iStride[1] = pic.iStride[2] = w / 2;
		pic.pData[0] = (unsigned char *)src;
		pic.pData[1] = (unsigned char *)src + (size_t)w * h;
		pic.pData[2] = (unsigned char *)src + (size_t)w * h * 5 / 4;
		pic.uiTimeStamp = (long long)(n++ * 1000 / fps);

		SFrameBSInfo info;
		memset(&info, 0, sizeof info);
		if ((*enc)->EncodeFrame(enc, &pic, &info) != cmResultSuccess) {
			fprintf(stderr, "techo5-h264: a picture the encoder failed\n");
			return 3;
		}
		size_t total = 0;
		if (info.eFrameType != videoFrameTypeSkip && info.eFrameType != videoFrameTypeInvalid) {
			for (int i = 0; i < info.iLayerNum; i++) {
				SLayerBSInfo *li = &info.sLayerInfo[i];
				for (int k = 0; k < li->iNalCount; k++)
					total += (size_t)li->pNalLengthInByte[k];
			}
		}
		if (total > outcap) {
			free(out);
			outcap = total;
			out = malloc(outcap);
			if (out == NULL) {
				fprintf(stderr, "techo5-h264: out of memory\n");
				return 3;
			}
		}
		size_t at = 0;
		if (total > 0) {
			for (int i = 0; i < info.iLayerNum; i++) {
				SLayerBSInfo *li = &info.sLayerInfo[i];
				size_t len = 0;
				for (int k = 0; k < li->iNalCount; k++)
					len += (size_t)li->pNalLengthInByte[k];
				memcpy(out + at, li->pBsBuf, len);
				at += len;
			}
		}
		uint8_t rec[12] = {'T', '5', 'H', '1'};
		put32(rec + 4, (uint32_t)total);
		rec[8] = info.eFrameType == videoFrameTypeIDR ? 1 : 0;
		if (write_full(1, rec, sizeof rec) != 0 || (total > 0 && write_full(1, out, total) != 0))
			return 0; /* the daemon stopped reading: the stream is over */
	}
	if (enc != NULL) {
		(*enc)->Uninitialize(enc);
		WelsDestroySVCEncoder(enc);
	}
	return 0;
}
