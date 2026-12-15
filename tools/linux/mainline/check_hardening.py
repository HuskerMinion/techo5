#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Shared kernel hardening and eMMC-protection checker for TECHO5 mainline 6.18 kernels.

Checks a built kernel .config against:
  1. A recorded per-board baseline JSON (docs/security.md and docs/mainline-plan.md), failing on
     any regression or stale waiver (an in-tree build fails when a waived option now matches
     upstream so obsolete exceptions are removed from the baseline JSON; hardening_report.py marks
     closed waivers IMPROVED when comparing across builds unless --fail-on-stale-waivers is passed).
  2. Optional upstream kernel/configs/hardening.config, requiring every difference to be
     explicitly recorded in documented_exceptions (and mentioned in the recipe README when
     --readme is active).
  3. Optional patch, DTS, and out-of-tree driver directories (--scan-dir), failing if any C/H
     source or patch adds world-writable (mode & 0002, S_IWOTH, S_IRWXUGO, S_IWUGO) proc,
     sysfs, debugfs, or module_param nodes.

Writes a deterministic per-board report file (--report) suitable for publication alongside the
boot image in SHA256SUMS.

Usage:
    check_hardening.py [--baseline hardening-baseline-common.json]
                       [--upstream-hardening PATH/TO/kernel/configs/hardening.config]
                       [--readme README.md | --no-readme-check]
                       [--scan-dir DIR ...]
                       [--report OUT/hardening-report-<board>.txt]
                       kernel.config
