# techo5-vdec server protocol (M3)

`techo5-vdec --server` serves one stream at a time to echod over an inherited `AF_UNIX`
`SOCK_SEQPACKET` socket. The layout follows techo5-gpu's (tools/gpu/techo5-gpu.c `struct req`/`struct rep`):
little-endian, one request message, one reply message, file descriptors passed with `SCM_RIGHTS` on the
request. Requests are handled strictly in order; there is never more than one outstanding request.

## Inherited file descriptors

| fd | what |
|---|---|
| 2 | stderr (log lines prefixed `techo5-vdec:`) |
| 3 | the SEQPACKET socket |
| 4 | `/dev/Vcodec`, opened `O_RDWR` by echod (the helper opens no device itself in server mode) |
| 5 | a sealed read-only memfd holding `/proc/device-tree/chosen/atag,devinfo` (the eFuse words the vendor library reads) |

## Messages

    struct req { uint32_t op; uint32_t a[7]; };                          // 32 bytes
    struct rep { int32_t status; uint32_t a[7]; char text[96]; };        // 128 bytes; status 0 or -errno

`text` is a NUL-terminated message for the log (errors, the library's last ERROR line).

| op | name | request a[] and fds | reply a[] |
|---|---|---|---|
| 1 | HELLO | a[0] protocol version (1) | a[0] version, a[1] chip id (19 on MT8163), a[2] codec mask (bit0 H.264, bit1 HEVC), a[3] max width, a[4] max height |
| 2 | OPEN | a[0] codec (1 H.264, 2 HEVC), a[1] config bytes at the start of the input memfd (SPS/PPS/VPS Annex-B), a[2] DPB frames (0 = default 20); fd: the input memfd (>= 2 MiB, echod writes AUs there) | a[0] picture w, a[1] picture h (SPS crop), a[2] buffer w, a[3] buffer h (aligned, library's), a[4] crop x, a[5] crop y |
| 3 | ATTACH | a[0] flags (bit0 halve 2:1), a[1] slot count K (1..16), a[2] bytes per slot; fds: K output memfds (one message; K <= 16) | a[0] output w, a[1] output h (NV12, after crop and halving) |
| 4 | DECODE | a[0] AU bytes at offset 0 of the input memfd, a[1..2] PTS in microseconds (lo, hi; int64), a[3] output slot to fill if a frame is ready (0..K-1) or 0xffffffff for none | a[0] 1 if the slot now holds a frame, a[1..2] that frame's PTS (lo, hi), a[3] frames still ready inside the helper |
| 5 | DRAIN | a[0] output slot (0..K-1), a[1] 1 = end of stream (flush the decoder first) | as DECODE; a[0] 0 when nothing is left |
| 6 | CLOSE | none | none |

Statuses: `-ESTALE` from DECODE = the stream changed resolution/SPS (echod CLOSEs and re-OPENs or falls back);
`-EINVAL` bad arguments; `-EIO` the decoder failed; `-ENOSPC` input larger than the memfd; anything else = fatal for
the stream. The helper exits only on socket EOF or a fatal internal error.

PTS: the helper keeps a min-heap of the PTS of AUs it was given (32 entries) and labels each displayed frame with
the smallest one (display order = PTS order). Output frames are linear NV12 (Y rows, then interleaved CbCr rows),
exactly `out_w * out_h * 3 / 2` bytes at offset 0 of the slot.
