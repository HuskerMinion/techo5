#!/usr/bin/env python3
"""Compare techo5-vdec --md5 output with ffmpeg's software decode of the same stream, frame by frame.

  compare-md5.py in.h264 device.md5 [--codec h264|hevc] [--half]

Runs `ffmpeg -i in -f framemd5 -pix_fmt nv12 -` (hash column = MD5 of the packed NV12 frame, cropped to the
picture size, Y rows then interleaved UV rows) and diffs it with the helper's one-hash-per-line file.
With --half the reference is first halved 2:1 the way the helper's half de-tile does (see half_hashes).
Prints the first mismatching frame (display index) and a count; exit 0 only if every frame matches and both
sides have the same number of frames.
"""
import argparse
import os
import subprocess
import sys
import tempfile


def ffmpeg_hashes(path, codec):
    cmd = ["ffmpeg", "-v", "error", "-nostdin"]
    if codec:
        cmd += ["-f", {"h264": "h264", "hevc": "hevc"}[codec]]
    cmd += ["-i", path, "-an", "-pix_fmt", "nv12", "-fps_mode", "passthrough", "-f", "framemd5", "-"]
    p = subprocess.run(cmd, capture_output=True, text=True)
    if p.returncode:
        sys.exit("ffmpeg failed: " + p.stderr.strip())
    out = []
    for line in p.stdout.splitlines():
        if line and not line.startswith("#"):
            out.append(line.rsplit(",", 1)[1].strip())
    return out


def half_hashes(path, codec):
    """Reference for the helper's --half output: ffmpeg's NV12 frames, 2x2 box averaged with the same rounding
    ((a + b + c + d + 2) >> 2, chroma over its own samples, size halved and rounded down to even) by nv12half.c."""
    here = os.path.dirname(os.path.abspath(__file__))
    tool = os.path.join(tempfile.mkdtemp(prefix="nv12half"), "nv12half")
    subprocess.run(["cc", "-O2", "-o", tool, os.path.join(here, "nv12half.c"), os.path.join(here, "stream.c")], check=True)
    fmt = ["-f", codec] if codec else []
    probe = subprocess.run(["ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height",
                            "-of", "csv=p=0:s=x"] + fmt + [path], capture_output=True, text=True)
    if probe.returncode:
        sys.exit("ffprobe failed: " + probe.stderr.strip())
    w, h = probe.stdout.strip().split("x")
    dec = subprocess.Popen(["ffmpeg", "-v", "error", "-nostdin"] + fmt + ["-i", path, "-an", "-pix_fmt", "nv12", "-fps_mode",
                            "passthrough", "-f", "rawvideo", "-"], stdout=subprocess.PIPE)
    out = subprocess.run([tool, w, h], stdin=dec.stdout, capture_output=True, text=True)
    dec.stdout.close()
    if dec.wait() or out.returncode:
        sys.exit("ffmpeg or nv12half failed")
    return out.stdout.split()


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("stream")
    ap.add_argument("device_md5")
    ap.add_argument("--codec", choices=["h264", "hevc"], help="force the input format (default: by file name)")
    ap.add_argument("--half", action="store_true", help="the device file was made with --half: compare against the 2:1 halved reference")
    a = ap.parse_args()
    dev = [l.strip() for l in open(a.device_md5) if l.strip()]
    ref = half_hashes(a.stream, a.codec) if a.half else ffmpeg_hashes(a.stream, a.codec)
    n = min(len(dev), len(ref))
    bad = [i for i in range(n) if dev[i] != ref[i]]
    print("ffmpeg frames: %d, device frames: %d, compared: %d, mismatches: %d" % (len(ref), len(dev), n, len(bad)))
    if bad:
        i = bad[0]
        print("first mismatch: frame %d (display order)\n  ffmpeg %s\n  device %s" % (i, ref[i], dev[i]))
        # a shifted match hints at a display-order or dropped-frame problem rather than bad pixels
        for shift in (-1, 1):
            j = i + shift
            if 0 <= j < len(dev) and dev[j] == ref[i]:
                print("  note: ffmpeg frame %d equals device frame %d (order or missing/extra frame)" % (i, j))
    if len(dev) != len(ref):
        print("FAIL: frame counts differ")
    if bad or len(dev) != len(ref):
        return 1
    print("PASS: all %d frames match" % n)
    return 0


if __name__ == "__main__":
    sys.exit(main())
