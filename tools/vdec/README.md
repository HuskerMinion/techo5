# techo5-vdec

A helper that runs a MediaTek MT8163 unit's **own** vendor H.264/HEVC decoder libraries on TECHO5's Linux 6.18
kernel. The libraries are 32-bit Android (bionic, soft-float) ELF shared objects; the helper is a statically
linked armv7 musl (hard-float) process with a small built-in ELF loader and bionic-ABI shims. The libraries
drive the decoder through `/dev/Vcodec` (kernel patch 0076, `tools/linux/mt8163/kernel/`). Milestone M0 is
this loader plus a one-frame decode; the design is in `NOTES-CRONOS-VDEC-HELPER.md` and
`NOTES-CRONOS-VDEC-USERSPACE.md`.

## The blob rule

The vendor libraries are Amazon/MediaTek property. They are **never** copied into this repository, test
fixtures, images or build outputs. At run time they come only from the unit's own `/store/vendor/lib`
(`--libdir`). Only three are loaded: `libmtk_drvb.so`, `libvcodec_utility.so`, `libvcodecdrv.so`. Every other
`DT_NEEDED` name (libc, libm, libdl, liblog, libion, libm4u, libbwc, libcutils, the encoders, ...) is served
by the helper's shim table or ignored.

## Files

- `elfload.c` - ARM32 loader: PT_LOAD mapping, RELATIVE/GLOB_DAT/JUMP_SLOT/ABS32 relocations, RELRO,
  init arrays, dependency order. An import with no provider gets a trap stub that logs the symbol name and
  aborts when called (never a silent 0).
- `shim.c` - the import table (all 135 external imports of the three libraries) and the wrappers that need
  care: `exp2`/`log` with soft-float `pcs("aapcs")`, 8-byte `gettimeofday`, 4-byte futex mutex/cond/sem,
  bionic `pthread_attr_t`, `__aeabi_memset` argument order, fortify `__*_chk`, `stderr` as a `FILE **`,
  `syscall` (gettid only), `__open_2` (`/dev/Vcodec` is the helper's own descriptor; only the eFuse file
  `/proc/device-tree/chosen/atag,devinfo` is opened for real; every other path is refused), and ION/M4U/BWC
  emulated on `/dev/Vcodec` buffers.
- `main.c` - the command line and the decode loop.
- `stream.c` - pure C, no vendor code: Annex-B access-unit splitter, SPS crop reader, MM21 to NV12 de-tiler, MD5.
- `test_stream.c`, `test_stream.sh` - host unit tests for `stream.c` (AU counts checked against ffprobe).
- `compare-md5.py` - compares `--md5` output with ffmpeg's software decode.
- `mm21topng.py` - de-tiles a dump to PNG on the host.
- `build.sh`, `test_probe.sh`.

## Build

    tools/vdec/build.sh --cross        # x86_64 host: clang in Docker against Alpine's armv7 sysroot
    tools/vdec/build.sh                # an arm32v7 container (native arm or binfmt)

Output: `bin/techo5-vdec-arm` (static, armv7, hard-float, about 70 KB).

## Use

    techo5-vdec --libdir /store/vendor/lib --probe
    techo5-vdec --libdir /store/vendor/lib --decode-file one.h264 --out frame.mm21 [--width W --height H]

`--probe` loads and relocates the libraries, runs their init functions and asks `eVDecDrvQueryCapability`
what the unit can decode. It never opens `/dev/Vcodec`. `--devinfo zero` replaces the eFuse file with 260
zero bytes (host testing only; on a unit the real file decides 1080p and HEVC).

