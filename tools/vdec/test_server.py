#!/usr/bin/env python3
"""Host test of `techo5-vdec --server` (PROTOCOL.md) under qemu-arm with VD_FAKEDEV=1: nothing reaches hardware and
nothing is decoded, so this checks the protocol, argument and state errors, fd passing, slot mapping and teardown.
The vendor libraries are used from --libdir (never copied anywhere); without them the test skips.

  tools/vdec/test_server.py [--bin bin/techo5-vdec-arm] [--libdir <vendor libs>] [--stream x.h264]
"""
import argparse, fcntl, os, socket, struct, subprocess, sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))
REQ = struct.Struct("<I7I")
REP = struct.Struct("<i7I96s")
HELLO, OPEN, ATTACH, DECODE, DRAIN, CLOSE = range(1, 7)
NONE = 0xFFFFFFFF
SECCOMP = False
E = {k: getattr(__import__("errno"), k) for k in ("EINVAL", "ENOSPC", "EBUSY", "ESTALE", "EPROTO")}


def memfd(size, data=b"", seal=True):
    fd = os.memfd_create("t5", os.MFD_ALLOW_SEALING)
    os.ftruncate(fd, size)
    if seal:
        fcntl.fcntl(fd, fcntl.F_ADD_SEALS, fcntl.F_SEAL_SHRINK)
    if data:
        os.pwrite(fd, data, 0)
    return fd


class Server:
    def __init__(self, binary, libdir, devinfo, extra=()):
        self.sock, child = socket.socketpair(socket.AF_UNIX, socket.SOCK_SEQPACKET)
        vc = os.open("/dev/zero", os.O_RDWR)
        di = memfd(260, devinfo, seal=False)
        env = dict(os.environ, VD_FAKEDEV="1")
        cmd = ["qemu-arm", binary, "--libdir", libdir, "--server", "--no-limits"] + ([] if SECCOMP else ["--no-seccomp"]) + list(extra)

        def pre():
            # the child's fds 3, 4, 5 are exactly the socket, /dev/Vcodec and the devinfo memfd
            for dst, src in ((10, child.fileno()), (11, vc), (12, di)):
                os.dup2(src, dst)
            for dst, src in ((3, 10), (4, 11), (5, 12)):
                os.dup2(src, dst)
            for fd in (10, 11, 12):
                os.close(fd)

        self.p = subprocess.Popen(cmd, env=env, preexec_fn=pre, close_fds=False, stderr=subprocess.PIPE)
        child.close()
        os.close(vc)
        os.close(di)

    def call(self, op, a=(), fds=(), raw=None):
        a = list(a) + [0] * (7 - len(a))
        msg = raw if raw is not None else REQ.pack(op, *a)
        socket.send_fds(self.sock, [msg], list(fds))
        data = self.sock.recv(256)
        if len(data) != REP.size:
            raise AssertionError("reply of %d bytes" % len(data))
        st, *rest = REP.unpack(data)
        return st, rest[:7], rest[7].split(b"\0")[0].decode()

    def finish(self):
        self.sock.close()
        try:
            rc = self.p.wait(timeout=30)
        except subprocess.TimeoutExpired:
            self.p.kill()
            raise AssertionError("server did not exit on EOF")
        err = self.p.stderr.read().decode(errors="replace")
        return rc, err