"""
import argparse
import hashlib
import json
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
DEFAULT_BASELINE = os.path.join(HERE, "hardening-baseline-common.json")
DEFAULT_README = os.path.join(HERE, "README.md")
DEFAULT_UPSTREAM_HARDENING = os.path.join(HERE, "upstream-hardening-6.18.config")

SET_RE = re.compile(r"^(CONFIG_[A-Z0-9_]+)=(.+)$")
UNSET_RE = re.compile(r"^#\s*(CONFIG_[A-Z0-9_]+)\s+is not set\s*$")

PERM_MACRO_RE = re.compile(
    r"\b(__ATTR(?:_RW|_RO|_WO)?|BIN_ATTR(?:_RW|_RO|_WO)?|KOBJ_ATTR(?:_RW|_RO|_WO)?|"
    r"DEVICE_ATTR|DRIVER_ATTR|BUS_ATTR|CLASS_ATTR|"
    r"proc_create(?:_data|_single|_seq|_net|_single_data|_net_data|_net_single)?|"
    r"proc_mkdir_mode|debugfs_create_[a-z0-9_]+|"
    r"sysfs_create_[a-z0-9_]+|module_param(?:_named|_array|_string|_cb|_call)?)\s*\("
)
OCTAL_RE = re.compile(r"\b0([0-7]{1,4})(?:[uUlL]{0,3})\b")
MODE_FIELD_RE = re.compile(r"\.\s*mode\s*=\s*([^,;}\n]+)")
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


def _strip_c_comments_and_strings(text):
    """Replace C comments and string/char literals with spaces while preserving 1:1 character
    offsets (keeping newlines) so regex match spans map directly back to patch added-line ranges."""
    out = []
    i = 0
    n = len(text)
    while i < n:
        ch = text[i]
        nxt = text[i + 1] if i + 1 < n else ""
        if ch == "/" and nxt == "/":
            out.append("  ")
            i += 2
            while i < n and text[i] != "\n":
                out.append(" ")
                i += 1
            continue
        if ch == "/" and nxt == "*":
            out.append("  ")
            i += 2
            while i + 1 < n and not (text[i] == "*" and text[i + 1] == "/"):
                out.append("\n" if text[i] == "\n" else " ")
                i += 1
            if i + 1 < n:
                out.append("  ")
                i += 2
            elif i < n:
                out.append(" ")
                i += 1
            continue
        if ch in ('"', "'"):
            quote = ch
            out.append(" ")
            i += 1
            while i < n:
                if text[i] == "\\" and i + 1 < n:
                    out.append(" ")
                    out.append("\n" if text[i + 1] == "\n" else " ")
                    i += 2
                    continue
                if text[i] == quote:
                    out.append(" ")
                    i += 1
                    break
                out.append("\n" if text[i] == "\n" else " ")
                i += 1
            continue
        out.append(ch)
        i += 1
    return "".join(out)


def _extract_balanced_call_args(body, open_paren_idx):
    """Return the substring inside balanced (...) starting at open_paren_idx ('(')."""
    depth = 0
    n = len(body)
    i = open_paren_idx
    while i < n:
        ch = body[i]
        if ch == "(":
            depth += 1
        elif ch == ")":
            depth -= 1
            if depth == 0:
                return body[open_paren_idx + 1:i]
        i += 1
    # Fallback for a truncated patch hunk where the closing ')' sits outside the hunk.
    semi = body.find(";", open_paren_idx + 1)
    end = semi if semi != -1 else min(n, open_paren_idx + 400)
    return body[open_paren_idx + 1:end]


def scan_world_writable_text(name, text):
    """Scan C/H/patch text for world-writable proc/sysfs/debugfs/module_param permissions."""
    if isinstance(text, bytes):
        text = text.decode("utf-8", errors="replace")
    is_patch = name.endswith(".patch") or "\n@@ " in text
    added_ranges = []
    if is_patch:
        # Keep both added ('+') and hunk context (' ') lines so multi-line calls whose macro name
        # sits on a context line above an added mode argument are parsed as a whole call, while
        # recording added-line character spans so untouched upstream context lines never fail.
        chunks = []
        offset = 0
        in_hunk = False
        for ln in text.splitlines():
            if ln.startswith("@@ "):
                in_hunk = True
                continue
            if ln.startswith(("diff ", "--- ", "+++ ", "index ")):
                in_hunk = False
                continue
            if not in_hunk:
                continue
            if ln.startswith("+") or ln.startswith(" "):
                content = ln[1:]
                start = offset
                end = start + len(content)
                if ln.startswith("+"):
                    added_ranges.append((start, end))
                chunks.append(content)
                offset = end + 1  # +1 for joining '\n'
        raw_body = "\n".join(chunks)
    else:
        raw_body = text

    def touches_added(span_start, span_end):
        if not is_patch:
            return True
        for a_start, a_end in added_ranges:
            if a_end < span_start:
                continue
            if a_start > span_end:
                break
            return True
        return False

    body = _strip_c_comments_and_strings(raw_body)

    errors = []
    for sym in WORLD_WRITE_SYM_RE.finditer(body):
        if touches_added(sym.start(), sym.end()):
            errors.append("%s: world-writable symbolic mode %s" % (name, sym.group(1)))
    for mf in MODE_FIELD_RE.finditer(body):
        rhs = mf.group(1)
        rhs_base = mf.start(1)
        for oct_m in OCTAL_RE.finditer(rhs):
            val = int(oct_m.group(1), 8)
            if (val & 0o002) != 0 and touches_added(mf.start(), rhs_base + oct_m.end()):
                errors.append(
                    "%s: world-writable .mode = 0%s" % (name, oct_m.group(1))
                )
    for call in PERM_MACRO_RE.finditer(body):
        macro = call.group(1)
        open_idx = call.end() - 1
        args = _extract_balanced_call_args(body, open_idx)
        call_end = open_idx + 1 + len(args)
        for oct_m in OCTAL_RE.finditer(args):
            val = int(oct_m.group(1), 8)
            if (val & 0o002) != 0 and touches_added(call.start(), call_end):
                errors.append(
                    "%s: world-writable mode 0%s in %s(...)" % (name, oct_m.group(1), macro)
                )
    return errors


def scan_world_writable_dir(directory, base_dir=None):
    """Recursively scan a directory (or single source/patch file) for world-writable kernel nodes."""
    if os.path.isfile(directory):
        anchor = os.path.dirname(directory) if base_dir is None else base_dir
        rel = os.path.relpath(directory, anchor)
        with open(directory, "rb") as f:
            return scan_world_writable_text(rel, f.read())
    if not os.path.isdir(directory):
        return ["%s: scan path does not exist or is not a directory" % directory]
    errors = []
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
    if isinstance(config_text, bytes):
        cfg_bytes = config_text
    else:
        cfg_bytes = config_text.encode("utf-8")
    cfg_sha256 = hashlib.sha256(cfg_bytes).hexdigest()
    cfg = parse_config(cfg_bytes)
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
        "config_sha256: %s" % cfg_sha256,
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
        if not args.scan_dir:
            ap.error("--scan-only requires at least one --scan-dir")
        perm_errors = []
        for d in args.scan_dir:
            perm_errors.extend(scan_world_writable_dir(d))
        for e in perm_errors:
            print("FAIL:", e, file=sys.stderr)
        if perm_errors:
            return 1
        print("OK: world-writable node scan passed (%d directories)" % len(args.scan_dir))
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
    if not args.no_readme_check and args.readme:
        if not os.path.isfile(args.readme):
            print("FAIL: README file not found: %s (pass --no-readme-check to skip)" % args.readme, file=sys.stderr)
            return 1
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
        print("FAIL:", e, file=sys.stderr)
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
