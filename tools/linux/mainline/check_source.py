#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Shared GPL kernel source tarball checker for TECHO5 mainline kernels.

Verifies that a linux-<version>-techo5-<board>-source.tar.xz archive made by build.sh matches the
boot image it was built with:
  - single top directory linux-<version>-techo5-<board>, matching Makefile VERSION.PATCHLEVEL.SUBLEVEL;
  - no unsafe paths ("/", ".."), no "/home/" paths, and no build artifacts (.config, vmlinux, Image,
    zImage, objects, modules, DTBs, .cmd files);
  - every entry owned by 0:0 with one fixed mtime;
  - all expected patch markers and TECHO5 board files present;
  - techo5-<board>.config matches the boot image's embedded CONFIG_IKCONFIG (when present) and
    --config kernel.config (when given).

Prints "kver <version>" on the last line on success, for tools/release.ps1.
"""
import os
import re
import struct
import sys
import tarfile
import zlib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import bootimg  # noqa: E402
import check_hardening  # noqa: E402

BUILT_RE = re.compile(r"(^|/)(\.config|vmlinux|zImage|Image(\.gz)?|[^/]*\.(o|ko|a|dtb|dtbo|cmd))$")
IKCFG_MAGIC = b"IKCFG_ST\x1f\x8b\x08"
UPSTREAM_HARDENING = "kernel/configs/hardening.config"
MAX_CONFIG_BYTES = 8 << 20
MAX_KERNEL_BYTES = 128 << 20


def _gunzip_bounded(data, max_bytes):
    d = zlib.decompressobj(16 + zlib.MAX_WBITS)
    out = d.decompress(data, max_bytes + 1)
    if len(out) > max_bytes or d.unconsumed_tail:
        raise ValueError("compressed payload exceeds %d-byte limit" % max_bytes)
    return out


def _extract_ikcfg(blob):
    at = blob.find(IKCFG_MAGIC)
    if at < 0:
        return None
    return _gunzip_bounded(blob[at + 8:], MAX_CONFIG_BYTES)


def embedded_config(img):
    """Extract CONFIG_IKCONFIG from an Android v0/v1/v2 boot image (arm64 Image/Image.gz or arm zImage)."""
    if len(img) < 40 or img[:8] != bootimg.BOOT_MAGIC:
        raise ValueError("not an Android boot image")
    ksize, = struct.unpack_from("<I", img, 8)
    page, = struct.unpack_from("<I", img, 36)
    if page not in (2048, 4096) or page + ksize > len(img):
        raise ValueError("the boot image's header does not fit it")
    k = img[page:page + ksize]
    _, _, k = bootimg.strip_mtk_header(k)

    # 1. Gzipped kernel payload (arm64 Image.gz).
    if k[:2] == b"\x1f\x8b":
        vmlinux = _gunzip_bounded(k, MAX_KERNEL_BYTES)
        return _extract_ikcfg(vmlinux)

    # 2. Direct IKCFG in an uncompressed Image or zImage piggy.
    direct = _extract_ikcfg(k)
    if direct is not None:
        return direct

    # 3. ARM32 zImage with a gzip-compressed piggy payload.
    if len(k) >= 0x30 and struct.unpack_from("<I", k, 0x24)[0] == bootimg.ARM32_ZIMAGE_MAGIC:
        pos = 0
        while True:
            gz_at = k.find(b"\x1f\x8b\x08", pos)
            if gz_at < 0:
                break
            try:
                decomp = _gunzip_bounded(k[gz_at:], MAX_KERNEL_BYTES)
                cfg = _extract_ikcfg(decomp)
                if cfg is not None:
                    return cfg
            except (zlib.error, ValueError):
                pass
            pos = gz_at + 1
    return None


def check_source_tarball(source, img, *, board_tag, markers, ours, config=None,
                         require_ikconfig=False, baseline=None, readme_text=None,
                         check_upstream_hardening=False, report_path=None):
    """Validate source (.tar.xz path) against img (boot image bytes) and optional hardening baseline;
    return (errors, kver)."""
    errors = []
    found = {}
    top = kver = None
    times, owners = set(), set()
    config_name = "techo5-%s.config" % board_tag
    top_re = re.compile(r"^linux-(\d+\.\d+\.\d+)-techo5-%s$" % re.escape(board_tag))
    ours_set = set(ours)
    wanted = set(markers) | ours_set | {config_name, UPSTREAM_HARDENING, "Makefile"}

    with tarfile.open(source, "r|xz") as t:
        for m in t:
            name = m.name
            if name.startswith("/") or ".." in name.split("/"):
                errors.append("unsafe path: %s" % name)
                continue
            first, _, rest = name.partition("/")
            if top is None:
                top = first
                mt = top_re.match(top)
                if not mt:
                    errors.append("top directory %s is not linux-<version>-techo5-%s" % (top, board_tag))
                else:
                    kver = mt.group(1)
            elif first != top:
                errors.append("a second top directory: %s" % first)
                continue
            times.add(m.mtime)
            owners.add((m.uid, m.gid))
            if "/home/" in "/" + name:
                errors.append("a home directory in a path: %s" % name)
            if m.isfile() and BUILT_RE.search(rest):
                errors.append("build output: %s" % name)
            if m.isfile() and rest in wanted:
                found[rest] = t.extractfile(m).read()

    if top is None:
        return ["empty archive"], None
    if len(times) != 1:
        errors.append("entries carry %d different times, not one fixed time" % len(times))
    if owners != {(0, 0)}:
        errors.append("entries are owned by %s, not 0:0" % sorted(owners))

    mk = found.get("Makefile", b"")
    v = [re.search(rb"^%s = (\d+)$" % k, mk, re.M) for k in (b"VERSION", b"PATCHLEVEL", b"SUBLEVEL")]
    if kver and (not all(v) or ".".join(x.group(1).decode() for x in v) != kver):
        errors.append("the Makefile is not linux-%s" % kver)

    for f, marks in markers.items():
        for mark in marks if isinstance(marks, (tuple, list)) else (marks,):
            if mark not in found.get(f, b""):
                errors.append("%s has no %r: not the patched tree" % (f, mark.decode()))

    if isinstance(ours, dict):
        for f, expected in ours.items():
            if f not in found:
                errors.append("%s is missing" % f)
            elif expected is not None and found[f] != expected:
                errors.append("%s does not match this checkout" % f)
    else:
        for f in ours:
            if f not in found:
                errors.append("%s is missing" % f)

    cfg = found.get(config_name)
    if cfg is None:
        errors.append("%s is missing" % config_name)
    else:
        want = embedded_config(img)
        if want is not None and cfg != want:
            errors.append("%s is not the configuration the boot image's kernel was built with" % config_name)
        if config is not None and cfg != config:
            errors.append("%s is not the build's kernel.config" % config_name)
        if want is None:
            if require_ikconfig:
                errors.append("the boot image's kernel carries no configuration (CONFIG_IKCONFIG)")
            elif config is None:
                print("note: the boot image's kernel carries no configuration and none was given; "
                      "checked by the patch markers only")
        if baseline is not None:
            bl = check_hardening.load_baseline(baseline) if isinstance(baseline, str) else baseline
            up_text = found.get(UPSTREAM_HARDENING) if check_upstream_hardening else None
            h_errs, report = check_hardening.check_config(
                cfg,
                bl,
                upstream_hardening_text=up_text,
                readme_text=readme_text,
            )
            if report_path:
                os.makedirs(os.path.dirname(os.path.abspath(report_path)), exist_ok=True)
                with open(report_path, "w", encoding="utf-8", newline="\n") as rf:
                    rf.write(report)
            for he in h_errs:
                errors.append("hardening regression: %s" % he)

    for f in sorted(set(markers) | ours_set):
        if f in found:
            for pe in check_hardening.scan_world_writable_text(f, found[f]):
                errors.append("world-writable node: %s" % pe)

    return errors, kver


def run_cli(argv, *, board_tag, markers, ours, require_ikconfig=False,
            baseline=None, readme_path=None, check_upstream_hardening=False):
    """Standard CLI entry point for per-board check-source.py wrappers."""
    args = list(argv[1:])
    config = None
    report_path = None
    no_readme_check = False
    while args and args[0].startswith("-") and args[0] != "-":
        flag = args[0]
        if flag == "--":
            args = args[1:]
            break
        elif flag == "--config" and len(args) >= 2:
            with open(args[1], "rb") as f:
                config = f.read()
            args = args[2:]
        elif flag == "--baseline" and len(args) >= 2:
            baseline = args[1]
            args = args[2:]
        elif flag == "--readme" and len(args) >= 2:
            readme_path = args[1]
            args = args[2:]
        elif flag == "--no-readme-check":
            no_readme_check = True
            args = args[1:]
        elif flag == "--report" and len(args) >= 2:
            report_path = args[1]
            args = args[2:]
        elif flag == "--upstream-hardening":
            check_upstream_hardening = True
            args = args[1:]
        else:
            args = []
            break
    if len(args) != 2:
        print(
            "usage: check-source.py [--config kernel.config] [--baseline baseline.json] "
            "[--readme README.md | --no-readme-check] [--report report.txt] "
            "[--upstream-hardening] source.tar.xz boot.img",
            file=sys.stderr,
        )
        return 2
    readme_text = None
    if not no_readme_check and readme_path:
        if not os.path.isfile(readme_path):
            print("FAIL: README file not found: %s" % readme_path)
            return 1
        with open(readme_path, "r", encoding="utf-8") as rf:
            readme_text = rf.read()
    with open(args[1], "rb") as f:
        img = f.read()
    try:
        errors, kver = check_source_tarball(
            args[0], img,
            board_tag=board_tag, markers=markers, ours=ours,
            config=config, require_ikconfig=require_ikconfig,
            baseline=baseline, readme_text=readme_text,
            check_upstream_hardening=check_upstream_hardening,
            report_path=report_path)
    except (tarfile.TarError, zlib.error, struct.error, ValueError, EOFError, OSError) as e:
        errors, kver = ["%s: %s" % (args[0], e)], None
    for e in errors:
        print("FAIL:", e)
    if errors:
        return 1
    print("OK: %s is the patched linux-%s tree, with the boot image's configuration" % (args[0], kver))
    print("kver", kver)
    return 0