def split_annexb(d):
    """first-slice detection for H.264: returns (config bytes, [AU bytes])"""
    nals = []
    i = 0
    while True:
        i = d.find(b"\0\0\1", i)
        if i < 0:
            break
        nals.append(i)
        i += 3
    starts = [(n - 1 if n and d[n - 1] == 0 else n, d[n + 3] & 0x1F, d[n + 4] if n + 4 < len(d) else 0) for n in nals]
    aus, cur_start, have_vcl = [], None, False
    first_vcl = None
    for s, t, nxt in starts:
        vcl = 1 <= t <= 5
        if cur_start is None:
            cur_start = s
        elif have_vcl and ((vcl and nxt & 0x80) or t in (6, 7, 8, 9)):
            aus.append((cur_start, s))
            cur_start, have_vcl = s, False
        if vcl:
            have_vcl = True
            if first_vcl is None:
                first_vcl = s
    aus.append((cur_start, len(d)))
    return d[:first_vcl], [d[a:b] for a, b in aus]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--bin", default=os.path.join(ROOT, "bin/techo5-vdec-arm"))
    ap.add_argument("--libdir", default=os.environ.get("VENDOR_LIBDIR", ""))
    ap.add_argument("--stream", default=os.environ.get("VDEC_STREAM", ""))
    ap.add_argument("--seccomp", action="store_true", help="install the filter (needs a real kernel: qemu-user cannot)")
    a = ap.parse_args()
    global SECCOMP
    SECCOMP = a.seccomp
    if subprocess.call(["which", "qemu-arm"], stdout=subprocess.DEVNULL):
        print("SKIP: no qemu-arm"); return 0
    if not a.libdir or not a.stream:
        print("SKIP: no vendor libraries or test stream (--libdir/--stream, or VENDOR_LIBDIR/VDEC_STREAM)"); return 0
    if not os.path.exists(os.path.join(a.libdir, "libvcodecdrv.so")):
        print("SKIP: no vendor libraries in", a.libdir); return 0
    devinfo = bytes(260)
    if os.path.exists(os.path.join(a.libdir, "devinfo-desk.bin")):
        devinfo = open(os.path.join(a.libdir, "devinfo-desk.bin"), "rb").read()
    cfg, aus = split_annexb(open(a.stream, "rb").read())
    fails = []

    def check(name, cond, info=""):
        print(("ok   " if cond else "FAIL ") + name + ((" - " + str(info)) if info and not cond else ""))
        if not cond:
            fails.append(name)

    s = Server(a.bin, a.libdir, devinfo)
    st, r, t = s.call(HELLO, [1])
    check("HELLO ok", st == 0 and r[0] == 1 and r[1] == 19 and r[2] & 1 and r[3] >= 1920, (st, r, t))
    print("     chip %d codecs 0x%x max %dx%d" % (r[1], r[2], r[3], r[4]))
    check("HELLO bad version", s.call(HELLO, [7])[0] == -E["EPROTO"])
    check("unknown op", s.call(99)[0] == -E["EINVAL"])
    check("short request", s.call(0, raw=b"\1\0\0\0")[0] == -E["EINVAL"])
    check("DECODE before OPEN", s.call(DECODE, [10, 0, 0, NONE])[0] == -E["EINVAL"])
    check("ATTACH before OPEN", s.call(ATTACH, [0, 1, 4096], [memfd(4096)])[0] == -E["EINVAL"])
    check("CLOSE without OPEN is a no-op", s.call(CLOSE)[0] == 0)
    inp = memfd(2 << 20, cfg)
    check("OPEN without fd", s.call(OPEN, [1, len(cfg), 0])[0] == -E["EINVAL"])
    check("OPEN unsealed memfd", s.call(OPEN, [1, len(cfg), 0], [memfd(2 << 20, cfg, seal=False)])[0] == -E["EINVAL"])
    check("OPEN small memfd", s.call(OPEN, [1, len(cfg), 0], [memfd(4096)])[0] == -E["EINVAL"])
    check("OPEN bad codec", s.call(OPEN, [9, len(cfg), 0], [memfd(2 << 20)])[0] == -E["EINVAL"])
    check("OPEN garbage config", s.call(OPEN, [1, 64, 0], [memfd(2 << 20, b"\xff" * 64)])[0] == -E["EINVAL"])
    st, r, t = s.call(OPEN, [1, len(cfg), 0], [inp])
    check("OPEN", st == 0 and r[0] == 1920 and r[1] == 1080, (st, r, t))
    print("     picture %dx%d buffer %dx%d crop %d,%d" % tuple(r[:6]))
    check("OPEN twice", s.call(OPEN, [1, len(cfg), 0], [memfd(2 << 20, cfg)])[0] == -E["EBUSY"])
    check("DECODE before ATTACH", s.call(DECODE, [10, 0, 0, NONE])[0] == -E["EINVAL"])
    check("ATTACH fd count", s.call(ATTACH, [0, 2, 1 << 22], [memfd(1 << 22)])[0] == -E["EINVAL"])
    check("ATTACH too small", s.call(ATTACH, [0, 1, 4096], [memfd(4096)])[0] == -E["EINVAL"])
    check("ATTACH memfd smaller than said", s.call(ATTACH, [0, 1, 1 << 22], [memfd(4096)])[0] == -E["EINVAL"])
    check("ATTACH unsealed slot", s.call(ATTACH, [0, 1, 1 << 22], [memfd(1 << 22, seal=False)])[0] == -E["EINVAL"])
    check("ATTACH bad flags", s.call(ATTACH, [2, 1, 1 << 22], [memfd(1 << 22)])[0] == -E["EINVAL"])
    check("ATTACH 17 slots", s.call(ATTACH, [0, 17, 1 << 22], [memfd(1 << 22) for _ in range(16)])[0] == -E["EINVAL"])
    slots = [memfd(1 << 22) for _ in range(4)]
    st, r, t = s.call(ATTACH, [1, 4, 1 << 22], slots)
    check("ATTACH half", st == 0 and (r[0], r[1]) == (960, 540), (st, r, t))
    st, r, t = s.call(ATTACH, [0, 4, 1 << 22], [os.dup(f) for f in slots])
    check("ATTACH full (re-attach)", st == 0 and (r[0], r[1]) == (1920, 1080), (st, r, t))
    check("DECODE zero length", s.call(DECODE, [0, 0, 0, NONE])[0] == -E["EINVAL"])
    check("DECODE slot out of range", s.call(DECODE, [10, 0, 0, 4])[0] == -E["EINVAL"])
    check("DECODE oversize AU", s.call(DECODE, [(2 << 20) + 1, 0, 0, NONE])[0] == -E["ENOSPC"])
    check("DRAIN slot out of range", s.call(DRAIN, [9, 0])[0] == -E["EINVAL"])
    # a real AU: the library under VD_FAKEDEV makes no picture, so only the protocol answer is checked
    os.pwrite(inp, aus[0], 0)
    st, r, t = s.call(DECODE, [len(aus[0]), 1000, 0, 0])
    print("     DECODE fake device: status %d frame %d ready %d text %r (no pixels in fake mode)" % (st, r[0], r[3], t))
    check("DECODE answers", st in (0, -5), (st, t))
    st, r, t = s.call(CLOSE)
    check("CLOSE", st == 0, (st, t))
    print("     close:", t)
    check("CLOSE again", s.call(CLOSE)[0] == 0)
    st, r, t = s.call(OPEN, [1, len(cfg), 0], [memfd(2 << 20, cfg)])
    check("OPEN after CLOSE", st == 0, (st, t))
    rc, err = s.finish()  # EOF with a stream open: the helper cleans up and exits 0
    check("EOF with an open stream exits 0", rc == 0, (rc, err[-300:]))
    check("no crash text", "SIGSEGV" not in err and "SIGBUS" not in err, err[-300:])

    s = Server(a.bin, a.libdir, devinfo)
    rc, err = s.finish()
    check("immediate EOF exits 0", rc == 0, (rc, err[-300:]))

    print("PASS" if not fails else "FAIL: " + ", ".join(fails))
    return 1 if fails else 0


if __name__ == "__main__":
    sys.exit(main())
