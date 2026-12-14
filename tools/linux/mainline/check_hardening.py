#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Shared kernel hardening and eMMC-protection checker for TECHO5 mainline 6.18 kernels.

Checks a built kernel .config against:
  1. A recorded per-board baseline JSON (Rule 11 & Rule 12), failing on any regression.
  2. Optional upstream kernel/configs/hardening.config, requiring every difference to be
     explicitly recorded in documented_exceptions (and mentioned in the recipe README when
     --readme is supplied).
  3. Optional patch, DTS, and out-of-tree driver directories (--scan-dir), failing if any C/H
     source or patch adds world-writable (mode & 0002, S_IWOTH, S_IRWXUGO, S_IWUGO) proc,
     sysfs, debugfs, or module_param nodes.

Writes a deterministic per-board report file (--report) suitable for publication alongside the
boot image in SHA256SUMS.

Usage:
    check_hardening.py [--baseline hardening-baseline-common.json]
                       [--upstream-hardening PATH/TO/kernel/configs/hardening.config]
                       [--readme README.md]
                       [--scan-dir DIR ...]
                       [--report OUT/hardening-report-<board>.txt]
                       kernel.config
"""
import argparse
import json
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
DEFAULT_BASELINE = os.path.join(HERE, "hardening-baseline-common.json")
DEFAULT_README = os.path.join(HERE, "README.md")

SET_RE = re.compile(r"^(CONFIG_[A-Z0-9_]+)=(.+)$")
UNSET_RE = re.compile(r"^#\s*(CONFIG_[A-Z0-9_]+)\s+is not set\s*$")

PERM_CALL_RE = re.compile(
    r"\b(__ATTR(?:_RW|_RO|_WO)?|DEVICE_ATTR|DRIVER_ATTR|BUS_ATTR|CLASS_ATTR|"
    r"proc_create(?:_data|_single|_seq|_net)?|debugfs_create_[a-z0-9_]+|"
    r"sysfs_create_[a-z0-9_]+|module_param(?:_named|_array)?)\s*\(([^;)]*)\)",
    re.M,
)
OCTAL_RE = re.compile(r"\b0([0-7]{3,4})\b")
WORLD_WRITE_SYM_RE = re.compile(r"\b(S_IWOTH|S_IRWXUGO|S_IWUGO)\b")


def parse_config(text):
    """Parse Kconfig text (str or bytes) -> dict mapping CONFIG_* to value ('y', 'm', 'n', ...)."""
    if isinstance(text, bytes):
        text = text.decode("utf-8", errors="replace")
    cfg = {}
    for raw in text.splitlines():
        line = raw.strip()
        m = SET_RE.match(line)
        if m:
            cfg[m.group(1)] = m.group(2)
            continue
        m = UNSET_RE.match(line)
        if m:
            cfg[m.group(1)] = "n"
    return cfg


def load_baseline(path=DEFAULT_BASELINE):
    """Load a baseline JSON file."""
    with open(path, "r", encoding="utf-8") as f:
        return json.load(f)


def scan_world_writable_text(name, text):
    """Scan C/H/patch text for world-writable proc/sysfs/debugfs/module_param permissions."""
    if isinstance(text, bytes):
        text = text.decode("utf-8", errors="replace")
    is_patch = name.endswith(".patch") or "\n@@ " in text
    if is_patch:
        lines = [
            ln[1:]
            for ln in text.splitlines()
            if ln.startswith("+") and not ln.startswith("+++")
        ]
    else:
        lines = text.splitlines()

    # Strip single-line C comments so commented-out vendor examples do not false-trigger.
    cleaned = []
    for ln in lines:
        s = ln.strip()
        if s.startswith("/*") and s.endswith("*/"):
            continue
        if s.startswith("//"):
            continue
        cleaned.append(ln)
    body = "\n".join(cleaned)

    errors = []
    for sym in WORLD_WRITE_SYM_RE.finditer(body):
        errors.append("%s: world-writable symbolic mode %s" % (name, sym.group(1)))
    for call in PERM_CALL_RE.finditer(body):
        macro, args = call.group(1), call.group(2)
        for oct_m in OCTAL_RE.finditer(args):
            val = int(oct_m.group(1), 8)
            if (val & 0o002) != 0:
                errors.append(
                    "%s: world-writable mode 0%s in %s(...)" % (name, oct_m.group(1), macro)
                )
    return errors


def scan_world_writable_dir(directory, base_dir=None):
    """Recursively scan a directory of patches/sources for world-writable kernel nodes."""
    errors = []
    if not os.path.isdir(directory):
        return errors
    anchor = directory if base_dir is None else base_dir
    for root, _dirs, files in os.walk(directory):
        for fn in sorted(files):
            if not fn.endswith((".patch", ".c", ".h", ".dts", ".dtsi")):
                continue
            full = os.path.join(root, fn)
            rel = os.path.relpath(full, anchor)
            with open(full, "rb") as f:
                errors.extend(scan_world_writable_text(rel, f.read()))
    return errors


def check_config(config_text, baseline, upstream_hardening_text=None, readme_text=None,
                 scan_dirs=None):
    """Validate config_text against baseline, optional upstream hardening.config, README waivers,
    and world-writable node scans. Returns (errors, report_text)."""
    cfg = parse_config(config_text)
    errors = []
    rows = []

    board = baseline.get("board", "unknown")
    soc = baseline.get("soc", "unknown")
    series = baseline.get("kernel_series", "6.18")

    for sym, want in sorted(baseline.get("required_enabled", {}).items()):
        got = cfg.get(sym, "n")
        allowed = want if isinstance(want, (list, tuple)) else [want]
        if got not in allowed:
            want_str = "|".join(allowed)
            errors.append("%s is %s (baseline requires %s)" % (sym, got, want_str))
            rows.append(("FAIL", sym, "got=%s want=%s" % (got, want_str)))
        else:
            rows.append(("PASS", sym, "=%s" % got))

    for sym, want in sorted(baseline.get("required_values", {}).items()):
        got = cfg.get(sym, "n")
        if got != want:
            errors.append("%s is %s (baseline requires %s)" % (sym, got, want))
            rows.append(("FAIL", sym, "got=%s want=%s" % (got, want)))
        else:
            rows.append(("PASS", sym, "=%s" % got))

    for sym in sorted(baseline.get("required_disabled", [])):
        got = cfg.get(sym, "n")
        if got != "n":
            errors.append("%s is %s (baseline requires disabled)" % (sym, got))
            rows.append(("FAIL", sym, "got=%s want=n" % got))
        else:
            rows.append(("PASS", sym, "is not set"))

    exceptions = baseline.get("documented_exceptions", {})

    if upstream_hardening_text is not None:
        up_cfg = parse_config(upstream_hardening_text)
        for sym, up_want in sorted(up_cfg.items()):
            got = cfg.get(sym, "n")
            if got == up_want:
                continue
            exc = exceptions.get(sym)
            if exc is None:
                errors.append(
                    "upstream hardening.config sets %s=%s, but config has %s with no documented exception"
                    % (sym, up_want, got)
                )
            elif exc.get("actual") != got or exc.get("upstream_hardening") != up_want:
                errors.append(
                    "exception record for %s expects actual=%s upstream=%s, got actual=%s upstream=%s"
                    % (sym, exc.get("actual"), exc.get("upstream_hardening"), got, up_want)
                )

    for sym, exc in sorted(exceptions.items()):
        got = cfg.get(sym, "n")
        want_actual = exc.get("actual", "n")
        reason = exc.get("reason", "").strip()
        if not reason:
            errors.append("documented_exceptions[%s] has an empty reason" % sym)
        if got != want_actual:
            errors.append(
                "documented_exceptions[%s] expects actual=%s, but config has %s"
                % (sym, want_actual, got)
            )
            rows.append(("FAIL", sym, "exception actual=%s want=%s" % (got, want_actual)))
        else:
            rows.append(
                ("EXCEPTION", sym, "actual=%s (upstream=%s): %s"
                 % (got, exc.get("upstream_hardening"), reason))
            )
        if readme_text is not None and sym not in readme_text:
            errors.append("exception %s is not documented in README" % sym)

    perm_errors = []
    if scan_dirs:
        for d in scan_dirs:
            perm_errors.extend(scan_world_writable_dir(d))
        errors.extend(perm_errors)

    out = [
        "# TECHO5 Kernel Hardening & eMMC Protection Report",
        "board: %s" % board,
        "soc: %s" % soc,
        "kernel_series: %s" % series,
        "status: %s" % ("FAIL" if errors else "PASS"),
        "checked_enabled: %d" % len(baseline.get("required_enabled", {})),
        "checked_values: %d" % len(baseline.get("required_values", {})),
        "checked_disabled: %d" % len(baseline.get("required_disabled", [])),
        "documented_exceptions: %d" % len(exceptions),
        "world_writable_node_violations: %d" % len(perm_errors),
        "",
        "## Controls",
    ]
    for status, sym, detail in rows:
        out.append("%-9s %-42s %s" % (status, sym, detail))
    if errors:
        out.append("")
        out.append("## Failures")
        for err in errors:
            out.append("FAIL: %s" % err)
    report = "\n".join(out) + "\n"
    return errors, report


def main(argv=None):
    ap = argparse.ArgumentParser(
        description=__doc__,
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    ap.add_argument("--baseline", default=DEFAULT_BASELINE,
                    help="recorded hardening/eMMC baseline JSON")
    ap.add_argument("--upstream-hardening",
                    help="path to upstream kernel/configs/hardening.config")
    ap.add_argument("--readme", default=DEFAULT_README,
                    help="README documenting board hardening exceptions")
    ap.add_argument("--no-readme-check", action="store_true",
                    help="skip checking README for documented exception names")
    ap.add_argument("--scan-dir", action="append",
                    help="directory of patches/sources to scan for world-writable nodes")
    ap.add_argument("--report",
                    help="write per-board hardening report to this path")
    ap.add_argument("config", nargs="?",
                    help="built kernel .config file to verify (omit with --scan-only)")
    ap.add_argument("--scan-only", action="store_true",
                    help="only scan --scan-dir directories for world-writable nodes")
    args = ap.parse_args(argv)

    if args.scan_only:
        perm_errors = []
        for d in args.scan_dir or []:
            perm_errors.extend(scan_world_writable_dir(d))
        for e in perm_errors:
            print("FAIL:", e)
        if perm_errors:
            return 1
        print("OK: world-writable node scan passed (%d directories)" % len(args.scan_dir or []))
        return 0

    if not args.config:
        ap.error("config is required unless --scan-only is set")

    baseline = load_baseline(args.baseline)
    with open(args.config, "rb") as f:
        cfg_bytes = f.read()
    up_text = None
    if args.upstream_hardening:
        with open(args.upstream_hardening, "rb") as f:
            up_text = f.read()
    readme_text = None
    if not args.no_readme_check and args.readme and os.path.isfile(args.readme):
        with open(args.readme, "r", encoding="utf-8") as f:
            readme_text = f.read()

    errors, report = check_config(
        cfg_bytes,
        baseline,
        upstream_hardening_text=up_text,
        readme_text=readme_text,
        scan_dirs=args.scan_dir,
    )
    if args.report:
        os.makedirs(os.path.dirname(os.path.abspath(args.report)), exist_ok=True)
        with open(args.report, "w", encoding="utf-8", newline="\n") as f:
            f.write(report)
    for e in errors:
        print("FAIL:", e)
    if errors:
        return 1
    print(
        "OK: %s satisfies %s (%d enabled, %d values, %d disabled, %d documented exceptions)"
        % (
            args.config,
            os.path.basename(args.baseline),
            len(baseline.get("required_enabled", {})),
            len(baseline.get("required_values", {})),
            len(baseline.get("required_disabled", [])),
            len(baseline.get("documented_exceptions", {})),
        )
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