`--decode-file` takes a whole Annex-B stream (H.264, or HEVC when the name contains 265 or with `--codec hevc`).
It splits it into access units (first-slice detection: `first_mb_in_slice == 0` for H.264,
`first_slice_segment_in_pic_flag` for HEVC; SPS/PPS/VPS/SEI/AUD start a new AU after a slice, EOS and suffix SEI
stay with the AU they follow), opens `/dev/Vcodec` (`--dev` to change), runs Create, Init with the parameter sets
before the first slice, SetParam 23/6, then DecodeEx once per AU. Each AU goes in whole, with the parameter sets
in front of its slices (the decoder's slice parser only knows what it saw in DecodeEx). After each AU the helper
takes the displayable frames (`GetParam(2)`) and then hands back the frames the library no longer references
(`GetParam(3)`), which makes them reusable for the output callback. A DecodeEx return of 3 (busy) drains and
retries up to 32 times, then the run fails. A return of 4 (HEVC: leading parameter-set NALs consumed) calls again with the same AU. A crash prints the fault address, pc and lr as library+offset. At the end it flushes (`DecodeEx(NULL)`) and drains again.

- `--md5 FILE` one line per displayed frame, display order: the MD5 of the frame de-tiled from MM21 to NV12,
  cropped to the SPS cropping rectangle (what ffmpeg outputs), Y rows then interleaved UV rows. This is the
  hash column of `ffmpeg -i in -f framemd5 -pix_fmt nv12 -`. De-tiling and hashing run in the helper and are
  not counted in the timing.
- `--out frame.mm21 [--dump N]` writes display frame N (default 0) in MM21 as before, plus `frame.mm21.txt`
  (geometry, every return value, the summary). `--out` is optional when `--md5` is given.
- `--frames N` output pool size (default 20, at most 36, default also capped at 200 MiB; the library's own
  frame registry has 37 slots).
- `--slices-only` feeds only the first picture's slices, no parameter sets (old behavior, decodes nothing).
- `--keep-going` host tracing only: carry on after a failed AU.
- `VD_FAKEDEV=1` (host tracing under qemu-arm only) fakes every `/dev/Vcodec` call. `-v` logs every AU, `-vv` the ioctls and callback.

Summary line at the end: `frames_decoded=N frames_displayed=N ms_per_frame=X leaked=N`. ms per frame is DecodeEx
wall time (including the flush) divided by frames, without the md5. The exit code is 0 only if every AU was
decoded, every decoded frame was displayed and `leaked=0` (every pool frame back from the library).

Compare with software decode on the host:

    python3 tools/vdec/compare-md5.py in.h264 device.md5

On the host: `python3 tools/vdec/mm21topng.py frame.mm21 frame.png` (uses the `.txt`; `--gray` for luma only).

## Test

    tools/vdec/test_stream.sh     # host: splitter, SPS, de-tiler, MD5 (no blobs needed)
    tools/vdec/test_probe.sh

Runs `techo5-vdec --selftest` under `qemu-arm` (time32, soft-float exp2/log called from assembly with the
double in r0:r1, `__aeabi_memset`, mutex/cond/sem with two threads, bionic attr), then, only when the private
libraries exist in the folder `VENDOR_LIBDIR` names (copied from the unit's own vendor partition), a probe that must load all three libraries
with zero trap stubs and report chip 19 and the H.264/HEVC capabilities. Without the libraries it skips that
part, so CI and clean checkouts never need them.

## On a unit

Needs: the 6.18 kernel with patches 0075/0076 (module loaded so `/dev/Vcodec` exists, root-only), the unit's
`/store/vendor/lib`, the binary, and an Annex-B file. One frame (M0 regression; this decodes bit-exact):

    ffmpeg -f lavfi -i testsrc=size=1280x720:rate=1 -frames:v 1 -c:v libx264 -profile:v main -level 4.0 \
        -bf 0 -refs 1 -pix_fmt yuv420p -f h264 one.h264
    techo5-vdec --libdir /store/vendor/lib --decode-file one.h264 --out frame.mm21 --md5 one.md5

Streams: `techo5-vdec --libdir /store/vendor/lib --decode-file in.h264 --md5 dev.md5`, copy `dev.md5` back and run
`compare-md5.py`. M1 (stream decoding, frame release, HEVC) is not yet confirmed on hardware; see
`NOTES-CRONOS-VDEC-HELPER.md` for the milestones.

## Server mode (M3)

`techo5-vdec --libdir DIR --server [--seccomp-trap | --no-seccomp]` serves `PROTOCOL.md` on fd 3 with `/dev/Vcodec` on
fd 4 and the devinfo memfd on fd 5. Libraries load and the capability query runs first, then the seccomp filter goes
on (`--seccomp-trap` reports the number of a refused syscall instead of killing; `--no-seccomp` is for qemu-user, which
cannot install a filter). `vdec-client` (`bin/vdec-client-arm`) starts it and decodes a file through it:

    vdec-client --helper /usr/local/bin/techo5-vdec --libdir /store/vendor/vdec in.h264 --md5 dev.md5 [--half] [--seccomp]
    python3 tools/vdec/compare-md5.py in.h264 dev.md5 [--half]

`test_server.py` checks the protocol and error paths on the host under qemu-arm with `VD_FAKEDEV=1`.
